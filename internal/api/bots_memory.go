package api

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"pieqi/internal/core"

	"github.com/gin-gonic/gin"
)

// SetBotMemoryStore 注入员工记忆存储（main.go 调用）；nil-safe。
func (s *Server) SetBotMemoryStore(ms *core.BotMemoryStore) {
	s.memory = ms
}

// memoryStore 取记忆存储：未显式接线时从 BotStore 目录派生（测试 / 旧装配兼容）。
func (s *Server) memoryStore() *core.BotMemoryStore {
	if s.memory != nil {
		return s.memory
	}
	if s.bots != nil && strings.TrimSpace(s.bots.Dir()) != "" {
		return core.NewBotMemoryStore(s.bots.Dir())
	}
	return nil
}

func (s *Server) requireBotMemory(c *gin.Context) (*core.BotMemoryStore, string, bool) {
	if s.bots == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "bot store not configured"})
		return nil, "", false
	}
	id := c.Param("id")
	if _, ok := s.bots.Get(id); !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "bot not found"})
		return nil, "", false
	}
	ms := s.memoryStore()
	if ms == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "memory store not configured"})
		return nil, "", false
	}
	return ms, id, true
}

// listBotMemory 处理 GET /api/bots/:id/memory：记忆文件列表（无文件时 empty=true）。
func (s *Server) listBotMemory(c *gin.Context) {
	ms, id, ok := s.requireBotMemory(c)
	if !ok {
		return
	}
	files, err := ms.ListFiles(id)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"bot_id": id,
		"files":  files,
		"empty":  len(files) == 0,
	})
}

// getBotMemoryFile 处理 GET /api/bots/:id/memory/file?name=SOUL.md：读取文件原文 + 章节。
func (s *Server) getBotMemoryFile(c *gin.Context) {
	ms, id, ok := s.requireBotMemory(c)
	if !ok {
		return
	}
	name := strings.TrimSpace(c.Query("name"))
	if name == "" {
		name = strings.TrimSpace(c.Query("file"))
	}
	if name == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "name 不能为空"})
		return
	}
	content, err := ms.ReadFile(id, name)
	if err != nil {
		if os.IsNotExist(err) {
			c.JSON(http.StatusNotFound, gin.H{"error": "memory file not found", "code": "not_found"})
			return
		}
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	sections := core.ParseMemorySections(content)
	// 可选按 `##` 标题取单章节（编辑器只含该章节，其余不动，AC-12.2）。
	var selectedSection *core.MemorySection
	if want := strings.TrimSpace(c.Query("heading")); want == "" {
		if want = strings.TrimSpace(c.Query("section")); want != "" {
			selectedSection = findSectionForAPI(sections, want, c)
			if selectedSection == nil {
				return
			}
		}
	} else {
		selectedSection = findSectionForAPI(sections, want, c)
		if selectedSection == nil {
			return
		}
	}
	c.JSON(http.StatusOK, gin.H{
		"bot_id":   id,
		"name":     name,
		"content":  content,
		"chars":    len([]rune(content)),
		"sections": sections,
		"section":  selectedSection,
	})
}

func findSectionForAPI(sections []core.MemorySection, want string, c *gin.Context) *core.MemorySection {
	want = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(want), "#"))
	if want == "" {
		c.JSON(http.StatusNotFound, gin.H{"error": "memory section not found", "code": "section_not_found"})
		return nil
	}
	var matches []core.MemorySection
	for _, sec := range sections {
		if sec.Heading == want {
			matches = append(matches, sec)
		}
	}
	if len(matches) == 0 {
		c.JSON(http.StatusNotFound, gin.H{"error": "memory section not found: " + want, "code": "section_not_found"})
		return nil
	}
	if len(matches) > 1 {
		c.JSON(http.StatusConflict, gin.H{"error": "memory section ambiguous: " + want, "code": "section_ambiguous"})
		return nil
	}
	return &matches[0]
}

