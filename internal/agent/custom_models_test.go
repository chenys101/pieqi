// custom_models_test.go：本地 models.json 的读取与合并。
//
// 守的是什么：codebuddy 的 ACP 清单只下发产品目录，自定义模型（models.json）走的是
// 另一条 provider 链，ACP 看不到。pieqi 自己读它并进清单，是「TUI 能选、pieqi 也能选」
// 的唯一实现路径（机制与风险见 custom_models.go 文件头）。这里钉住四件事：
//
//	① 路径优先级：env 覆盖 > ~/.workbuddy > ~/.codebuddy，且 env 指向不存在时**不**回退；
//	② 解析容错：空 id 跳过、缺 name 用 id 兜底、url/apiKey 不进入 ModelOption；
//	③ 合并去重：同 id 保留 ACP 下发那条（agent 亲口说的，比手写配置可靠）；
//	④ 只对 codebuddy 合并：dsh/cursor 的清单不该被塞进一批解析不了的 id。
package agent

import (
	"context"
	"os"
	"path/filepath"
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

// isolateCustomModels 把两个 env 覆盖变量清空，避免宿主机真实配置干扰断言。
// 需要指定目录的用例随后自己 t.Setenv。
func isolateCustomModels(t *testing.T) {
	t.Helper()
	t.Setenv("WORKBUDDY_CONFIG_DIR", "")
	t.Setenv("CODEBUDDY_CONFIG_DIR", "")
}

func TestCustomModelsFile_EnvOverrideWins(t *testing.T) {
	isolateCustomModels(t)
	dir := t.TempDir()
	writeModelsJSON(t, dir, `[{"id":"group/x"}]`)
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
	t.Setenv("CODEBUDDY_CONFIG_DIR", t.TempDir()) // 空目录

	if got, ok := customModelsFile(); ok {
		t.Fatalf("空目录不应命中，实际返回 %q", got)
	}
}

// WORKBUDDY_CONFIG_DIR 优先于 CODEBUDDY_CONFIG_DIR（与 codebuddy 的读取顺序一致）。
func TestCustomModelsFile_WorkbuddyEnvFirst(t *testing.T) {
	isolateCustomModels(t)
	wb, cb := t.TempDir(), t.TempDir()
	writeModelsJSON(t, wb, `[{"id":"w"}]`)
	writeModelsJSON(t, cb, `[{"id":"c"}]`)
	t.Setenv("WORKBUDDY_CONFIG_DIR", wb)
	t.Setenv("CODEBUDDY_CONFIG_DIR", cb)

	got, ok := customModelsFile()
	if !ok || got != filepath.Join(wb, "models.json") {
		t.Fatalf("应取 workbuddy 那份，实际 %q ok=%v", got, ok)
	}
}

func TestReadCustomModels_ParsesAndSkipsEmptyID(t *testing.T) {
	isolateCustomModels(t)
	dir := t.TempDir()
	// 第三条带 url/apiKey：只为确认它们不会进入 ModelOption（结构里没有这两个字段）。
	writeModelsJSON(t, dir, `[
		{"id":"group/wb-df-flash","name":"wb-df-flash · routing group","description":"x0.00"},
		{"id":"   "},
		{"id":"custom/a","url":"http://127.0.0.1:3425/v1/chat/completions","apiKey":"secret"}
	]`)
	t.Setenv("CODEBUDDY_CONFIG_DIR", dir)

	got := readCustomModels()
	if len(got) != 2 {
		t.Fatalf("应跳过空 id，得到 %d 条: %+v", len(got), got)
	}
	if got[0].Value != "group/wb-df-flash" || got[0].Name != "wb-df-flash · routing group" {
		t.Fatalf("第 0 条解析错: %+v", got[0])
	}
	if got[0].Group != CustomModelsGroup {
		t.Fatalf("group 应为 %q，实际 %q", CustomModelsGroup, got[0].Group)
	}
	// 缺 name 时用 id 兜底 —— 前端拿空名会渲染成一个不可点的空行。
	if got[1].Name != "custom/a" {
		t.Fatalf("缺 name 应以 id 兜底，实际 %q", got[1].Name)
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

func TestMergeCustomModels_DedupKeepsACPVersion(t *testing.T) {
	isolateCustomModels(t)
	dir := t.TempDir()
	writeModelsJSON(t, dir, `[
		{"id":"a","name":"本地 A"},
		{"id":"b","name":"本地 B"}
	]`)
	t.Setenv("CODEBUDDY_CONFIG_DIR", dir)

	cat := ModelCatalog{Options: []ModelOption{{Value: "a", Name: "ACP A"}}}
	got := mergeCustomModels(cat)
	if len(got.Options) != 2 {
		t.Fatalf("应合并出 2 条，实际 %d: %+v", len(got.Options), got.Options)
	}
	byValue := map[string]ModelOption{}
	for _, o := range got.Options {
		byValue[o.Value] = o
	}
	// 同 id 保留 ACP 那条：agent 下发的 name 比手写配置可靠。
	if byValue["a"].Name != "ACP A" {
		t.Fatalf("重复 id 应保留 ACP 版本，实际 %q", byValue["a"].Name)
	}
	if byValue["b"].Group != CustomModelsGroup {
		t.Fatalf("新增项应带分组，实际 %q", byValue["b"].Group)
	}
}

func TestIsCustomModelID(t *testing.T) {
	isolateCustomModels(t)
	dir := t.TempDir()
	writeModelsJSON(t, dir, `[{"id":"group/wb-df-flash"}]`)
	t.Setenv("CODEBUDDY_CONFIG_DIR", dir)

	if !IsCustomModelID("group/wb-df-flash") {
		t.Fatal("应识别为自定义模型")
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
	writeModelsJSON(t, dir, `[{"id":"group/wb-df-flash","name":"wb-df-flash"}]`)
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
