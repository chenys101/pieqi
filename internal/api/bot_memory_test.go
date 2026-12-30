package api

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"pieqi/internal/core"
	"pieqi/internal/model"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

type botMemoryEnv struct {
	srv    *Server
	r      *gin.Engine
	bots   *core.BotStore
	memory *core.BotMemoryStore
	bot    model.Bot
}

func newBotMemoryTest(t *testing.T) *botMemoryEnv {
	t.Helper()
	gin.SetMode(gin.TestMode)
	home := t.TempDir()
	bs, err := core.NewBotStore(home + "/bots")
	if err != nil {
		t.Fatal(err)
	}
	ts, err := core.NewTaskStore(home + "/tasks")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ts.Close() })
	bus := core.NewEventBus()
	runner := core.NewTaskRunner(zap.NewNop(), ts, nil, bus, nil, "全局规则", "bypassPermissions", false, "", 0, nil, 0, 2)
	ms := core.NewBotMemoryStore(bs.Dir())
	srv := &Server{auth: newAuthSvcForTest(t), bots: bs, memory: ms, store: ts, runner: runner, bus: bus}
	bot, err := bs.Create(model.Bot{Channel: model.ChannelLark, Name: "小派", SysPrompt: "只答可溯源数字"})
	if err != nil {
		t.Fatal(err)
	}
	r := gin.New()
	gate := srv.auth.BindOpGateMiddleware()
	r.GET("/api/bots/:id/prompt-preview", gate, srv.getBotPromptPreview)
	r.GET("/api/bots/:id/memory", gate, srv.listBotMemory)
	r.GET("/api/bots/:id/memory/file", gate, srv.getBotMemoryFile)
	r.PUT("/api/bots/:id/memory/section", gate, srv.editBotMemorySection)
	r.POST("/api/bots/:id/memory/section", gate, srv.editBotMemorySection)
	r.GET("/api/bots/:id/memory/search", gate, srv.searchBotMemory)
	r.POST("/api/bots/:id/memory/search", gate, srv.searchBotMemory)
	r.GET("/api/bots/:id/memory/export", gate, srv.exportBotMemory)
	r.POST("/api/bots/:id/memory/import/preview", gate, srv.previewBotMemoryImport)
	r.POST("/api/bots/:id/memory/import/apply", gate, srv.applyBotMemoryImport)
	r.POST("/api/bots/:id/memory/entries", gate, srv.addBotMemoryEntry)
	return &botMemoryEnv{srv: srv, r: r, bots: bs, memory: ms, bot: bot}
}

