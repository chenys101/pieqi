// custom_models_test.go：本地 models.json 的读取与合并。
//
// 守的是什么：codebuddy CLI 的 ACP 清单只下发产品目录，自定义模型（models.json）走的是
// 另一条 provider 链，ACP 看不到。pieqi 自己读 CLI 实际读的那份文件并进清单，并过滤新版
// CLI 重复下发的 custom-local:* 项（机制与风险见 custom_models.go 文件头）。这里钉住：
//
//	① 路径规则：CODEBUDDY_CONFIG_DIR > ~/.codebuddy/models.json，env 指向不存在不回退，
//	   ~/.workbuddy 与 WORKBUDDY_CONFIG_DIR 都不再读；
//	② 格式：只认 {"models":[…]} 对象，顶层数组/坏 JSON 返回 nil；
//	③ 解析容错：空 id 跳过、重复 id 只留一条、缺 name 用 id 兜底、url/apiKey 不进入 ModelOption；
//	④ 合并去重：丢弃 ACP 的 custom-local:*，同 raw id 保留 ACP 版本，无 models.json 时原样保留 ACP；
//	⑤ 只对 codebuddy 合并：dsh 的清单不该被塞进一批解析不了的 id。
package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeModelsJSON 在 dir 下写一份 models.json。
func writeModelsJSON(t *testing.T, dir, body string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "models.json"), []byte(body), 0o644); err != nil {
		t.Fatalf("write models.json: %v", err)
	}
}

// isolateCustomModels 把 env 覆盖变量清空并指一个空 home，避免宿主机真实配置干扰断言。
// 需要指定目录的用例随后自己 t.Setenv。
func isolateCustomModels(t *testing.T) {
	t.Helper()
	t.Setenv("WORKBUDDY_CONFIG_DIR", "")
	t.Setenv("CODEBUDDY_CONFIG_DIR", "")
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
}

func TestCustomModelsFile_EnvOverrideWins(t *testing.T) {
	isolateCustomModels(t)
	dir := t.TempDir()
	writeModelsJSON(t, dir, `{"models":[{"id":"group/x"}]}`)
	t.Setenv("CODEBUDDY_CONFIG_DIR", dir)

	got, ok := customModelsFile()
	if !ok {
		t.Fatal("env 指向的文件存在，应当 ok=true")
	}
	if want := filepath.Join(dir, "models.json"); got != want {
		t.Fatalf("路径 = %q，期望 %q", got, want)
	}
}

