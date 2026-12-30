// bots_test.go · TK-01 / N1 · Bot 执行配置（exec_config）的 HTTP 行为（AC-1.1、AC-1.2）。
//
// 定向单测：直接把 listBots / updateBot 挂到最小 gin engine 上（不接鉴权中间件），
// 覆盖「模型 + 存储 + API」同一处配置契约，不起整服务。
package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"pieqi/internal/core"
	"pieqi/internal/model"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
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

// TestBotPromptScope · B2 / AC-2.1 / AC-2.4 / AC-10.1：
// prompt-preview 透传 owner_key / identity / conversationId 作用域参数，
// 无参保持向后兼容并标注作用域来源；同员工两会话可区分且预览=注入。
func TestBotPromptScope(t *testing.T) {
	e := newBotMvpTest(t)
	b := e.seedBot(t, "只答可溯源数字", model.BotExecConfig{})
	ms := e.srv.memoryStore()
	if ms == nil {
		t.Fatal("memory store not derived from bot store")
	}
	ownerA := core.NormalizeOwnerKey("lark", "ou_a")
	ownerB := core.NormalizeOwnerKey("lark", "ou_b")
	_ = ms.AddEntry(b.ID, "", core.MemoryTierTeam, "团队记忆：口径统一")
	_ = ms.AddEntry(b.ID, ownerA, core.MemoryTierPersonal, "A 的私有记忆")
	_ = ms.AddEntry(b.ID, ownerB, core.MemoryTierPersonal, "B 的私有记忆")

	type blockDTO struct {
		Layer  string `json:"layer"`
		Source string `json:"source"`
		Text   string `json:"text"`
		Chars  int    `json:"chars"`
		Data   bool   `json:"data"`
	}
	type previewResp struct {
		Blocks []blockDTO `json:"blocks"`
		Total  int        `json:"total_chars"`
		Scope  struct {
			OwnerKey       string `json:"owner_key"`
			Identity       string `json:"identity"`
			ConversationID string `json:"conversationId"`
			Channel        string `json:"channel"`
			ChatType       string `json:"chat_type"`
			Source         string `json:"source"`
		} `json:"scope"`
	}
	getPreview := func(path string) previewResp {
		t.Helper()
		w := e.do(t, "GET", path, nil, true)
		if w.Code != 200 {
			t.Fatalf("preview %s code=%d body=%s", path, w.Code, w.Body.String())
		}
		var out previewResp
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatalf("parse preview: %v body=%s", err, w.Body.String())
		}
		if out.Total == 0 {
			for _, blk := range out.Blocks {
				out.Total += blk.Chars
			}
		}
		return out
	}
	// 无参：向后兼容，明确标注作用域来源 default。
	def := getPreview("/api/bots/" + b.ID + "/prompt-preview")
	if def.Scope.Source != "default" {
		t.Errorf("default scope source = %q, want default", def.Scope.Source)
	}
	if def.Scope.OwnerKey == "" || def.Scope.Identity == "" {
		t.Errorf("default scope not explicit: %+v", def.Scope)
	}
	if len(def.Blocks) < 4 {
		t.Errorf("default blocks = %d, want >=4 (incl memory placeholder)", len(def.Blocks))
	}

	// 带作用域：同员工两会话可区分。
	p1 := getPreview("/api/bots/" + b.ID + "/prompt-preview?owner_key=" + ownerA + "&identity=ou_a&conversationId=c1")
	p2 := getPreview("/api/bots/" + b.ID + "/prompt-preview?owner_key=" + ownerA + "&identity=ou_a&conversationId=c2")
	if p1.Scope.Source != "query" || p1.Scope.OwnerKey != ownerA || p1.Scope.ConversationID != "c1" {
		t.Errorf("query scope = %+v", p1.Scope)
	}
	findBlock := func(blocks []blockDTO, pred func(blockDTO) bool) blockDTO {
		for _, blk := range blocks {
			if pred(blk) {
				return blk
			}
		}
		return blockDTO{}
	}
	ctx1 := findBlock(p1.Blocks, func(b blockDTO) bool { return b.Layer == "CTX" })
	ctx2 := findBlock(p2.Blocks, func(b blockDTO) bool { return b.Layer == "CTX" })
	if ctx1.Text == ctx2.Text {
		t.Errorf("same employee two conversations CTX identical: %q", ctx1.Text)
	}
	if !strings.Contains(ctx1.Text, "会话：c1") || !strings.Contains(ctx2.Text, "会话：c2") {
		t.Errorf("CTX missing conversation scope: %q / %q", ctx1.Text, ctx2.Text)
	}
	personal1 := findBlock(p1.Blocks, func(b blockDTO) bool {
		return b.Layer == "MEM" && strings.Contains(b.Source, "个人记忆")
	})
	if !strings.Contains(personal1.Text, "A 的私有记忆") || strings.Contains(personal1.Text, "B 的私有记忆") {
		t.Errorf("personal scoped wrong: %q", personal1.Text)
	}
	if !personal1.Data {
		t.Errorf("memory block not marked data")
	}
	// 切回 c1：内容与第一次一致（不串台 / 不回退）。
	p1Again := getPreview("/api/bots/" + b.ID + "/prompt-preview?owner_key=" + ownerA + "&identity=ou_a&conversationId=c1")
	if len(p1Again.Blocks) != len(p1.Blocks) {
		t.Fatalf("switch back block count differs")
	}
	for i := range p1.Blocks {
		if p1.Blocks[i].Text != p1Again.Blocks[i].Text {
			t.Errorf("switch back block %d differs", i)
		}
	}
	// 预览 = 注入：同一作用域经同一 BotPromptBlocks 构造，记忆块逐字一致。
	scope := core.BotPromptScope{
		OwnerKey: ownerA, Identity: "ou_a", ConversationID: "c1",
		Channel: "lark", ChatType: "p2p", Source: "query", Memory: ms,
	}
	ctx := core.BotSenderContext{Channel: "lark", ChatType: "p2p", SenderID: "ou_a", At: time.Now()}
	injected := core.BotPromptBlocks("全局规则", b, ctx, scope)
	if len(injected) != len(p1.Blocks) {
		t.Fatalf("preview/injected block count differs: %d vs %d", len(p1.Blocks), len(injected))
	}
	for i := range injected {
		if injected[i].Layer != p1.Blocks[i].Layer {
			t.Errorf("block %d layer differs: %s vs %s", i, injected[i].Layer, p1.Blocks[i].Layer)
		}
		if injected[i].Layer == "MEM" && injected[i].Text != p1.Blocks[i].Text {
			t.Errorf("preview != injected memory block %d:\npreview=%q\ninject=%q", i, p1.Blocks[i].Text, injected[i].Text)
		}
	}
}

