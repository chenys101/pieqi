package api

import (
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"pieqi/internal/core"
	"pieqi/internal/model"

	"github.com/gin-gonic/gin"
)

// 员工 P1-D：会话管理 API（TK-17 / AC-27.1、AC-6.2）。
//
// GET /api/sessions：按员工 / 渠道 / 来源筛选 + 标题 / ID 搜索 + 服务端分页；
// 来源徽标区分 Web 对话 / 飞书，Web 与飞书同口径计入统计，不产生 debug 来源与统计隔离。
// PATCH /api/sessions/:id：原地改默认模型并落盘。

const (
	defaultSessionPageSize = 20
	maxSessionPageSize     = 100
)

type sessionItem struct {
	ID            string           `json:"id"`
	Title         string           `json:"title"`
	BotID         string           `json:"bot_id"`
	BotName       string           `json:"bot_name,omitempty"`
	Channel       string           `json:"channel"`
	OriginChannel string           `json:"origin_channel"`
	Source        string           `json:"source"`
	SourceName    string           `json:"source_name"`
	SourceBadge   string           `json:"source_badge"`
	Model         string           `json:"model"`
	Status        string           `json:"status"`
	TaskStatus    model.TaskStatus `json:"task_status"`
	ProjectID     string           `json:"project_id,omitempty"`
	ProjectPath   string           `json:"project_path,omitempty"`
	PromptPreview string           `json:"prompt_preview,omitempty"`
	CreatedAt     time.Time        `json:"created_at"`
	UpdatedAt     time.Time        `json:"updated_at"`
	FinishedAt    *time.Time       `json:"finished_at,omitempty"`
	// 来源徽标 / 统计不隔离（显式下发，负向断言也用）。
	NoDebugIsolation bool `json:"no_debug_isolation"`
}

type sessionStats struct {
	Total            int            `json:"total"`
	Window           int            `json:"window"`
	WebCount         int            `json:"web_count"`
	FeishuCount      int            `json:"feishu_count"`
	LarkCount        int            `json:"lark_count"`
	IMCount          int            `json:"im_count"`
	DebugCount       int            `json:"debug_count"`
	Sources          map[string]int `json:"sources"`
	SourceBadges     []string       `json:"source_badges"`
	NoDebugIsolation bool           `json:"no_debug_isolation"`
	DebugIsolated    bool           `json:"debug_isolated"`
	StatsIsolated    bool           `json:"stats_isolated"`
	StatsNotIsolated bool           `json:"stats_not_isolated"`
	NoDebugSource    bool           `json:"no_debug_source"`
}

// sessionSourceKey 归一来源键：web / lark / wecom / wechat。
// 旧 debug 来源统一归入 web（无 debug 来源，也不做统计隔离）。
func sessionSourceKey(originChannel string) string {
	switch strings.ToLower(strings.TrimSpace(originChannel)) {
	case "":
		return "unknown"
	case "web", "web_chat", "web-chat", "debug":
		return "web"
	case "lark", "feishu":
		return "lark"
	case "wecom", "wecom_chat":
		return "wecom"
	case "wechat":
		return "wechat"
	default:
		return strings.ToLower(strings.TrimSpace(originChannel))
	}
}

func sessionSourceName(key string) string {
	switch key {
	case "web":
		return "Web 对话"
	case "lark":
		return "飞书"
	case "wecom":
		return "企业微信"
	case "wechat":
		return "微信"
	case "unknown":
		return "未知来源"
	default:
		return key
	}
}

func normalizeChannelFilter(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "":
		return ""
	case "web", "web_chat", "web-chat", "debug":
		return "web"
	case "lark", "feishu":
		return "lark"
	case "wecom":
		return "wecom"
	case "wechat":
		return "wechat"
	default:
		return strings.ToLower(strings.TrimSpace(raw))
	}
}