type botMemorySectionReq struct {
	File    string `json:"file"`
	Name    string `json:"name"`
	Heading string `json:"heading"`
	Section string `json:"section"`
	Content string `json:"content"`
	Text    string `json:"text"`
}

// editBotMemorySection 处理 PUT/POST /api/bots/:id/memory/section：
// 按 `##` 标题定位章节编辑；无匹配 / 多匹配明确报歧义冲突并拒绝写入。
func (s *Server) editBotMemorySection(c *gin.Context) {
	ms, id, ok := s.requireBotMemory(c)
	if !ok {
		return
	}
	var body botMemorySectionReq
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid body: " + err.Error()})
		return
	}
	file := strings.TrimSpace(body.File)
	if file == "" {
		file = strings.TrimSpace(body.Name)
	}
	heading := strings.TrimSpace(body.Heading)
	if heading == "" {
		heading = strings.TrimSpace(body.Section)
	}
	content := body.Content
	if content == "" && body.Text != "" {
		content = body.Text
	}
	if file == "" || heading == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "file 与 heading 不能为空"})
		return
	}
	if _, err := ms.ResolveMemoryFilePath(id, file); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	updated, err := ms.EditSection(id, file, heading, content)
	if err != nil {
		switch {
		case errors.Is(err, core.ErrSectionAmbiguous):
			c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "code": "section_ambiguous"})
		case errors.Is(err, core.ErrSectionNotFound):
			c.JSON(http.StatusNotFound, gin.H{"error": err.Error(), "code": "section_not_found"})
		case os.IsNotExist(err):
			c.JSON(http.StatusNotFound, gin.H{"error": err.Error(), "code": "not_found"})
		default:
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		}
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"ok":       true,
		"bot_id":   id,
		"file":     file,
		"content":  updated,
		"chars":    len([]rune(updated)),
		"sections": core.ParseMemorySections(updated),
	})
}

// searchBotMemory 处理 GET/POST /api/bots/:id/memory/search：关键词检索。
// 返回文件名 + 行号 + 80 字上下文片段 + 相关度；无命中返回空 hits（明确空态）。
func (s *Server) searchBotMemory(c *gin.Context) {
	ms, id, ok := s.requireBotMemory(c)
	if !ok {
		return
	}
	q := strings.TrimSpace(c.Query("q"))
	if q == "" {
		q = strings.TrimSpace(c.Query("keyword"))
	}
	if q == "" {
		q = strings.TrimSpace(c.Query("query"))
	}
	ownerKey := strings.TrimSpace(c.Query("owner_key"))
	if c.Request.Method == http.MethodPost {
		var body struct {
			Q        string `json:"q"`
			Query    string `json:"query"`
			Keyword  string `json:"keyword"`
			OwnerKey string `json:"owner_key"`
		}
		if err := c.ShouldBindJSON(&body); err == nil {
			if q == "" {
				q = strings.TrimSpace(body.Q)
			}
			if q == "" {
				q = strings.TrimSpace(body.Query)
			}
			if q == "" {
				q = strings.TrimSpace(body.Keyword)
			}
			if ownerKey == "" {
				ownerKey = strings.TrimSpace(body.OwnerKey)
			}
		}
	}
	if q == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "q 不能为空"})
		return
	}
	hits, err := ms.Search(id, q, ownerKey)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if hits == nil {
		hits = []core.MemorySearchHit{}
	}
	c.JSON(http.StatusOK, gin.H{
		"bot_id": id,
		"query":  q,
		"hits":   hits,
		"count":  len(hits),
	})
}

