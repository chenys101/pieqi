// bots_test.go · TK-01 / N1 · Bot 执行配置（exec_config）的 HTTP 行为（AC-1.1、AC-1.2）。
//
// 定向单测：直接把 listBots / updateBot 挂到最小 gin engine 上（不接鉴权中间件），
// 覆盖「模型 + 存储 + API」同一处配置契约，不起整服务。
package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"pieqi/internal/core"
	"pieqi/internal/model"

	"github.com/gin-gonic/gin"
)

// botExecPatchBody 是 PATCH /api/bots/:id 的请求体（omitempty 让「没传」保持 nil）。
type botExecPatchBody struct {
	Name       *string              `json:"name,omitempty"`
	SysPrompt  *string              `json:"sys_prompt,omitempty"`
	Role       *string              `json:"role,omitempty"`
	ExecConfig *model.BotExecConfig `json:"exec_config,omitempty"`
}

// newBotExecTest 建一个最小 API：真实 BotStore + 只挂 bot 读写 handler 的 gin engine。
func newBotExecTest(t *testing.T) (*Server, *gin.Engine, *core.BotStore, string) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	dir := filepath.Join(t.TempDir(), "bots")
	store, err := core.NewBotStore(dir)
	if err != nil {
		t.Fatalf("NewBotStore: %v", err)
	}
	srv := &Server{}
	srv.SetBotStore(store)
	r := gin.New()
	r.GET("/api/bots", srv.listBots)
	r.PATCH("/api/bots/:id", srv.updateBot)
	return srv, r, store, dir
}

func botExecDo(r *gin.Engine, method, path string, body any) *httptest.ResponseRecorder {
	var rd *bytes.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		rd = bytes.NewReader(raw)
	} else {
		rd = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, path, rd)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func parseBotsResp(t *testing.T, w *httptest.ResponseRecorder) []map[string]json.RawMessage {
	t.Helper()
	var out struct {
		Bots []map[string]json.RawMessage `json:"bots"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("parse GET /api/bots body %q: %v", w.Body.String(), err)
	}
	return out.Bots
}

func parseBotResp(t *testing.T, w *httptest.ResponseRecorder) map[string]json.RawMessage {
	t.Helper()
	var out struct {
		Bot map[string]json.RawMessage `json:"bot"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("parse PATCH response %q: %v", w.Body.String(), err)
	}
	return out.Bot
}

// execConfigOf 取出 bot 的 exec_config，转成 map 以便逐键断言。
func execConfigOf(t *testing.T, bot map[string]json.RawMessage) map[string]interface{} {
	t.Helper()
	raw, ok := bot["exec_config"]
	if !ok {
		t.Fatal("bot 缺 exec_config 键")
	}
	var ec map[string]interface{}
	if err := json.Unmarshal(raw, &ec); err != nil {
		t.Fatalf("exec_config 不是对象 %q: %v", string(raw), err)
	}
	return ec
}

// assertFiveKeys 钉住 AC-1.1：五键齐全且 allowed_users 是数组（不是 null / 省略）。
func assertFiveKeys(t *testing.T, ec map[string]interface{}) {
	t.Helper()
	for _, k := range []string{"agent", "model", "project_path", "conversation_enabled", "allowed_users"} {
		if _, ok := ec[k]; !ok {
			t.Fatalf("exec_config 缺键 %q，实际键=%v", k, keysOf(ec))
		}
	}
	if _, ok := ec["allowed_users"].([]interface{}); !ok {
		t.Fatalf("exec_config.allowed_users 应为数组，实际 %T (%v)", ec["allowed_users"], ec["allowed_users"])
	}
}

func keysOf(m map[string]interface{}) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// 造一个可用的 project_path（真实存在的目录）。
func mkDir(t *testing.T, parts ...string) string {
	t.Helper()
	p := filepath.Join(parts...)
	if err := os.MkdirAll(p, 0o755); err != nil {
		t.Fatalf("MkdirAll %q: %v", p, err)
	}
	return p
}

// TestBotExecConfigListBotsHasAllFiveKeys · AC-1.1：每个 Bot 含 exec_config 五键，
// 且空值显式给出（allowed_users 是 [] 不是 null）。顺带断言响应不含 app_secret。
func TestBotExecConfigListBotsHasAllFiveKeys(t *testing.T) {
	_, r, store, _ := newBotExecTest(t)
	if _, err := store.Create(model.Bot{Channel: model.ChannelLark}); err != nil {
		t.Fatalf("Create: %v", err)
	}
	if _, err := store.Create(model.Bot{Channel: model.ChannelWeCom}); err != nil {
		t.Fatalf("Create second: %v", err)
	}

	w := botExecDo(r, http.MethodGet, "/api/bots", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/bots status = %d, want 200, body=%s", w.Code, w.Body.String())
	}
	bots := parseBotsResp(t, w)
	if len(bots) != 2 {
		t.Fatalf("GET /api/bots 返回 %d 台，want 2", len(bots))
	}
	for _, b := range bots {
		assertFiveKeys(t, execConfigOf(t, b))
	}
	// 元数据里绝不能出现密钥明文（AC-1.3 的后端边界）。
	if strings.Contains(w.Body.String(), "app_secret") {
		t.Fatal("GET /api/bots 响应含 app_secret")
	}
}