func sessionTitle(t *model.Task) string {
	if t == nil {
		return ""
	}
	if s := strings.TrimSpace(t.Title); s != "" {
		return s
	}
	// 兜底标题只取用户消息，不含 Prompt 里的 L1/L3 等注入块。
	s := ""
	for _, ev := range t.Events {
		if ev.Type == model.EventUser && strings.TrimSpace(ev.Text) != "" {
			s = strings.TrimSpace(ev.Text)
			break
		}
	}
	if s == "" {
		const marker = "--- 用户消息 ---\n"
		if i := strings.LastIndex(t.Prompt, marker); i >= 0 {
			s = strings.TrimSpace(t.Prompt[i+len(marker):])
		}
	}
	if s == "" {
		s = strings.TrimSpace(t.Prompt)
	}
	if s == "" {
		return t.ID
	}
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 24 {
		s = string(r[:24]) + "…"
	}
	return s
}

func sessionPromptPreview(t *model.Task) string {
	if t == nil {
		return ""
	}
	s := strings.TrimSpace(t.Prompt)
	if s == "" {
		for _, ev := range t.Events {
			if ev.Type == model.EventUser && strings.TrimSpace(ev.Text) != "" {
				s = strings.TrimSpace(ev.Text)
				break
			}
		}
	}
	if r := []rune(s); len(r) > 80 {
		s = string(r[:80]) + "…"
	}
	return s
}

func (s *Server) botChannelMap() map[string]model.Bot {
	m := map[string]model.Bot{}
	if s.bots == nil {
		return m
	}
	for _, b := range s.bots.List() {
		m[b.ID] = b
	}
	return m
}

func (s *Server) sessionItemFor(t *model.Task, bots map[string]model.Bot) sessionItem {
	bot := bots[t.OriginBotID]
	ch := strings.TrimSpace(string(bot.Channel))
	if ch == "" {
		ch = strings.TrimSpace(t.OriginChannel)
	}
	srcKey := sessionSourceKey(t.OriginChannel)
	srcName := sessionSourceName(srcKey)
	return sessionItem{
		ID:               t.ID,
		Title:            sessionTitle(t),
		BotID:            t.OriginBotID,
		BotName:          bot.Name,
		Channel:          ch,
		OriginChannel:    t.OriginChannel,
		Source:           srcKey,
		SourceName:       srcName,
		SourceBadge:      srcName,
		Model:            t.Model,
		Status:           string(t.Status),
		TaskStatus:       t.Status,
		ProjectID:        t.ProjectID,
		ProjectPath:      t.ProjectPath,
		PromptPreview:    sessionPromptPreview(t),
		CreatedAt:        t.CreatedAt,
		UpdatedAt:        t.UpdatedAt,
		FinishedAt:       t.FinishedAt,
		NoDebugIsolation: true,
	}
}

// parseSessionPage 解析服务端分页参数（page 从 1 开始；page_size 默认 20，上限 100）。
// 也接受 offset（>=0）：给出 offset 时优先按 offset 切片（page 由 offset/page_size+1 推导）。
func parseSessionPage(c *gin.Context) (page, pageSize, offset int, hasOffset bool, err error) {
	page, pageSize = 1, defaultSessionPageSize
	if raw := strings.TrimSpace(c.Query("page")); raw != "" {
		n, e := strconv.Atoi(raw)
		if e != nil || n <= 0 {
			return 0, 0, 0, false, &paramError{"page must be a positive integer"}
		}
		page = n
	}
	rawSize := firstNonEmpty(c.Query("page_size"), c.Query("per_page"), c.Query("limit"))
	if rawSize != "" {
		n, e := strconv.Atoi(rawSize)
		if e != nil || n <= 0 {
			return 0, 0, 0, false, &paramError{"page_size must be a positive integer"}
		}
		if n > maxSessionPageSize {
			n = maxSessionPageSize
		}
		pageSize = n
	}
	if raw := strings.TrimSpace(firstNonEmpty(c.Query("offset"), c.Query("skip"))); raw != "" {
		n, e := strconv.Atoi(raw)
		if e != nil || n < 0 {
			return 0, 0, 0, false, &paramError{"offset must be a non-negative integer"}
		}
		offset = n
		hasOffset = true
		page = n/pageSize + 1
	}
	return page, pageSize, offset, hasOffset, nil
}