// TestBotMCPServers · AC-15.1 / AC-15.3：
// BotExecConfig 增 mcp_servers（键显式下发、缺省 []、存量兼容）；未知 server 保存 400
// 不落盘；prompt-preview 的 blocks 含 MCP 引导块且与真实注入同源。
func TestBotMCPServers(t *testing.T) {
	gin.SetMode(gin.TestMode)
	home := t.TempDir()
	bs, err := core.NewBotStore(filepath.Join(home, "bots"))
	if err != nil {
		t.Fatalf("NewBotStore: %v", err)
	}
	ts, err := core.NewTaskStore(filepath.Join(home, "tasks"))
	if err != nil {
		t.Fatalf("NewTaskStore: %v", err)
	}
	t.Cleanup(func() { _ = ts.Close() })
	reg := core.NewMCPRegistry(ts.Backend())
	if reg == nil {
		t.Fatal("NewMCPRegistry nil")
	}
	runner := core.NewTaskRunner(zap.NewNop(), ts, nil, core.NewEventBus(), nil, "全局规则", "bypassPermissions", false, "", 0, nil, 0, 0)
	srv := &Server{bots: bs, mcpServers: reg, runner: runner}
	r := gin.New()
	r.GET("/api/bots", srv.listBots)
	r.PATCH("/api/bots/:id", srv.updateBot)
	r.GET("/api/bots/:id/prompt-preview", srv.getBotPromptPreview)

	bot, err := bs.Create(model.Bot{Channel: model.ChannelLark, Name: "小派", SysPrompt: "只答可溯源数字"})
	if err != nil {
		t.Fatalf("Create bot: %v", err)
	}
	// 未绑定：mcp_servers 键显式下发且为 []（不是 null）。
	bots := parseBotsResp(t, botExecDo(r, http.MethodGet, "/api/bots", nil))
	if len(bots) != 1 {
		t.Fatalf("GET bots=%d", len(bots))
	}
	ec := execConfigOf(t, bots[0])
	rawList, ok := ec["mcp_servers"]
	if !ok {
		t.Fatalf("exec_config missing mcp_servers key: %v", keysOf(ec))
	}
	if arr, ok := rawList.([]interface{}); !ok || len(arr) != 0 {
		t.Fatalf("exec_config.mcp_servers=%v (%T), want []", rawList, rawList)
	}

	sta, err := reg.Create(model.MCPServer{
		Name: "sta-stocks", Transport: "stdio", Command: "sta-mcp", Enabled: true,
		ReadonlyTools: []string{"query_holdings", "get_quote"},
		Tools: []model.MCPTool{
			{Name: "query_holdings", Description: "查询自选股持仓", Readonly: true},
			{Name: "get_quote", Description: "查询实时行情", Readonly: true},
		},
	})
	if err != nil {
		t.Fatalf("create MCP server: %v", err)
	}
	unbound, err := reg.Create(model.MCPServer{
		Name: "other-srv", Transport: "stdio", Command: "other-mcp", Enabled: true,
		Tools: []model.MCPTool{{Name: "unbound_tool", Description: "未绑定工具", Readonly: true}},
	})
	if err != nil {
		t.Fatalf("create unbound MCP server: %v", err)
	}
	_ = unbound

	// 未知 server：400 且不落盘（store 仍为空绑定）。
	proj := mkDir(t, t.TempDir(), "project")
	badCfg := model.BotExecConfig{
		Agent: "claude", ProjectPath: proj, MCPServers: []string{"no-such-server"},
	}
	w := botExecDo(r, http.MethodPatch, "/api/bots/"+bot.ID, botExecPatchBody{ExecConfig: &badCfg})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("unknown MCP server PATCH status=%d, want 400 body=%s", w.Code, w.Body.String())
	}
	if stored, _ := bs.Get(bot.ID); len(stored.ExecConfig.MCPServers) != 0 {
		t.Fatalf("unknown server binding persisted: %v", stored.ExecConfig.MCPServers)
	}

	// 合法绑定：保存回显 + store 落盘。
	goodCfg := model.BotExecConfig{
		Agent: "claude", ProjectPath: proj, MCPServers: []string{sta.ID},
	}
	w = botExecDo(r, http.MethodPatch, "/api/bots/"+bot.ID, botExecPatchBody{ExecConfig: &goodCfg})
	if w.Code != http.StatusOK {
		t.Fatalf("valid MCP binding PATCH status=%d body=%s", w.Code, w.Body.String())
	}
	ec = execConfigOf(t, parseBotResp(t, w))
	arr, ok := ec["mcp_servers"].([]interface{})
	if !ok || len(arr) != 1 || arr[0] != sta.ID {
		t.Fatalf("exec_config.mcp_servers=%v, want [%s]", ec["mcp_servers"], sta.ID)
	}
	stored, _ := bs.Get(bot.ID)
	if !reflect.DeepEqual(stored.ExecConfig.MCPServers, []string{sta.ID}) {
		t.Fatalf("store MCPServers=%v", stored.ExecConfig.MCPServers)
	}

	// AC-15.3：prompt-preview blocks 含 MCP 引导块，且与真实注入（同一组装函数）逐字一致。
	w = botExecDo(r, http.MethodGet, "/api/bots/"+bot.ID+"/prompt-preview", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("prompt-preview status=%d body=%s", w.Code, w.Body.String())
	}
	var preview struct {
		Blocks []core.BotPromptBlock `json:"blocks"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &preview); err != nil {
		t.Fatalf("parse preview: %v", err)
	}
	var previewMCP *core.BotPromptBlock
	for i := range preview.Blocks {
		if preview.Blocks[i].Layer == "MCP" {
			previewMCP = &preview.Blocks[i]
		}
	}
	if previewMCP == nil {
		t.Fatalf("preview blocks missing MCP guide: %+v", preview.Blocks)
	}
	for _, want := range []string{"sta-stocks", "query_holdings", "查询自选股持仓", "数字必须来自工具", "无溯源不下结论"} {
		if !strings.Contains(previewMCP.Text, want) {
			t.Errorf("preview MCP block missing %q: %s", want, previewMCP.Text)
		}
	}
	if strings.Contains(previewMCP.Text, "unbound_tool") || strings.Contains(previewMCP.Text, "other-srv") {
		t.Fatalf("preview leaked unbound tool: %s", previewMCP.Text)
	}
	// 真实注入使用同一 BotPromptBlocks + 同一作用域（默认 scope=default）。
	injected := core.BotPromptBlocks("全局规则", stored, core.BotSenderContext{
		Channel: "debug", ChatType: "console", SenderID: "debug-admin", SenderLabel: "管理员",
	}, core.BotPromptScope{
		OwnerKey: "web:debug-admin", Identity: "debug-admin", Source: "default",
		Memory: core.NewBotMemoryStore(bs.Dir()), MCPServers: reg.BoundServers(stored),
	})
	var injectedMCP *core.BotPromptBlock
	for i := range injected {
		if injected[i].Layer == "MCP" {
			injectedMCP = &injected[i]
		}
	}
	if injectedMCP == nil || injectedMCP.Text != previewMCP.Text || injectedMCP.Source != previewMCP.Source {
		t.Fatalf("preview MCP block != injected block:\npreview=%+v\ninjected=%+v", previewMCP, injectedMCP)
	}
	if !strings.Contains(core.AssembleBotPrompt(injected, "查我的自选股"), previewMCP.Text) {
		t.Fatal("assembled task prompt missing MCP guide block")
	}
}

// TestBotWebChat · P1-D / TK-13（AC-22.2 / AC-22.5 / AC-22.6）：
// POST /api/bots/:id/chat 复用 bot_flow（OriginChannel=web、身份=管理员、Conversation/
// Topic/Turn 续接、同规则、无 debug 标记）；失败返回可操作错误卡；旧 debug 入口 410。
func TestBotWebChat(t *testing.T) {
	e := newBotMvpTest(t)
	conv := core.NewConversationService(e.tasks.Backend())
	e.srv.SetBotFlow(core.NewBotFlow(core.BotFlowConfig{
		Bots:            e.bots,
		Store:           e.tasks,
		Runner:          e.srv.runner,
		Bus:             e.srv.bus,
		Memory:          e.srv.memoryStore(),
		AppendTurn:      conv.AppendTurn,
		NewTopic:        conv.NewTopic,
		BindTurnTask:    conv.BindTurnTask,
		StartTask:       func(context.Context, *model.Task) {},
		GlobalSysPrompt: e.srv.runner.GlobalSysPrompt,
	}))
	e.r.POST("/api/bots/:id/chat", e.srv.postBotChat)
	e.r.POST("/api/bots/:id/chat/decision", e.srv.postBotChatDecision)

	project := t.TempDir()
	b := e.seedBot(t, "只答可溯源数字", model.BotExecConfig{
		Agent: "claude", ProjectPath: project,
		ConversationEnabled: true, AllowedUsers: []string{"ou_other"},
	})

	type chatResp struct {
		Status         string      `json:"status"`
		Code           string      `json:"code"`
		Reply          string      `json:"reply"`
		Replayed       bool        `json:"replayed"`
		Error          string      `json:"error"`
		ConversationID string      `json:"conversation_id"`
		TopicID        string      `json:"topic_id"`
		TurnID         string      `json:"turn_id"`
		Task           *model.Task `json:"task"`
		Action         *struct {
			Label string `json:"label"`
			Route string `json:"route"`
		} `json:"action"`
	}
	doChat := func(body map[string]any) (*httptest.ResponseRecorder, chatResp) {
		t.Helper()
		w := e.do(t, "POST", "/api/bots/"+b.ID+"/chat", body, true)
		var out chatResp
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w, out
	}

	w, resp := doChat(map[string]any{
		"message": "你好", "conversation_id": "conv-api-1", "message_id": "wm-api-1",
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("chat code=%d body=%s", w.Code, w.Body.String())
	}
	if resp.Task == nil || resp.Task.OriginChannel != "web" || resp.Task.OriginIdentity != "admin" ||
		resp.Task.OriginBotID != b.ID {
		t.Fatalf("chat task origin = %+v", resp.Task)
	}
	if strings.Contains(strings.ToLower(resp.Task.Prompt), "debug") {
		t.Errorf("web chat prompt carries debug marker: %q", resp.Task.Prompt)
	}
	if resp.ConversationID == "" || resp.TopicID == "" || resp.TurnID == "" {
		t.Fatalf("missing conversation/topic/turn: %+v", resp)
	}
	c, ok, err := e.tasks.Backend().GetConversationByTriple(b.ID, "conv-api-1", "admin")
	if err != nil || !ok || c.ID != resp.ConversationID {
		t.Fatalf("conversation not stored: ok=%v err=%v c=%+v", ok, err, c)
	}
	turns, _ := e.tasks.Backend().ListTurns(resp.TopicID)
	if len(turns) != 1 || turns[0].TaskID != resp.Task.ID {
		t.Fatalf("turn not bound: %+v", turns)
	}

	// 同一会话续接（同 Conversation / Topic），不同 message_id 建第二个任务。
	if err := conv.BindSessionByTriple(b.ID, "conv-api-1", "admin", "sess-api"); err != nil {
		t.Fatal(err)
	}
	w, resp2 := doChat(map[string]any{
		"message": "第二问", "conversation_id": "conv-api-1", "message_id": "wm-api-2",
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("chat2 code=%d body=%s", w.Code, w.Body.String())
	}
	if resp2.ConversationID != resp.ConversationID || resp2.TopicID != resp.TopicID ||
		resp2.Task.ClaudeSessionID != "sess-api" {
		t.Errorf("continuation = %+v vs %+v", resp2, resp)
	}
	// 回传响应里的 conversation_id（Conversation 记录 id）也能续接同一会话。
	w, resp3 := doChat(map[string]any{
		"message": "第三问", "conversation_id": resp.ConversationID,
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("chat3 code=%d body=%s", w.Code, w.Body.String())
	}
	if resp3.ConversationID != resp.ConversationID || resp3.TopicID != resp.TopicID {
		t.Errorf("conversation_id echo did not continue: %+v vs %+v", resp3, resp)
	}
	if got := len(e.tasks.List()); got != 3 {
		t.Fatalf("tasks=%d, want 3", got)
	}

	// 可操作错误卡：原因 + 修复入口；不建任务。
	before := len(e.tasks.List())
	emptyBot := e.seedBot(t, "", model.BotExecConfig{})
	w = e.do(t, "POST", "/api/bots/"+emptyBot.ID+"/chat", map[string]any{"message": "hi"}, true)
	if w.Code != http.StatusConflict {
		t.Fatalf("unconfigured chat code=%d body=%s", w.Code, w.Body.String())
	}
	var errCard chatResp
	_ = json.Unmarshal(w.Body.Bytes(), &errCard)
	if errCard.Error == "" || errCard.Code != "not_configured" || errCard.Action == nil ||
		!strings.Contains(errCard.Action.Route, emptyBot.ID) {
		t.Errorf("error card = %+v body=%s", errCard, w.Body.String())
	}
	if got := len(e.tasks.List()); got != before {
		t.Errorf("error path created tasks: %d -> %d", before, got)
	}
	w, emptyResp := doChat(map[string]any{"message": "  "})
	if w.Code != http.StatusBadRequest || emptyResp.Code != "empty_message" {
		t.Errorf("empty message = code=%d resp=%+v", w.Code, emptyResp)
	}

	// 旧调试入口已废弃：410 Gone + 可操作 hint（不再是正式建任务入口）。
	rDebug := gin.New()
	rDebug.POST("/api/bots/:id/debug", e.srv.deprecatedBotDebug)
	w = botExecDo(rDebug, http.MethodPost, "/api/bots/"+b.ID+"/debug", map[string]any{"message": "hi"})
	if w.Code != http.StatusGone {
		t.Fatalf("deprecated debug code=%d body=%s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "debug_deprecated") ||
		!strings.Contains(w.Body.String(), "/api/bots/") {
		t.Errorf("deprecated debug body = %s", w.Body.String())
	}

	// 内嵌审批 API：找不到决策给可操作错误卡；非法动作 400。
	w = e.do(t, "POST", "/api/bots/"+b.ID+"/chat/decision", map[string]any{
		"task_id": "no-such-task", "decision_id": "d-x", "choice": "approve",
	}, true)
	if w.Code != http.StatusNotFound {
		t.Fatalf("decision missing task code=%d body=%s", w.Code, w.Body.String())
	}
	var decErr chatResp
	_ = json.Unmarshal(w.Body.Bytes(), &decErr)
	if decErr.Code != "not_found" || decErr.Action == nil {
		t.Errorf("decision error card = %+v", decErr)
	}
	w = e.do(t, "POST", "/api/bots/"+b.ID+"/chat/decision", map[string]any{
		"task_id": resp.Task.ID, "decision_id": "d-x", "choice": "maybe",
	}, true)
	if w.Code != http.StatusBadRequest {
		t.Errorf("invalid decision choice code=%d body=%s", w.Code, w.Body.String())
	}
}

// --- 员工 P1-C：角色模板 / 最近活动 / 渠道健康 API（AC-20.1、AC-20.2、AC-21.1） ---

func newBotP1CTest(t *testing.T) (*Server, *gin.Engine, *core.BotStore, *core.TaskStore) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	dir := apiTestTempDir(t)
	bs, err := core.NewBotStore(filepath.Join(dir, "bots"))
	if err != nil {
		t.Fatalf("NewBotStore: %v", err)
	}
	ts, err := core.NewTaskStore(filepath.Join(dir, "tasks"))
	if err != nil {
		t.Fatalf("NewTaskStore: %v", err)
	}
	t.Cleanup(func() { _ = ts.Close() })
	srv := &Server{bots: bs, store: ts}
	r := gin.New()
	r.GET("/api/bots/role-templates", srv.listBotRoleTemplates)
	r.POST("/api/bots", srv.createBot)
	r.PATCH("/api/bots/:id", srv.updateBot)
	r.GET("/api/bots/:id/activity", srv.getBotActivity)
	r.GET("/api/bots/:id/channel-health", srv.getBotChannelHealth)
	return srv, r, bs, ts
}

func TestBotRoleTemplatesAPI(t *testing.T) {
	_, r, store, _ := newBotP1CTest(t)

	// GET 预置 3 个模板，各含人设 / 职责 / 工具引导三段。
	w := botExecDo(r, http.MethodGet, "/api/bots/role-templates", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("GET role-templates code=%d body=%s", w.Code, w.Body.String())
	}
	var list struct {
		Templates []core.BotRoleTemplate `json:"templates"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Templates) != 3 {
		t.Fatalf("templates = %d, want 3", len(list.Templates))
	}
	for _, tpl := range list.Templates {
		if tpl.Persona == "" || tpl.Duties == "" || tpl.ToolGuide == "" || tpl.Prompt == "" {
			t.Errorf("template %s missing sections", tpl.ID)
		}
	}

	// 未知模板 400 且不落盘。
	w = botExecDo(r, http.MethodPost, "/api/bots", map[string]any{
		"channel": "lark", "name": "bad", "role_template": "unknown-template",
	})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("unknown template create code=%d, want 400", w.Code)
	}
	if got := len(store.List()); got != 0 {
		t.Fatalf("unknown template persisted %d bots", got)
	}

	// 模板创建 → SysPrompt 落到模板全文，可继续编辑。
	w = botExecDo(r, http.MethodPost, "/api/bots", map[string]any{
		"channel": "lark", "name": "数据员", "role_template": "qa",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("create with template code=%d body=%s", w.Code, w.Body.String())
	}
	bot := parseBotResp(t, w)
	_ = bot
	created := store.List()[0]
	tpl, _ := core.BotRoleTemplateByID("qa")
	if created.SysPrompt != tpl.Prompt {
		t.Fatalf("created SysPrompt not template prompt")
	}

	// 编辑员工：未知模板 400 不改已存提示词；合法模板覆盖到 SysPrompt。
	w = botExecDo(r, http.MethodPatch, "/api/bots/"+created.ID, map[string]any{"role_template": "nope"})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("unknown template patch code=%d, want 400", w.Code)
	}
	if after, _ := store.Get(created.ID); after.SysPrompt != tpl.Prompt {
		t.Fatal("unknown template patch changed SysPrompt")
	}
	w = botExecDo(r, http.MethodPatch, "/api/bots/"+created.ID, map[string]any{"role_template": "review"})
	if w.Code != http.StatusOK {
		t.Fatalf("patch template code=%d body=%s", w.Code, w.Body.String())
	}
	review, _ := core.BotRoleTemplateByID("review")
	if after, _ := store.Get(created.ID); after.SysPrompt != review.Prompt {
		t.Fatal("patch role_template did not land in SysPrompt")
	}
	// 显式 sys_prompt 优先（模板选中后可继续编辑）。
	custom := "自定义提示词"
	w = botExecDo(r, http.MethodPatch, "/api/bots/"+created.ID, map[string]any{
		"role_template": "req", "sys_prompt": custom,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("patch template+prompt code=%d body=%s", w.Code, w.Body.String())
	}
	if after, _ := store.Get(created.ID); after.SysPrompt != custom {
		t.Fatalf("explicit sys_prompt should win, got %q", after.SysPrompt)
	}
}