// TestBotExecConfigPatchRoundTrip · PATCH 写入 exec_config → 响应 / GET / store 三处一致。
func TestBotExecConfigPatchRoundTrip(t *testing.T) {
	_, r, store, _ := newBotExecTest(t)
	bot, err := store.Create(model.Bot{Channel: model.ChannelLark})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	proj := mkDir(t, t.TempDir(), "project")
	cfg := model.BotExecConfig{
		Agent:               "claude",
		Model:               "sonnet",
		ProjectPath:         proj,
		ConversationEnabled: true,
		AllowedUsers:        []string{"ou_a", "ou_b"},
	}

	w := botExecDo(r, http.MethodPatch, "/api/bots/"+bot.ID, botExecPatchBody{ExecConfig: &cfg})
	if w.Code != http.StatusOK {
		t.Fatalf("PATCH status = %d, want 200, body=%s", w.Code, w.Body.String())
	}
	assertFiveKeys(t, execConfigOf(t, parseBotResp(t, w)))

	// GET 列表回显
	bots := parseBotsResp(t, botExecDo(r, http.MethodGet, "/api/bots", nil))
	if len(bots) != 1 {
		t.Fatalf("GET 返回 %d 台，want 1", len(bots))
	}
	ec := execConfigOf(t, bots[0])
	assertFiveKeys(t, ec)
	if ec["agent"] != "claude" || ec["model"] != "sonnet" || ec["project_path"] != proj {
		t.Fatalf("GET exec_config 回显不符：%+v", ec)
	}
	if ec["conversation_enabled"] != true {
		t.Fatalf("conversation_enabled = %v, want true", ec["conversation_enabled"])
	}

	// store 内存态
	stored, _ := store.Get(bot.ID)
	if !reflect.DeepEqual(stored.ExecConfig, cfg) {
		t.Fatalf("store ExecConfig = %+v, want %+v", stored.ExecConfig, cfg)
	}
}

// TestBotExecConfigRejectInvalidProjectPath · AC-1.2（requirement.md 点名验法）：
// 非法 project_path → 400，且 Bot 配置（整份 exec_config）保持原值、不落盘。
func TestBotExecConfigRejectInvalidProjectPath(t *testing.T) {
	_, r, store, _ := newBotExecTest(t)
	bot, err := store.Create(model.Bot{Channel: model.ChannelLark})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	base := t.TempDir()
	valid := mkDir(t, base, "project")
	// 先写一份合法配置，作为「原值」基线。
	good := model.BotExecConfig{
		Agent:               "claude",
		Model:               "sonnet",
		ProjectPath:         valid,
		ConversationEnabled: true,
		AllowedUsers:        []string{"ou_1"},
	}
	w := botExecDo(r, http.MethodPatch, "/api/bots/"+bot.ID, botExecPatchBody{ExecConfig: &good})
	if w.Code != http.StatusOK {
		t.Fatalf("seed PATCH status = %d, want 200, body=%s", w.Code, w.Body.String())
	}
	before, _ := store.Get(bot.ID)
	if !reflect.DeepEqual(before.ExecConfig, good) {
		t.Fatalf("seed 未落盘：got %+v want %+v", before.ExecConfig, good)
	}

	// 一个真实文件（存在但不是目录）。
	filePath := filepath.Join(base, "afile.txt")
	if err := os.WriteFile(filePath, []byte("x"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	// 含 .. 段的原始字符串（不能用 filepath.Join，它会被 clean 掉）。
	dotdot := base + string(os.PathSeparator) + "a" + string(os.PathSeparator) + ".." + string(os.PathSeparator) + "b"
	cases := []struct {
		name string
		path string
	}{
		{"non_existent", filepath.Join(base, "does-not-exist")},
		{"is_a_file", filePath},
		{"dotdot_traversal", dotdot},
		{"relative_path", "relative/project"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := model.BotExecConfig{Agent: "claude", ProjectPath: tc.path}
			w := botExecDo(r, http.MethodPatch, "/api/bots/"+bot.ID, botExecPatchBody{ExecConfig: &cfg})
			if w.Code != http.StatusBadRequest {
				t.Fatalf("PATCH 非法路径 status = %d, want 400, body=%s", w.Code, w.Body.String())
			}
			after, _ := store.Get(bot.ID)
			if !reflect.DeepEqual(after.ExecConfig, before.ExecConfig) {
				t.Fatalf("非法路径改动了已存配置：got %+v want %+v", after.ExecConfig, before.ExecConfig)
			}
		})
	}
}

// TestBotExecConfigAllowedRootContainment · AC-1.2「解析后越出允许根目录」：
// validateExecConfig 传入显式 allowedRoot 时，project_path 解析后必须落在根内；
// 落在根外（同级目录 / 符号链接越界）一律拒绝，根内则放行。
func TestBotExecConfigAllowedRootContainment(t *testing.T) {
	base := t.TempDir()
	root := mkDir(t, base, "allowed")
	inside := mkDir(t, base, "allowed", "proj")
	outside := mkDir(t, base, "outside")

	if err := validateExecConfig(&model.BotExecConfig{ProjectPath: inside}, root); err != nil {
		t.Fatalf("project_path 在允许根内应通过：%v", err)
	}
	if err := validateExecConfig(&model.BotExecConfig{ProjectPath: outside}, root); err == nil {
		t.Fatal("project_path 越出允许根目录应被拒绝")
	}
}

// TestBotExecConfigRejectSymlinkEscape · AC-1.2「符号链接越界」：
// project_path 是指向允许根之外的符号链接时，validateExecConfig 必须拒绝。
// Windows 建目录符号链接需要特权，环境不支持时跳过（越界判定的主路径已由
// TestBotExecConfigAllowedRootContainment 覆盖，此处仅补真实符号链接输入）。
func TestBotExecConfigRejectSymlinkEscape(t *testing.T) {
	base := t.TempDir()
	root := mkDir(t, base, "allowed")
	outside := mkDir(t, base, "outside")
	link := filepath.Join(root, "escape")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("环境无法创建目录符号链接（Windows 需特权/开发者模式）：%v", err)
	}
	cfg := &model.BotExecConfig{ProjectPath: link}
	if err := validateExecConfig(cfg, root); err == nil {
		t.Fatal("符号链接指向允许根之外，validateExecConfig 应拒绝")
	}
}