type paramError struct{ msg string }

func (e *paramError) Error() string { return e.msg }

// listSessions 处理 GET /api/sessions。
//
// 查询参数（兼容别名）：
//   - 员工：bot_id / bot / origin_bot_id / employee_id
//   - 渠道：channel / bot_channel
//   - 来源：source / origin_channel / origin
//   - 搜索：q / query / search / keyword（标题或 ID，大小写不敏感）
//   - 分页：page（>=1）、page_size / per_page / limit（默认 20，上限 100）
func (s *Server) listSessions(c *gin.Context) {
	if s.store == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "task store not configured"})
		return
	}
	page, pageSize, offset, hasOffset, err := parseSessionPage(c)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	botFilter := strings.TrimSpace(firstNonEmpty(
		c.Query("bot_id"), c.Query("bot"), c.Query("origin_bot_id"), c.Query("employee_id"),
	))
	channelFilter := normalizeChannelFilter(firstNonEmpty(c.Query("channel"), c.Query("bot_channel")))
	sourceFilter := normalizeChannelFilter(firstNonEmpty(c.Query("source"), c.Query("origin_channel"), c.Query("origin")))
	query := strings.ToLower(strings.TrimSpace(firstNonEmpty(c.Query("q"), c.Query("query"), c.Query("search"), c.Query("keyword"))))

	bots := s.botChannelMap()
	all := s.store.List()
	matched := make([]*model.Task, 0, len(all))
	for _, t := range all {
		if t == nil {
			continue
		}
		// 员工筛选：按任务来源员工（OriginBotID）。
		if botFilter != "" && t.OriginBotID != botFilter {
			continue
		}
		// 来源筛选：按来源键（web / lark / wecom / wechat；debug 归一到 web，无 debug 来源）。
		srcKey := sessionSourceKey(t.OriginChannel)
		if sourceFilter != "" && srcKey != sourceFilter {
			continue
		}
		// 渠道筛选：员工配置的渠道优先（web 对话在飞书员工下渠道仍为 lark）；
		// 无员工/无配置时回落任务来源渠道。
		if channelFilter != "" {
			bot := bots[t.OriginBotID]
			botCh := normalizeChannelFilter(string(bot.Channel))
			if botCh != "" {
				if botCh != channelFilter {
					continue
				}
			} else if normalizeChannelFilter(t.OriginChannel) != channelFilter {
				continue
			}
		}
		// 搜索：标题或 ID。
		if query != "" {
			title := strings.ToLower(sessionTitle(t))
			id := strings.ToLower(t.ID)
			if !strings.Contains(title, query) && !strings.Contains(id, query) {
				continue
			}
		}
		matched = append(matched, t)
	}

	// 稳定排序：最近更新优先；同刻按创建时间倒序、ID 升序。
	sort.SliceStable(matched, func(i, j int) bool {
		if matched[i].UpdatedAt.Equal(matched[j].UpdatedAt) {
			if matched[i].CreatedAt.Equal(matched[j].CreatedAt) {
				return matched[i].ID < matched[j].ID
			}
			return matched[i].CreatedAt.After(matched[j].CreatedAt)
		}
		return matched[i].UpdatedAt.After(matched[j].UpdatedAt)
	})

	// 统计口径：Web 对话与飞书同口径计入，无 debug 来源/无统计隔离。
	stats := sessionStats{
		Total:            len(matched),
		Window:           len(matched),
		Sources:          map[string]int{},
		NoDebugIsolation: true,
		DebugIsolated:    false,
		StatsIsolated:    false,
		StatsNotIsolated: true,
		NoDebugSource:    true,
	}
	for _, t := range matched {
		key := sessionSourceKey(t.OriginChannel)
		stats.Sources[key]++
		switch key {
		case "web":
			stats.WebCount++
		case "lark":
			stats.FeishuCount++
			stats.LarkCount++
			stats.IMCount++
		case "wecom", "wechat":
			stats.IMCount++
		}
	}
	// 徽标固定先 Web 对话、再飞书，其余按字典序。
	if stats.WebCount > 0 {
		stats.SourceBadges = append(stats.SourceBadges, sessionSourceName("web"))
	}
	if stats.FeishuCount > 0 {
		stats.SourceBadges = append(stats.SourceBadges, sessionSourceName("lark"))
	}
	var others []string
	for k, n := range stats.Sources {
		if n <= 0 || k == "web" || k == "lark" || k == "unknown" {
			continue
		}
		others = append(others, k)
	}
	sort.Strings(others)
	for _, k := range others {
		stats.SourceBadges = append(stats.SourceBadges, sessionSourceName(k))
	}
	if stats.SourceBadges == nil {
		stats.SourceBadges = []string{}
	}

	total := len(matched)
	totalPages := 0
	if total > 0 {
		totalPages = int(math.Ceil(float64(total) / float64(pageSize)))
	}
	if page > totalPages && total > 0 {
		// 越界页返回空页（不报错），pagination 字段仍给出真实总数。
	}
	start := (page - 1) * pageSize
	if hasOffset {
		start = offset
	}
	if start > total {
		start = total
	}
	end := start + pageSize
	if end > total {
		end = total
	}
	pageTasks := matched[start:end]
	items := make([]sessionItem, 0, len(pageTasks))
	for _, t := range pageTasks {
		items = append(items, s.sessionItemFor(t, bots))
	}

	c.Header("X-Total-Count", strconv.Itoa(total))
	c.Header("X-Page", strconv.Itoa(page))
	c.Header("X-Page-Size", strconv.Itoa(pageSize))
	resp := gin.H{
		"sessions":               items,
		"items":                  items,
		"total":                  total,
		"page":                   page,
		"page_size":              pageSize,
		"offset":                 start,
		"limit":                  pageSize,
		"total_pages":            totalPages,
		"has_more":               end < total,
		"server_side_pagination": true,
		"stats":                  stats,
		"source_badges":          stats.SourceBadges,
		"no_debug_isolation":     true,
		"debug_isolated":         false,
		"no_debug_source":        true,
		"stats_not_isolated":     true,
		"filters": gin.H{
			"bot_id":  botFilter,
			"channel": channelFilter,
			"source":  sourceFilter,
			"q":       query,
		},
	}
	if end < total {
		resp["next_page"] = page + 1
	}
	c.JSON(http.StatusOK, resp)
}