func TestBotActivityAPI(t *testing.T) {
	_, r, store, ts := newBotP1CTest(t)
	bot, err := store.Create(model.Bot{Channel: model.ChannelLark, Name: "小派"})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	mk := func(ch string, st model.TaskStatus, ago time.Duration) {
		task, err := ts.Create(&model.Task{
			OriginBotID: bot.ID, OriginChannel: ch, Status: st, Prompt: "p",
		})
		if err != nil {
			t.Fatal(err)
		}
		fin := now.Add(-ago)
		_, _ = ts.Update(task.ID, func(tt *model.Task) bool {
			tt.Status = st
			tt.FinishedAt = &fin
			tt.UpdatedAt = fin
			return true
		})
	}
	mk("web", model.TaskCompleted, 3*time.Minute)
	mk("lark", model.TaskCompleted, 2*time.Minute)
	mk("lark", model.TaskFailed, time.Minute)

	w := botExecDo(r, http.MethodGet, "/api/bots/"+bot.ID+"/activity?limit=10", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("activity code=%d body=%s", w.Code, w.Body.String())
	}
	var resp struct {
		Activity core.BotActivityStats `json:"activity"`
		Total    int                   `json:"total"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Total != 3 || resp.Activity.WebCount != 1 || resp.Activity.FeishuCount != 2 {
		t.Errorf("activity = %+v", resp.Activity)
	}
	if !resp.Activity.NoDebugIsolation || resp.Activity.DebugIsolated {
		t.Errorf("debug isolation flags wrong: %+v", resp.Activity)
	}
	if resp.Activity.SuccessRate <= 0 {
		t.Errorf("success rate = %v", resp.Activity.SuccessRate)
	}
	// 非法 limit 400。
	if w := botExecDo(r, http.MethodGet, "/api/bots/"+bot.ID+"/activity?limit=abc", nil); w.Code != http.StatusBadRequest {
		t.Errorf("bad limit code=%d, want 400", w.Code)
	}
	// 不存在员工 404。
	if w := botExecDo(r, http.MethodGet, "/api/bots/no-such/activity", nil); w.Code != http.StatusNotFound {
		t.Errorf("missing bot activity code=%d, want 404", w.Code)
	}
}

func TestBotChannelHealthAPI(t *testing.T) {
	_, r, store, _ := newBotP1CTest(t)
	bot, err := store.Create(model.Bot{Channel: model.ChannelLark, Name: "小派"})
	if err != nil {
		t.Fatal(err)
	}
	w := botExecDo(r, http.MethodGet, "/api/bots/"+bot.ID+"/channel-health", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("channel-health code=%d body=%s", w.Code, w.Body.String())
	}
	var resp struct {
		Health core.BotChannelHealth `json:"health"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if !resp.Health.Bound || resp.Health.Channel != "lark" {
		t.Errorf("health = %+v", resp.Health)
	}
	if resp.Health.Status != core.ChannelStatusUnknown {
		t.Errorf("health status without provider = %q, want unknown", resp.Health.Status)
	}
	if w := botExecDo(r, http.MethodGet, "/api/bots/no-such/channel-health", nil); w.Code != http.StatusNotFound {
		t.Errorf("missing bot health code=%d, want 404", w.Code)
	}
}