// TestBotExecConfigNilPatchLeavesUntouched · 未传 exec_config（nil）时执行配置不变，
// 其它字段照常可改 —— 证明「没传」与「整体替换」是两件事。
func TestBotExecConfigNilPatchLeavesUntouched(t *testing.T) {
	_, r, store, _ := newBotExecTest(t)
	bot, _ := store.Create(model.Bot{Channel: model.ChannelLark})
	proj := mkDir(t, t.TempDir(), "project")
	cfg := model.BotExecConfig{Agent: "claude", ProjectPath: proj, AllowedUsers: []string{"ou_a"}}
	if w := botExecDo(r, http.MethodPatch, "/api/bots/"+bot.ID, botExecPatchBody{ExecConfig: &cfg}); w.Code != http.StatusOK {
		t.Fatalf("seed PATCH status = %d, body=%s", w.Code, w.Body.String())
	}
	before, _ := store.Get(bot.ID)

	name := "改个名字"
	if w := botExecDo(r, http.MethodPatch, "/api/bots/"+bot.ID, botExecPatchBody{Name: &name}); w.Code != http.StatusOK {
		t.Fatalf("name-only PATCH status = %d, body=%s", w.Code, w.Body.String())
	}
	after, _ := store.Get(bot.ID)
	if after.Name != name {
		t.Fatalf("name = %q, want %q", after.Name, name)
	}
	if !reflect.DeepEqual(after.ExecConfig, before.ExecConfig) {
		t.Fatalf("未传 exec_config 却改了执行配置：got %+v want %+v", after.ExecConfig, before.ExecConfig)
	}
}

// TestBotExecConfigEmptyProjectPathAllowed · project_path 为空 = 未配置（合法、可清空），
// 不做路径校验也不回落 cwd；其余四键照常保存。
func TestBotExecConfigEmptyProjectPathAllowed(t *testing.T) {
	_, r, store, _ := newBotExecTest(t)
	bot, _ := store.Create(model.Bot{Channel: model.ChannelLark})
	cfg := model.BotExecConfig{Agent: "claude", AllowedUsers: []string{"ou_a"}}
	w := botExecDo(r, http.MethodPatch, "/api/bots/"+bot.ID, botExecPatchBody{ExecConfig: &cfg})
	if w.Code != http.StatusOK {
		t.Fatalf("PATCH 空 project_path status = %d, want 200, body=%s", w.Code, w.Body.String())
	}
	stored, _ := store.Get(bot.ID)
	if stored.ExecConfig.ProjectPath != "" || stored.ExecConfig.Agent != "claude" {
		t.Fatalf("stored exec_config = %+v", stored.ExecConfig)
	}
}

// TestBotExecConfigAllowedUsersDedup · requirement UC-1「AllowedUsers 重复项去除」。
func TestBotExecConfigAllowedUsersDedup(t *testing.T) {
	_, r, store, _ := newBotExecTest(t)
	bot, _ := store.Create(model.Bot{Channel: model.ChannelLark})
	cfg := model.BotExecConfig{AllowedUsers: []string{"ou_a", " ou_a ", "ou_b", "", "  ", "ou_b"}}
	w := botExecDo(r, http.MethodPatch, "/api/bots/"+bot.ID, botExecPatchBody{ExecConfig: &cfg})
	if w.Code != http.StatusOK {
		t.Fatalf("PATCH status = %d, body=%s", w.Code, w.Body.String())
	}
	stored, _ := store.Get(bot.ID)
	want := []string{"ou_a", "ou_b"}
	if !reflect.DeepEqual(stored.ExecConfig.AllowedUsers, want) {
		t.Fatalf("AllowedUsers = %v, want %v", stored.ExecConfig.AllowedUsers, want)
	}
}