// exportBotMemory 处理 GET /api/bots/:id/memory/export：导出记忆 ZIP。
func (s *Server) exportBotMemory(c *gin.Context) {
	ms, id, ok := s.requireBotMemory(c)
	if !ok {
		return
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	root := ms.MemoryRoot(id)
	type zfile struct {
		rel string
		abs string
	}
	var files []zfile
	if st, err := os.Stat(root); err == nil && st.IsDir() {
		_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() {
				return nil
			}
			rel, rerr := filepath.Rel(root, path)
			if rerr != nil {
				return nil
			}
			files = append(files, zfile{rel: filepath.ToSlash(rel), abs: path})
			return nil
		})
	}
	sort.Slice(files, func(i, j int) bool { return files[i].rel < files[j].rel })
	for _, f := range files {
		data, err := os.ReadFile(f.abs)
		if err != nil {
			continue
		}
		w, err := zw.Create(f.rel)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		if _, err := w.Write(data); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
	}
	if err := zw.Close(); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="bot-%s-memory.zip"`, id))
	c.Data(http.StatusOK, "application/zip", buf.Bytes())
}

type memoryImportFile struct {
	Name    string `json:"name"`
	Path    string `json:"path"`
	Content string `json:"content"`
	Text    string `json:"text"`
}

func (f memoryImportFile) name() string {
	if strings.TrimSpace(f.Name) != "" {
		return strings.TrimSpace(f.Name)
	}
	return strings.TrimSpace(f.Path)
}

func (f memoryImportFile) content() string {
	if f.Content != "" || f.Text == "" {
		return f.Content
	}
	return f.Text
}

type memoryImportPreviewItem struct {
	Name   string `json:"name"`
	Action string `json:"action"` // create / update / skip
	Chars  int    `json:"chars"`
	Reason string `json:"reason,omitempty"`
}

func classifyMemoryImport(ms *core.BotMemoryStore, botID string, files []memoryImportFile) ([]memoryImportPreviewItem, map[string]string) {
	items := make([]memoryImportPreviewItem, 0, len(files))
	writeContents := make(map[string]string)
	seen := make(map[string]bool)
	for _, f := range files {
		name := f.name()
		content := f.content()
		item := memoryImportPreviewItem{Name: name, Chars: len([]rune(content))}
		if name == "" {
			item.Action = "skip"
			item.Reason = "empty_name"
			items = append(items, item)
			continue
		}
		path, err := ms.ResolveMemoryFilePath(botID, name)
		if err != nil {
			item.Action = "skip"
			item.Reason = "unsupported_path"
			items = append(items, item)
			continue
		}
		if seen[name] {
			item.Action = "skip"
			item.Reason = "duplicate"
			items = append(items, item)
			continue
		}
		seen[name] = true
		existing, rerr := os.ReadFile(path)
		switch {
		case rerr != nil && os.IsNotExist(rerr):
			item.Action = "create"
			writeContents[name] = content
		case rerr != nil:
			item.Action = "skip"
			item.Reason = "read_error"
		case string(existing) == content:
			item.Action = "skip"
			item.Reason = "unchanged"
		default:
			item.Action = "update"
			writeContents[name] = content
		}
		items = append(items, item)
	}
	return items, writeContents
}

func countsOfImport(items []memoryImportPreviewItem) map[string]int {
	counts := map[string]int{"create": 0, "update": 0, "skip": 0}
	for _, it := range items {
		counts[it.Action]++
	}
	return counts
}

// parseMemoryImportPayload 解析导入请求：支持 JSON（files 数组或 map）与 ZIP（multipart/原始）。
func parseMemoryImportPayload(c *gin.Context) ([]memoryImportFile, error) {
	ct := strings.ToLower(c.GetHeader("Content-Type"))
	if strings.HasPrefix(ct, "multipart/form-data") {
		fh, err := c.FormFile("file")
		if err != nil {
			return nil, fmt.Errorf("missing file field: %w", err)
		}
		f, err := fh.Open()
		if err != nil {
			return nil, err
		}
		defer f.Close()
		data, err := io.ReadAll(f)
		if err != nil {
			return nil, err
		}
		return parseImportZip(data)
	}
	data, err := io.ReadAll(c.Request.Body)
	if err != nil {
		return nil, err
	}
	if len(data) >= 2 && data[0] == 'P' && data[1] == 'K' {
		return parseImportZip(data)
	}
	return parseImportJSON(data)
}

func parseImportZip(data []byte) ([]memoryImportFile, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("invalid zip: %w", err)
	}
	var out []memoryImportFile
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		name := strings.TrimPrefix(filepath.ToSlash(f.Name), "./")
		if strings.HasPrefix(name, "/") || strings.Contains(name, "..") {
			out = append(out, memoryImportFile{Name: name, Content: ""})
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return nil, err
		}
		b, rerr := io.ReadAll(rc)
		_ = rc.Close()
		if rerr != nil {
			return nil, rerr
		}
		out = append(out, memoryImportFile{Name: name, Content: string(b)})
	}
	return out, nil
}

func parseImportJSON(data []byte) ([]memoryImportFile, error) {
	data = bytes.TrimSpace(data)
	if len(data) == 0 {
		return nil, fmt.Errorf("empty import body")
	}
	var wrap struct {
		Files json.RawMessage `json:"files"`
	}
	if err := json.Unmarshal(data, &wrap); err != nil {
		return nil, fmt.Errorf("invalid json: %w", err)
	}
	if len(wrap.Files) > 0 {
		var arr []memoryImportFile
		if err := json.Unmarshal(wrap.Files, &arr); err == nil {
			return arr, nil
		}
		var m map[string]string
		if err := json.Unmarshal(wrap.Files, &m); err == nil {
			return mapToImportFiles(m), nil
		}
		return nil, fmt.Errorf("files must be array or object")
	}
	// 兼容直接传数组或 map。
	var arr []memoryImportFile
	if err := json.Unmarshal(data, &arr); err == nil {
		return arr, nil
	}
	var m map[string]string
	if err := json.Unmarshal(data, &m); err == nil {
		return mapToImportFiles(m), nil
	}
	return nil, fmt.Errorf("unsupported import payload")
}

func mapToImportFiles(m map[string]string) []memoryImportFile {
	names := make([]string, 0, len(m))
	for k := range m {
		names = append(names, k)
	}
	sort.Strings(names)
	out := make([]memoryImportFile, 0, len(names))
	for _, n := range names {
		out = append(out, memoryImportFile{Name: n, Content: m[n]})
	}
	return out
}

// previewBotMemoryImport 处理 POST /api/bots/:id/memory/import/preview：
// 干跑分类 create / update / skip，**不写任何文件**（AC-23.3）。
func (s *Server) previewBotMemoryImport(c *gin.Context) {
	ms, id, ok := s.requireBotMemory(c)
	if !ok {
		return
	}
	files, err := parseMemoryImportPayload(c)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	items, _ := classifyMemoryImport(ms, id, files)
	c.JSON(http.StatusOK, gin.H{
		"bot_id":      id,
		"files":       items,
		"counts":      countsOfImport(items),
		"would_write": countsOfImport(items)["create"] + countsOfImport(items)["update"],
	})
}

// applyBotMemoryImport 处理 POST /api/bots/:id/memory/import/apply：
// 确认后原子应用（先写临时文件再整体替换；任一失败回滚已替换项）。
func (s *Server) applyBotMemoryImport(c *gin.Context) {
	ms, id, ok := s.requireBotMemory(c)
	if !ok {
		return
	}
	files, err := parseMemoryImportPayload(c)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	items, writes := classifyMemoryImport(ms, id, files)
	applied, err := applyMemoryWritesAtomic(ms, id, writes)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"ok":      true,
		"bot_id":  id,
		"files":   items,
		"applied": applied,
		"counts":  countsOfImport(items),
	})
}

type memoryImportPlan struct {
	name    string
	path    string
	content []byte
	existed bool
	old     []byte
	tmp     string
	done    bool
}

func cleanupImportPlans(plans []*memoryImportPlan) {
	for _, it := range plans {
		if it.tmp != "" {
			_ = os.Remove(it.tmp)
		}
	}
}

func applyMemoryWritesAtomic(ms *core.BotMemoryStore, botID string, writes map[string]string) ([]string, error) {
	if len(writes) == 0 {
		return []string{}, nil
	}
	names := make([]string, 0, len(writes))
	for n := range writes {
		names = append(names, n)
	}
	sort.Strings(names)
	plans := make([]*memoryImportPlan, 0, len(names))
	// 1) 校验路径 + 备份旧内容 + 写临时文件。
	for _, n := range names {
		p, err := ms.ResolveMemoryFilePath(botID, n)
		if err != nil {
			cleanupImportPlans(plans)
			return nil, err
		}
		item := &memoryImportPlan{name: n, path: p, content: []byte(writes[n])}
		if old, rerr := os.ReadFile(p); rerr == nil {
			item.existed = true
			item.old = old
		} else if !os.IsNotExist(rerr) {
			cleanupImportPlans(plans)
			return nil, rerr
		}
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			cleanupImportPlans(plans)
			return nil, err
		}
		tmp, err := os.CreateTemp(filepath.Dir(p), ".import-*.tmp")
		if err != nil {
			cleanupImportPlans(plans)
			return nil, err
		}
		item.tmp = tmp.Name()
		if _, err := tmp.Write(item.content); err != nil {
			_ = tmp.Close()
			cleanupImportPlans(plans)
			return nil, err
		}
		_ = tmp.Chmod(0600)
		if err := tmp.Close(); err != nil {
			cleanupImportPlans(plans)
			return nil, err
		}
		plans = append(plans, item)
	}
	// 2) 顺序 rename；失败时回滚已替换项并清理临时文件。
	rollback := func() {
		for _, it := range plans {
			if it.done {
				if it.existed {
					_ = os.WriteFile(it.path, it.old, 0600)
				} else {
					_ = os.Remove(it.path)
				}
			}
			if it.tmp != "" {
				_ = os.Remove(it.tmp)
			}
		}
	}
	applied := make([]string, 0, len(plans))
	for _, it := range plans {
		if err := os.Rename(it.tmp, it.path); err != nil {
			rollback()
			return nil, err
		}
		it.done = true
		applied = append(applied, it.name)
	}
	return applied, nil
}

// addBotMemoryEntry 处理 POST /api/bots/:id/memory/entries：写入一条记忆（默认 PERSONAL）。
// 供对话「设为员工记忆」建议芯片使用（AC-22.4：PERSONAL +1）。
func (s *Server) addBotMemoryEntry(c *gin.Context) {
	ms, id, ok := s.requireBotMemory(c)
	if !ok {
		return
	}
	var body struct {
		Text     string `json:"text"`
		Content  string `json:"content"`
		OwnerKey string `json:"owner_key"`
		Identity string `json:"identity"`
		Channel  string `json:"channel"`
		Tier     string `json:"tier"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid body: " + err.Error()})
		return
	}
	text := strings.TrimSpace(body.Text)
	if text == "" {
		text = strings.TrimSpace(body.Content)
	}
	if text == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "text 不能为空"})
		return
	}
	ownerKey := strings.TrimSpace(body.OwnerKey)
	if ownerKey == "" && strings.TrimSpace(body.Identity) != "" {
		ownerKey = core.NormalizeOwnerKey(body.Channel, body.Identity)
	}
	tier := core.MemoryTier(strings.ToUpper(strings.TrimSpace(body.Tier)))
	if tier == "" {
		tier = core.MemoryTierPersonal
	}
	if err := ms.AddEntry(id, ownerKey, tier, text); err != nil {
		if errors.Is(err, core.ErrMemoryOwnerRequired) {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "owner_required"})
			return
		}
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "bot_id": id, "tier": tier, "owner_key": ownerKey})
}