func (e *botMemoryEnv) do(t *testing.T, method, path string, body any, internal bool) *httptest.ResponseRecorder {
	t.Helper()
	raw := []byte(nil)
	if body != nil {
		switch b := body.(type) {
		case []byte:
			raw = b
		case string:
			raw = []byte(b)
		default:
			raw, _ = json.Marshal(body)
		}
	}
	req := httptest.NewRequest(method, path, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	if internal {
		req.RemoteAddr = "127.0.0.1:5555"
	} else {
		req.RemoteAddr = "192.0.2.9:5555"
	}
	w := httptest.NewRecorder()
	e.r.ServeHTTP(w, req)
	return w
}

func TestBotMemoryAPI(t *testing.T) {
	e := newBotMemoryTest(t)
	id := e.bot.ID

	// 空态：无文件时 files 为空、empty=true（AC-12.1）。
	w := e.do(t, "GET", "/api/bots/"+id+"/memory", nil, true)
	if w.Code != 200 {
		t.Fatalf("list empty code=%d body=%s", w.Code, w.Body.String())
	}
	var listResp struct {
		Files []core.MemoryFileInfo `json:"files"`
		Empty bool                  `json:"empty"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &listResp)
	if len(listResp.Files) != 0 || !listResp.Empty {
		t.Fatalf("empty state wrong: %s", w.Body.String())
	}

	// 预置四类文件。
	_ = e.memory.WriteFile(id, core.MemoryFileSoul, "## 人设\n你是数据问答员工。\n\n## 职责\n只答可溯源数字。\n")
	_ = e.memory.WriteFile(id, core.MemoryFileProfile, "## 画像\n偏好表格。\n")
	_ = e.memory.AddEntry(id, "", core.MemoryTierTeam, "团队规则：数字必须带来源")
	_, _ = e.memory.AppendDailyNote(id, "今天聊了自选股", time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC))

	w = e.do(t, "GET", "/api/bots/"+id+"/memory", nil, true)
	if w.Code != 200 {
		t.Fatalf("list code=%d", w.Code)
	}
	_ = json.Unmarshal(w.Body.Bytes(), &listResp)
	if listResp.Empty || len(listResp.Files) < 4 {
		t.Fatalf("list after writes = %s", w.Body.String())
	}
	names := map[string]bool{}
	for _, f := range listResp.Files {
		names[f.Name] = true
	}
	for _, want := range []string{"SOUL.md", "PROFILE.md", "MEMORY.md", "memory/2026-12-29.md"} {
		if !names[want] {
			t.Errorf("list missing %q: %v", want, names)
		}
	}

	// 读取文件 + 章节。
	w = e.do(t, "GET", "/api/bots/"+id+"/memory/file?name=SOUL.md", nil, true)
	if w.Code != 200 {
		t.Fatalf("get file code=%d body=%s", w.Code, w.Body.String())
	}
	var fileResp struct {
		Name     string               `json:"name"`
		Content  string               `json:"content"`
		Chars    int                  `json:"chars"`
		Sections []core.MemorySection `json:"sections"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &fileResp)
	if !strings.Contains(fileResp.Content, "只答可溯源数字") || len(fileResp.Sections) != 2 {
		t.Fatalf("file resp = %+v", fileResp)
	}
	// 选中章节：编辑器只含该章节，其余不动（AC-12.2）。
	w = e.do(t, "GET", "/api/bots/"+id+"/memory/file?name=SOUL.md&heading=职责", nil, true)
	if w.Code != 200 {
		t.Fatalf("get section code=%d body=%s", w.Code, w.Body.String())
	}
	var sectionResp struct {
		Section *core.MemorySection `json:"section"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &sectionResp)
	if sectionResp.Section == nil || sectionResp.Section.Heading != "职责" ||
		!strings.Contains(sectionResp.Section.Text, "只答可溯源数字") ||
		strings.Contains(sectionResp.Section.Text, "你是数据问答员工") {
		t.Fatalf("selected section wrong: %+v", sectionResp.Section)
	}
	// 列表项含文件内容（design §3.2：文件列表+内容）。
	w = e.do(t, "GET", "/api/bots/"+id+"/memory", nil, true)
	var listWithContent struct {
		Files []core.MemoryFileInfo `json:"files"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &listWithContent)
	for _, f := range listWithContent.Files {
		if f.Name == "SOUL.md" && !strings.Contains(f.Content, "只答可溯源数字") {
			t.Errorf("list item missing content: %+v", f)
		}
	}

	// 章节编辑：保存回读一致。
	w = e.do(t, "PUT", "/api/bots/"+id+"/memory/section", map[string]any{
		"file": "SOUL.md", "heading": "职责", "content": "## 职责\n先查工具再回答。\n",
	}, true)
	if w.Code != 200 {
		t.Fatalf("edit section code=%d body=%s", w.Code, w.Body.String())
	}
	var editResp struct {
		Content string `json:"content"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &editResp)
	w2 := e.do(t, "GET", "/api/bots/"+id+"/memory/file?name=SOUL.md", nil, true)
	_ = json.Unmarshal(w2.Body.Bytes(), &fileResp)
	if fileResp.Content != editResp.Content || !strings.Contains(fileResp.Content, "先查工具再回答") {
		t.Fatalf("save then get mismatch: %q vs %q", editResp.Content, fileResp.Content)
	}

	// 多匹配歧义拒绝 + 无匹配拒绝（不静默覆盖、不改文件）。
	dup := "## 人设\nA\n\n## 人设\nB\n"
	_ = e.memory.WriteFile(id, core.MemoryFileProfile, dup)
	w = e.do(t, "PUT", "/api/bots/"+id+"/memory/section", map[string]any{
		"file": "PROFILE.md", "heading": "人设", "content": "## 人设\nC\n",
	}, true)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "section_ambiguous") {
		t.Fatalf("ambiguous code=%d body=%s", w.Code, w.Body.String())
	}
	got, _ := e.memory.ReadFile(id, core.MemoryFileProfile)
	if got != dup {
		t.Fatalf("ambiguous modified file: %q", got)
	}
	w = e.do(t, "PUT", "/api/bots/"+id+"/memory/section", map[string]any{
		"file": "PROFILE.md", "heading": "不存在", "content": "## 不存在\nx\n",
	}, true)
	if w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), "section_not_found") {
		t.Fatalf("missing section code=%d body=%s", w.Code, w.Body.String())
	}
	got2, _ := e.memory.ReadFile(id, core.MemoryFileProfile)
	if got2 != dup {
		t.Fatalf("missing section modified file")
	}

	// 关键词检索：文件名 + 行号 + 80 字片段 + 相关度。
	w = e.do(t, "GET", "/api/bots/"+id+"/memory/search?q=数字", nil, true)
	if w.Code != 200 {
		t.Fatalf("search code=%d body=%s", w.Code, w.Body.String())
	}
	// POST search 同样可用。
	if wPost := e.do(t, "POST", "/api/bots/"+id+"/memory/search", map[string]any{"q": "数字"}, true); wPost.Code != 200 {
		t.Fatalf("POST search code=%d body=%s", wPost.Code, wPost.Body.String())
	}
	// 无命中明确空态。
	wEmpty := e.do(t, "GET", "/api/bots/"+id+"/memory/search?q=不存在关键词xyz", nil, true)
	var emptySearch struct {
		Hits  []core.MemorySearchHit `json:"hits"`
		Count int                    `json:"count"`
	}
	_ = json.Unmarshal(wEmpty.Body.Bytes(), &emptySearch)
	if emptySearch.Count != 0 || emptySearch.Hits == nil {
		t.Errorf("no-hit search should return empty hits array: %s", wEmpty.Body.String())
	}
	var searchResp struct {
		Hits  []core.MemorySearchHit `json:"hits"`
		Count int                    `json:"count"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &searchResp)
	if searchResp.Count == 0 || len(searchResp.Hits) == 0 {
		t.Fatalf("search no hits: %s", w.Body.String())
	}
	h := searchResp.Hits[0]
	if h.File == "" || h.Line <= 0 || h.Snippet == "" || h.Score <= 0 {
		t.Errorf("search hit incomplete: %+v", h)
	}

	// 导出 ZIP：包含记忆文件（含每日笔记）。
	w = e.do(t, "GET", "/api/bots/"+id+"/memory/export", nil, true)
	if w.Code != 200 {
		t.Fatalf("export code=%d body=%s", w.Code, w.Body.String())
	}
	if ct := w.Header().Get("Content-Type"); !strings.Contains(ct, "zip") {
		t.Errorf("export content-type=%q", ct)
	}
	zr, err := zip.NewReader(bytes.NewReader(w.Body.Bytes()), int64(w.Body.Len()))
	if err != nil {
		t.Fatalf("export not zip: %v", err)
	}
	zipNames := map[string]string{}
	for _, f := range zr.File {
		rc, _ := f.Open()
		b, _ := io.ReadAll(rc)
		_ = rc.Close()
		zipNames[f.Name] = string(b)
	}
	for _, want := range []string{"SOUL.md", "PROFILE.md", "MEMORY.md", "memory/2026-12-29.md"} {
		if _, ok := zipNames[want]; !ok {
			t.Errorf("export zip missing %q: %v", want, keysOfStringMap(zipNames))
		}
	}

	// 导入干跑：分类 create / update / skip，且不写任何文件（AC-23.3）。
	curSoul, _ := e.memory.ReadFile(id, core.MemoryFileSoul)
	curMem, _ := e.memory.ReadFile(id, core.MemoryFileMemory)
	importPayload := map[string]any{
		"files": []map[string]any{
			{"name": "SOUL.md", "content": "## 人设\n更新后的人设\n"},
			{"name": "memory/2026-12-30.md", "content": "- 新一天笔记\n"},
			{"name": "MEMORY.md", "content": curMem},
			{"name": "../escape.md", "content": "bad"},
		},
	}
	w = e.do(t, "POST", "/api/bots/"+id+"/memory/import/preview", importPayload, true)
	if w.Code != 200 {
		t.Fatalf("import preview code=%d body=%s", w.Code, w.Body.String())
	}
	var prevResp struct {
		Files  []memoryImportPreviewItem `json:"files"`
		Counts map[string]int            `json:"counts"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &prevResp)
	if prevResp.Counts["create"] != 1 || prevResp.Counts["update"] != 1 || prevResp.Counts["skip"] < 2 {
		t.Fatalf("import preview counts=%v files=%+v", prevResp.Counts, prevResp.Files)
	}
	// 未确认前不写任何文件。
	if gotSoul, _ := e.memory.ReadFile(id, core.MemoryFileSoul); gotSoul != curSoul {
		t.Errorf("preview modified SOUL.md")
	}
	if e.memory.FileExists(id, "memory/2026-12-30.md") {
		t.Errorf("preview created daily file")
	}
	if _, err := e.memory.ReadFile(id, "../escape.md"); err == nil {
		t.Errorf("traversal path accepted")
	}

	// 确认后原子应用。
	w = e.do(t, "POST", "/api/bots/"+id+"/memory/import/apply", importPayload, true)
	if w.Code != 200 {
		t.Fatalf("import apply code=%d body=%s", w.Code, w.Body.String())
	}
	if got, _ := e.memory.ReadFile(id, core.MemoryFileSoul); !strings.Contains(got, "更新后的人设") {
		t.Errorf("apply did not update SOUL.md: %q", got)
	}
	if got, _ := e.memory.ReadFile(id, "memory/2026-12-30.md"); !strings.Contains(got, "新一天笔记") {
		t.Errorf("apply did not create daily note: %q", got)
	}
	// 再次干跑：全部 skip。
	w = e.do(t, "POST", "/api/bots/"+id+"/memory/import/preview", importPayload, true)
	_ = json.Unmarshal(w.Body.Bytes(), &prevResp)
	if prevResp.Counts["create"] != 0 || prevResp.Counts["update"] != 0 {
		t.Errorf("after apply preview should be all skip: %v", prevResp.Counts)
	}

	// 显式写入 PERSONAL 条目（建议芯片入口）。
	w = e.do(t, "POST", "/api/bots/"+id+"/memory/entries", map[string]any{
		"text": "设为员工记忆：偏好表格", "owner_key": "web:admin",
	}, true)
	if w.Code != 200 {
		t.Fatalf("add entry code=%d body=%s", w.Code, w.Body.String())
	}
	entries, _ := e.memory.ListEntries(id, "web:admin")
	found := false
	for _, en := range entries {
		if strings.Contains(en.Text, "设为员工记忆") {
			found = true
		}
	}
	if !found {
		t.Errorf("personal entry not written")
	}

	// 切换员工 / 文件不串内容（AC-12.2）。
	bot2, err := e.bots.Create(model.Bot{Channel: model.ChannelWeCom, Name: "另一员工"})
	if err != nil {
		t.Fatal(err)
	}
	w = e.do(t, "GET", "/api/bots/"+bot2.ID+"/memory", nil, true)
	var bot2List struct {
		Files []core.MemoryFileInfo `json:"files"`
		Empty bool                  `json:"empty"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &bot2List)
	if !bot2List.Empty || len(bot2List.Files) != 0 {
		t.Errorf("second bot should not see first bot memory: %s", w.Body.String())
	}
	if w = e.do(t, "GET", "/api/bots/"+bot2.ID+"/memory/file?name=SOUL.md", nil, true); w.Code != http.StatusNotFound {
		t.Errorf("second bot read first bot SOUL.md code=%d, want 404", w.Code)
	}

	// 外网身份 403（AC-12.3 / AC-23.2）。
	for _, tc := range []struct {
		method, path string
		body         any
	}{
		{"GET", "/api/bots/" + id + "/memory", nil},
		{"GET", "/api/bots/" + id + "/memory/file?name=SOUL.md", nil},
		{"PUT", "/api/bots/" + id + "/memory/section", map[string]any{"file": "SOUL.md", "heading": "人设", "content": "## 人设\nx\n"}},
		{"GET", "/api/bots/" + id + "/memory/search?q=数字", nil},
		{"GET", "/api/bots/" + id + "/memory/export", nil},
		{"POST", "/api/bots/" + id + "/memory/import/preview", importPayload},
		{"POST", "/api/bots/" + id + "/memory/import/apply", importPayload},
		{"POST", "/api/bots/" + id + "/memory/entries", map[string]any{"text": "x", "owner_key": "web:admin"}},
	} {
		w := e.do(t, tc.method, tc.path, tc.body, false)
		if w.Code != http.StatusForbidden {
			t.Errorf("external %s %s code=%d, want 403", tc.method, tc.path, w.Code)
		}
	}
}

func TestBotMemoryImportZipRoundTrip(t *testing.T) {
	e := newBotMemoryTest(t)
	id := e.bot.ID
	_ = e.memory.WriteFile(id, core.MemoryFileSoul, "## 人设\nZIP 导入测试\n")
	_, _ = e.memory.AppendDailyNote(id, "zip 日笔记", time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC))
	// 导出 ZIP。
	w := e.do(t, "GET", "/api/bots/"+id+"/memory/export", nil, true)
	if w.Code != 200 {
		t.Fatalf("export code=%d", w.Code)
	}
	zipBytes := w.Body.Bytes()

	// 用 multipart 上传 ZIP 干跑。
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, _ := mw.CreateFormFile("file", "memory.zip")
	_, _ = fw.Write(zipBytes)
	_ = mw.Close()
	req := httptest.NewRequest("POST", "/api/bots/"+id+"/memory/import/preview", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.RemoteAddr = "127.0.0.1:5555"
	rec := httptest.NewRecorder()
	e.r.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("zip preview code=%d body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Counts map[string]int `json:"counts"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp.Counts["create"] != 0 || resp.Counts["update"] != 0 {
		t.Errorf("export→preview should be all skip/unchanged: %v", resp.Counts)
	}

	// 原始 ZIP 体应用（内容相同 → 无写入）。
	req2 := httptest.NewRequest("POST", "/api/bots/"+id+"/memory/import/apply", bytes.NewReader(zipBytes))
	req2.Header.Set("Content-Type", "application/zip")
	req2.RemoteAddr = "127.0.0.1:5555"
	rec2 := httptest.NewRecorder()
	e.r.ServeHTTP(rec2, req2)
	if rec2.Code != 200 {
		t.Fatalf("zip apply code=%d body=%s", rec2.Code, rec2.Body.String())
	}
}

func keysOfStringMap(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