// patchSession 处理 PATCH /api/sessions/:id —— 原地改默认模型并落盘。
//
// Body：{"model":"<agent 模型不透明值>"}（兼容 {"default_model":"..."}）；空串 = 交还
// agent 默认模型。与 POST /api/tasks/:id/model 不同，这里只做会话管理行的原地编辑：
// 直接落 Task.Model，不追加 time-line 事件、不强制探测模型清单。
func (s *Server) patchSession(c *gin.Context) {
	if s.store == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "task store not configured"})
		return
	}
	id := c.Param("id")
	old, ok := s.store.Get(id)
	if !ok || old == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "session not found"})
		return
	}
	var body struct {
		Model        *string `json:"model"`
		DefaultModel *string `json:"default_model"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid body: " + err.Error()})
		return
	}
	raw := body.Model
	if raw == nil {
		raw = body.DefaultModel
	}
	if raw == nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "model is required"})
		return
	}
	target := strings.TrimSpace(*raw)
	changed := old.Model != target
	var updated *model.Task
	var err error
	if changed {
		updated, err = s.store.Update(id, func(t *model.Task) bool {
			t.Model = target
			return true
		})
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to update session model: " + err.Error()})
			return
		}
		if s.bus != nil && updated != nil {
			s.bus.Publish(core.Event{Type: "task_updated", TaskID: id, Task: updated})
		}
	} else {
		updated = old
	}
	if updated == nil {
		updated = old
	}
	bots := s.botChannelMap()
	item := s.sessionItemFor(updated, bots)
	c.JSON(http.StatusOK, gin.H{
		"ok":      true,
		"changed": changed,
		"model":   target,
		"session": item,
		"task":    updated,
	})
}