// env 指向一个没有 models.json 的目录时必须返回 false，**不能**悄悄回退到 ~/.codebuddy。
// 回退会让"我明明把它指到了空目录"这种调试场景读到宿主机配置，结论完全错。
func TestCustomModelsFile_EnvOverrideDoesNotFallBack(t *testing.T) {
	isolateCustomModels(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	writeModelsJSON(t, filepath.Join(home, ".codebuddy"), `{"models":[{"id":"default"}]}`)
	t.Setenv("CODEBUDDY_CONFIG_DIR", t.TempDir()) // 空目录

	if got, ok := customModelsFile(); ok {
		t.Fatalf("空目录不应命中，也不应回退默认路径，实际返回 %q", got)
	}
}

// 默认只读 ~/.codebuddy/models.json；即使同一 home 下存在 ~/.workbuddy 也不读。
func TestCustomModelsFile_DefaultUsesCodebuddyNotWorkbuddy(t *testing.T) {
	isolateCustomModels(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	writeModelsJSON(t, filepath.Join(home, ".workbuddy"), `{"models":[{"id":"wb"}]}`)
	writeModelsJSON(t, filepath.Join(home, ".codebuddy"), `{"models":[{"id":"cb"}]}`)

	got, ok := customModelsFile()
	if !ok {
		t.Fatal("~/.codebuddy/models.json 存在，应当 ok=true")
	}
	if want := filepath.Join(home, ".codebuddy", "models.json"); got != want {
		t.Fatalf("应取 ~/.codebuddy 那份，实际 %q", got)
	}
}

// WORKBUDDY_CONFIG_DIR 不再生效：即使它指向有文件的目录，也不能被选。
func TestCustomModelsFile_WorkbuddyEnvIgnored(t *testing.T) {
	isolateCustomModels(t)
	wb := t.TempDir()
	writeModelsJSON(t, wb, `{"models":[{"id":"wb"}]}`)
	t.Setenv("WORKBUDDY_CONFIG_DIR", wb)
	// CODEBUDDY_CONFIG_DIR 为空、home 下无 ~/.codebuddy → 不应命中。
	t.Setenv("CODEBUDDY_CONFIG_DIR", "")

	got, ok := customModelsFile()
	if ok || got == filepath.Join(wb, "models.json") {
		t.Fatalf("WORKBUDDY_CONFIG_DIR 不应生效，实际 %q ok=%v", got, ok)
	}
}

func TestReadCustomModels_ParsesObjectSkipsEmptyAndDedups(t *testing.T) {
	isolateCustomModels(t)
	dir := t.TempDir()
	// 第三条带 url/apiKey：只为确认它们不会进入 ModelOption。
	// 重复 id "dup" 只保留第一次出现；缺 name 用 id 兜底；描述 trim。
	writeModelsJSON(t, dir, `{"models":[
		{"id":"group/wb-df-flash","name":"wb-df-flash · routing group","description":" x0.00 "},
		{"id":"   "},
		{"id":"custom/a","url":"http://127.0.0.1:3425/v1/chat/completions","apiKey":"secret"},
		{"id":"dup","name":"first"},
		{"id":"dup","name":"second"},
		{"id":"  custom/b  ","name":"  B  ","description":"desc"}
	]}`)
	t.Setenv("CODEBUDDY_CONFIG_DIR", dir)

	got := readCustomModels()
	if len(got) != 4 {
		t.Fatalf("应跳过空 id 并去重，得到 %d 条: %+v", len(got), got)
	}
	if got[0].Value != "group/wb-df-flash" || got[0].Name != "wb-df-flash · routing group" || got[0].Description != "x0.00" {
		t.Fatalf("第 0 条解析错: %+v", got[0])
	}
	if got[0].Group != CustomModelsGroup {
		t.Fatalf("group 应为 %q，实际 %q", CustomModelsGroup, got[0].Group)
	}
	// 缺 name 时用 id 兜底 —— 前端拿空名会渲染成一个不可点的空行。
	if got[1].Name != "custom/a" || got[1].Value != "custom/a" {
		t.Fatalf("缺 name 应以 id 兜底，实际 %+v", got[1])
	}
	if got[2].Value != "dup" || got[2].Name != "first" {
		t.Fatalf("重复 id 应只保留第一次出现，实际 %+v", got[2])
	}
	if got[3].Value != "custom/b" || got[3].Name != "B" || got[3].Description != "desc" {
		t.Fatalf("trim 处理错: %+v", got[3])
	}

	// url/apiKey 必须不进入 ModelOption（序列化后也不能出现）。
	raw, err := json.Marshal(got)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	for _, leak := range []string{"secret", "apiKey", "127.0.0.1"} {
		if strings.Contains(string(raw), leak) {
			t.Fatalf("敏感字段 %q 泄漏进 ModelOption: %s", leak, raw)
		}
	}
}

// 只认 {"models":[…]} 对象：顶层数组（旧 WorkBuddy 格式）返回 nil。
func TestReadCustomModels_TopLevelArrayReturnsNil(t *testing.T) {
	isolateCustomModels(t)
	dir := t.TempDir()
	writeModelsJSON(t, dir, `[{"id":"group/wb-df-flash","name":"x"}]`)
	t.Setenv("CODEBUDDY_CONFIG_DIR", dir)

	if got := readCustomModels(); got != nil {
		t.Fatalf("顶层数组应返回 nil，实际 %+v", got)
	}
}

// 默认路径下只读 ~/.codebuddy，不读 ~/.workbuddy。
func TestReadCustomModels_IgnoresWorkbuddy(t *testing.T) {
	isolateCustomModels(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	writeModelsJSON(t, filepath.Join(home, ".workbuddy"), `{"models":[{"id":"from-workbuddy"}]}`)
	writeModelsJSON(t, filepath.Join(home, ".codebuddy"), `{"models":[{"id":"from-codebuddy"}]}`)

	got := readCustomModels()
	if len(got) != 1 || got[0].Value != "from-codebuddy" {
		t.Fatalf("应只读 ~/.codebuddy/models.json，实际 %+v", got)
	}
}

// 坏 JSON 只能让清单少几项，不能让整个 models 接口变成 500。
func TestReadCustomModels_BadJSONReturnsNil(t *testing.T) {
	isolateCustomModels(t)
	dir := t.TempDir()
	writeModelsJSON(t, dir, `{not json`)
	t.Setenv("CODEBUDDY_CONFIG_DIR", dir)

	if got := readCustomModels(); got != nil {
		t.Fatalf("坏 JSON 应返回 nil，实际 %+v", got)
	}
}

// 合并时滤掉 ACP 的 custom-local:*，同 raw id 保留 ACP 版本，且不就地改写入参底层数组。
func TestMergeCustomModels_FiltersCustomLocalAndKeepsACPVersion(t *testing.T) {
	isolateCustomModels(t)
	dir := t.TempDir()
	writeModelsJSON(t, dir, `{"models":[
		{"id":"a","name":"本地 A"},
		{"id":"b","name":"本地 B"}
	]}`)
	t.Setenv("CODEBUDDY_CONFIG_DIR", dir)

	backing := []ModelOption{
		{Value: "custom-local:b", Name: "CLI B"},
		{Value: "a", Name: "ACP A"},
		{Value: "hy4std", Name: "Hy4"},
		{Value: "sentinel", Name: "未触碰"},
	}
	cat := ModelCatalog{Options: backing[:3:4]}
	got := mergeCustomModels(cat)
	if len(got.Options) != 3 {
		t.Fatalf("应得到 3 条（a、hy4std、b），实际 %d: %+v", len(got.Options), got.Options)
	}
	byValue := map[string]ModelOption{}
	for _, o := range got.Options {
		if strings.HasPrefix(o.Value, customLocalModelPrefix) {
			t.Fatalf("不应残留 custom-local 项: %+v", o)
		}
		byValue[o.Value] = o
	}
	if byValue["a"].Name != "ACP A" {
		t.Fatalf("同 raw id 应保留 ACP 版本，实际 %q", byValue["a"].Name)
	}
	if byValue["b"].Group != CustomModelsGroup || byValue["b"].Name != "本地 B" {
		t.Fatalf("custom-local:b 应被 models.json 的 raw id 替代，实际 %+v", byValue["b"])
	}
	if byValue["hy4std"].Name != "Hy4" {
		t.Fatalf("平台模型应保留，实际 %+v", byValue["hy4std"])
	}
	// 入参底层数组不能被改写：原 cat.Options 前两项仍是原样。
	if cat.Options[0].Value != "custom-local:b" || cat.Options[0].Name != "CLI B" {
		t.Fatalf("mergeCustomModels 不应就地修改入参，实际 %+v", cat.Options)
	}
	if cat.Options[1].Value != "a" || cat.Options[1].Name != "ACP A" {
		t.Fatalf("mergeCustomModels 不应就地修改入参，实际 %+v", cat.Options)
	}
	if backing[3].Value != "sentinel" || backing[3].Name != "未触碰" {
		t.Fatalf("mergeCustomModels 写进了入参底层数组的空位，实际 %+v", backing)
	}
}

// 没有 models.json 时保留 ACP 原样（包括 CLI 自己下发的 custom-local:*）。
func TestMergeCustomModels_NoModelsJSONKeepsACPAsIs(t *testing.T) {
	isolateCustomModels(t)
	cat := ModelCatalog{Options: []ModelOption{
		{Value: "custom-local:m1", Name: "M1"},
		{Value: "hy4std", Name: "Hy4"},
	}}
	got := mergeCustomModels(cat)
	if len(got.Options) != 2 || got.Options[0].Value != "custom-local:m1" || got.Options[1].Value != "hy4std" {
		t.Fatalf("无 models.json 时应原样返回 ACP 清单，实际 %+v", got.Options)
	}
}

func TestIsCustomModelID(t *testing.T) {
	isolateCustomModels(t)
	dir := t.TempDir()
	writeModelsJSON(t, dir, `{"models":[{"id":"group/wb-df-flash"}]}`)
	t.Setenv("CODEBUDDY_CONFIG_DIR", dir)

	if !IsCustomModelID("group/wb-df-flash") {
		t.Fatal("raw id 应识别为自定义模型")
	}
	if !IsCustomModelID("custom-local:group/wb-df-flash") {
		t.Fatal("历史保存的 custom-local:<id> 应 strip 后命中")
	}
	if IsCustomModelID("hy4std") {
		t.Fatal("平台模型不应被当成自定义模型")
	}
	if IsCustomModelID("") {
		t.Fatal("空串不应命中")
	}
}

// 只对 codebuddy 合并：dsh 的清单里出现 group/... 会让它建会话时报未知模型。
func TestListAgentModels_MergesOnlyForCodebuddy(t *testing.T) {
	isolateCustomModels(t)
	dir := t.TempDir()
	writeModelsJSON(t, dir, `{"models":[{"id":"group/wb-df-flash","name":"wb-df-flash"}]}`)
	t.Setenv("CODEBUDDY_CONFIG_DIR", dir)

	withFakeCatalog(t, ModelCatalog{Options: []ModelOption{{Value: "hy4std", Name: "Hy4"}}}, nil)
	ctx := context.Background()

	got, err := ListAgentModels(ctx, "codebuddy")
	if err != nil {
		t.Fatalf("codebuddy: %v", err)
	}
	if !hasModelValue(got, "group/wb-df-flash") {
		t.Fatalf("codebuddy 应合并自定义模型，实际 %+v", got.Options)
	}

	other, err := ListAgentModels(ctx, "dsh")
	if err != nil {
		t.Fatalf("dsh: %v", err)
	}
	if hasModelValue(other, "group/wb-df-flash") {
		t.Fatalf("dsh 不应合并 codebuddy 的自定义模型，实际 %+v", other.Options)
	}
}

func hasModelValue(cat ModelCatalog, v string) bool {
	for _, o := range cat.Options {
		if o.Value == v {
			return true
		}
	}
	return false
}
