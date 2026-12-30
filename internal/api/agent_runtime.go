package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"pieqi/internal/auth"
	"pieqi/internal/core"
	"pieqi/internal/model"

	"github.com/gin-gonic/gin"
)

// ---------- 注入 / 配置 ----------

// SetAgentRuntimeProvider 注入任务运行时状态提供者（单测用；nil = 使用 s.runner）。
func (s *Server) SetAgentRuntimeProvider(p core.AgentRuntimeProvider) {
	s.runtimeMu.Lock()
	s.runtimeProvider = p
	s.runtimeMu.Unlock()
}

// SetAgentRuntimeConfig 配置异常判定阈值（零值使用 core 默认 30min）。
func (s *Server) SetAgentRuntimeConfig(cfg core.AgentRuntimeConfig) {
	s.runtimeMu.Lock()
	s.runtimeCfg = cfg
	s.runtimeMu.Unlock()
}

func (s *Server) agentRuntimeProvider() core.AgentRuntimeProvider {
	s.runtimeMu.Lock()
	p := s.runtimeProvider
	s.runtimeMu.Unlock()
	if p != nil {
		return p
	}
	if s.runner != nil {
		return s.runner
	}
	return nil
}

func (s *Server) agentRuntimeConfig() core.AgentRuntimeConfig {
	s.runtimeMu.Lock()
	cfg := s.runtimeCfg
	s.runtimeMu.Unlock()
	return cfg
}

func (s *Server) agentRuntimeTracker() *core.AgentRuntimeTracker {
	s.runtimeMu.Lock()
	defer s.runtimeMu.Unlock()
	if s.runtimeTracker == nil {
		s.runtimeTracker = core.NewAgentRuntimeTracker()
	}
	return s.runtimeTracker
}

// ---------- 管理员门（非管理员 403，AC-25.1） ----------

func (s *Server) isAdminRequest(c *gin.Context) bool {
	if s != nil && s.auth != nil && s.auth.Debug != nil && s.auth.Debug.BypassAll() {
		return true
	}
	role := strings.ToLower(strings.TrimSpace(firstNonEmpty(
		c.GetHeader("X-Pieqi-Role"), c.GetHeader("X-User-Role"), c.GetHeader("X-Role"), c.Query("role"),
	)))
	if role != "" {
		return role == "admin"
	}
	ident := strings.TrimSpace(firstNonEmpty(
		c.GetHeader("X-Pieqi-Identity"), c.GetHeader("X-User-Identity"), c.GetHeader("X-Feishu-Openid"),
	))
	if ident != "" {
		if strings.EqualFold(ident, "admin") {
			return true
		}
		if s != nil && s.auth != nil && s.auth.Bindings != nil {
			if b, ok := s.auth.Bindings.Get(); ok && (b.OpenID == ident || b.UserID == ident) {
				return true
			}
		}
		return false
	}
	// 外网非管理员：与 BindOpGate 同档，一律 403（异常处置是高风险动作）。
	if s != nil && s.auth != nil && !auth.IsInternalRequest(c.Request) {
		return false
	}
	return true
}

func (s *Server) requireAdmin(c *gin.Context) bool {
	if s.isAdminRequest(c) {
		return true
	}
	c.JSON(http.StatusForbidden, gin.H{
		"error":  "admin required: 只有管理员可以查看/处置异常任务",
		"code":   "forbidden",
		"status": "rejected",
	})
	return false
}

// adminGate 是路由层管理员门（handler 内仍有同款校验，直接单测 handler 也生效）。
func (s *Server) adminGate() gin.HandlerFunc {
	return func(c *gin.Context) {
		if !s.requireAdmin(c) {
			c.Abort()
			return
		}
		c.Next()
	}
}

// ---------- 阈值解析 ----------

func parseDurationQuery(c *gin.Context, names ...string) (time.Duration, bool, error) {
	for _, name := range names {
		raw := strings.TrimSpace(c.Query(name))
		if raw == "" {
			continue
		}
		f, err := strconv.ParseFloat(raw, 64)
		if err != nil || f <= 0 {
			return 0, true, errors.New(name + " must be a positive number")
		}
		if strings.HasSuffix(name, "_seconds") {
			return time.Duration(f * float64(time.Second)), true, nil
		}
		return time.Duration(f * float64(time.Minute)), true, nil
	}
	return 0, false, nil
}

func (s *Server) runtimeConfigFromRequest(c *gin.Context) (core.AgentRuntimeConfig, error) {
	cfg := s.agentRuntimeConfig()
	if d, ok, err := parseDurationQuery(c, "stalled_minutes", "stalled_after_minutes", "stalled_seconds"); err != nil {
		return cfg, err
	} else if ok {
		cfg.StalledThreshold = d
	}
	if d, ok, err := parseDurationQuery(c, "tool_hung_minutes", "tool_hung_seconds"); err != nil {
		return cfg, err
	} else if ok {
		cfg.ToolHungThreshold = d
	}
	if d, ok, err := parseDurationQuery(c, "approval_timeout_minutes", "approval_timeout_seconds"); err != nil {
		return cfg, err
	} else if ok {
		cfg.ApprovalTimeout = d
	}
	return cfg, nil
}

// ---------- 查询 ----------

func (s *Server) currentAbnormalTasks(cfg core.AgentRuntimeConfig) []core.AbnormalTask {
	items := core.DetectAbnormalTasksFromStore(s.store, s.agentRuntimeProvider(), cfg)
	tracker := s.agentRuntimeTracker()
	for i := range items {
		if tracker.SoftStopRequested(items[i].ID) {
			core.ApplySoftStopMark(&items[i], true)
		}
	}
	return items
}

// listAbnormalTasks 处理 GET /api/abnormal-tasks（别名 /api/runtime/abnormal-tasks）——
// 聚合任务库 + 运行时状态，返回卡死 / 孤儿任务列表（正常 running 不进入列表）。
func (s *Server) listAbnormalTasks(c *gin.Context) {
	if !s.requireAdmin(c) {
		return
	}
	if s.store == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "task store not configured"})
		return
	}
	cfg, err := s.runtimeConfigFromRequest(c)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	items := s.currentAbnormalTasks(cfg)
	c.JSON(http.StatusOK, gin.H{
		"abnormal_tasks": items,
		"items":          items,
		"total":          len(items),
		"thresholds":     cfg.RuntimeThresholdsJSON(),
		"checked_at":     time.Now(),
		"read_only":      true,
	})
}

// ---------- 处置 ----------

func (s *Server) findAbnormalItem(id string, cfg core.AgentRuntimeConfig) (core.AbnormalTask, bool) {
	for _, it := range s.currentAbnormalTasks(cfg) {
		if it.ID == id {
			return it, true
		}
	}
	return core.AbnormalTask{}, false
}

// softStopTask 记录软停请求：任务保持原状态，条目转为「已请求软停」禁用态。
func (s *Server) softStopTask(id string) (core.AbnormalTask, bool, int) {
	if s.store == nil {
		return core.AbnormalTask{}, false, http.StatusServiceUnavailable
	}
	t, ok := s.store.Get(id)
	if !ok || t == nil {
		return core.AbnormalTask{}, false, http.StatusNotFound
	}
	tracker := s.agentRuntimeTracker()
	if tracker.SoftStopRequested(id) {
		item, found := s.findAbnormalItem(id, s.agentRuntimeConfig())
		if found {
			core.ApplySoftStopMark(&item, true)
			return item, true, http.StatusOK
		}
		item = core.AbnormalTask{
			ID: id, TaskID: id, TaskStatus: t.Status, Status: core.AbnormalStatusSoftStopRequested,
			Title: t.Title, SoftStopRequested: true, Disabled: true, DetectedAt: time.Now(),
		}
		return item, true, http.StatusOK
	}
	cfg := s.agentRuntimeConfig()
	item, found := s.findAbnormalItem(id, cfg)
	if !found {
		if t.Status != model.TaskRunning && t.Status != model.TaskWaitingInput {
			return core.AbnormalTask{}, false, http.StatusConflict
		}
		return core.AbnormalTask{}, false, http.StatusConflict
	}
	if item.Kind != core.AbnormalKindStuck {
		// 孤儿默认回收；允许显式软停但不改变其归属（仍可软停候选）。
	}
	tracker.RequestSoftStop(id)
	core.ApplySoftStopMark(&item, true)
	return item, true, http.StatusOK
}

// terminateTaskForAbnormal 将任务落为指定终态并清理会话/软停标记。
func (s *Server) terminateTaskForAbnormal(id string, target model.TaskStatus, reason string) (*model.Task, error) {
	t, ok := s.store.Get(id)
	if !ok || t == nil {
		return nil, errTaskNotFound
	}
	if t.Status == model.TaskCompleted || t.Status == model.TaskFailed || t.Status == model.TaskCancelled {
		s.agentRuntimeTracker().ClearSoftStop(id)
		return t, nil
	}
	// 强停优先走 runner.Cancel（真正打断进程/会话）；失败或未接线则直接落终态。
	if target == model.TaskCancelled && s.runner != nil {
		if err := s.runner.Cancel(id); err == nil {
			s.agentRuntimeTracker().ClearSoftStop(id)
			if cur, ok := s.store.Get(id); ok && cur != nil {
				s.closeAbnormalSession(id)
				return cur, nil
			}
		}
	}
	now := time.Now()
	updated, err := s.store.Update(id, func(tk *model.Task) bool {
		if tk.Status == model.TaskCompleted || tk.Status == model.TaskFailed || tk.Status == model.TaskCancelled {
			return false
		}
		tk.Status = target
		tk.CurrentDecision = nil
		tk.FinishedAt = &now
		if reason != "" {
			tk.Error = reason
		}
		return true
	})
	if err != nil {
		return nil, err
	}
	s.agentRuntimeTracker().ClearSoftStop(id)
	s.closeAbnormalSession(id)
	if s.bus != nil && updated != nil {
		s.bus.Publish(core.Event{Type: "task_updated", TaskID: id, Task: updated})
	}
	return updated, nil
}

var errTaskNotFound = errors.New("task not found")

func (s *Server) closeAbnormalSession(id string) {
	if s.runner != nil {
		s.runner.CloseAgentSession(id)
	}
}

func (s *Server) hardStopTask(id string) (*model.Task, int, error) {
	if s.store == nil {
		return nil, http.StatusServiceUnavailable, errors.New("task store not configured")
	}
	if _, ok := s.store.Get(id); !ok {
		return nil, http.StatusNotFound, errTaskNotFound
	}
	t, err := s.terminateTaskForAbnormal(id, model.TaskCancelled, "异常处置：强停")
	if err != nil {
		if errors.Is(err, errTaskNotFound) {
			return nil, http.StatusNotFound, err
		}
		return nil, http.StatusInternalServerError, err
	}
	return t, http.StatusOK, nil
}

func (s *Server) recycleTask(id string) (*model.Task, int, error) {
	if s.store == nil {
		return nil, http.StatusServiceUnavailable, errors.New("task store not configured")
	}
	if _, ok := s.store.Get(id); !ok {
		return nil, http.StatusNotFound, errTaskNotFound
	}
	t, err := s.terminateTaskForAbnormal(id, model.TaskFailed, "孤儿任务已回收（无活跃 adapter / 轮次）")
	if err != nil {
		if errors.Is(err, errTaskNotFound) {
			return nil, http.StatusNotFound, err
		}
		return nil, http.StatusInternalServerError, err
	}
	return t, http.StatusOK, nil
}

func writeAbnormalAction(c *gin.Context, action, id string, item *core.AbnormalTask, task *model.Task, extra gin.H) {
	payload := gin.H{
		"ok":         true,
		"action":     action,
		"task_id":    id,
		"removed":    false,
		"disabled":   false,
		"checked_at": time.Now(),
	}
	if action == core.AbnormalActionSoftStop {
		payload["status"] = core.AbnormalStatusSoftStopRequested
		payload["disabled"] = true
		payload["soft_stop_requested"] = true
		payload["removed"] = false
	} else {
		payload["removed"] = true
	}
	if task != nil {
		payload["task"] = task
		payload["task_status"] = task.Status
		if _, exists := payload["status"]; !exists {
			payload["status"] = string(task.Status)
		}
	}
	if item != nil {
		payload["item"] = item
		payload["abnormal"] = item
	}
	for k, v := range extra {
		payload[k] = v
	}
	c.JSON(http.StatusOK, payload)
}

// postAbnormalAction 处理 POST /api/abnormal-tasks/:id/:action（soft-stop / hard-stop / recycle）。
func (s *Server) postAbnormalAction(c *gin.Context) {
	if !s.requireAdmin(c) {
		return
	}
	id := c.Param("id")
	action := normalizeAbnormalAction(c.Param("action"))
	if action == "" {
		var body struct {
			Action string `json:"action"`
		}
		_ = c.ShouldBindJSON(&body)
		action = normalizeAbnormalAction(body.Action)
	}
	if action == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "action must be soft_stop, hard_stop or recycle"})
		return
	}
	s.execAbnormalAction(c, id, action)
}

func (s *Server) postAbnormalTaskAction(c *gin.Context) {
	if !s.requireAdmin(c) {
		return
	}
	id := c.Param("id")
	var body struct {
		Action string `json:"action"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid body: " + err.Error()})
		return
	}
	action := normalizeAbnormalAction(body.Action)
	if action == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "action must be soft_stop, hard_stop or recycle"})
		return
	}
	s.execAbnormalAction(c, id, action)
}

func normalizeAbnormalAction(raw string) string {
	switch strings.ToLower(strings.TrimSpace(strings.ReplaceAll(raw, "-", "_"))) {
	case "soft_stop", "softstop", "soft":
		return core.AbnormalActionSoftStop
	case "hard_stop", "hardstop", "hard":
		return core.AbnormalActionHardStop
	case "recycle", "reclaim":
		return core.AbnormalActionRecycle
	default:
		return ""
	}
}

func (s *Server) execAbnormalAction(c *gin.Context, id, action string) {
	switch action {
	case core.AbnormalActionSoftStop:
		item, ok, status := s.softStopTask(id)
		if !ok {
			msg := "task not found"
			if status == http.StatusConflict {
				msg = "task is not abnormal"
			}
			c.JSON(status, gin.H{"error": msg, "task_id": id})
			return
		}
		task, _ := s.store.Get(id)
		writeAbnormalAction(c, action, id, &item, task, nil)
	case core.AbnormalActionHardStop:
		task, status, err := s.hardStopTask(id)
		if err != nil {
			c.JSON(status, gin.H{"error": err.Error(), "task_id": id})
			return
		}
		writeAbnormalAction(c, action, id, nil, task, nil)
	case core.AbnormalActionRecycle:
		task, status, err := s.recycleTask(id)
		if err != nil {
			c.JSON(status, gin.H{"error": err.Error(), "task_id": id})
			return
		}
		writeAbnormalAction(c, action, id, nil, task, nil)
	}
}

// postAbnormalSoftStop / HardStop / Recycle 是对应 :action 路由的便捷包装。
func (s *Server) postAbnormalSoftStop(c *gin.Context) {
	if !s.requireAdmin(c) {
		return
	}
	s.execAbnormalAction(c, c.Param("id"), core.AbnormalActionSoftStop)
}

func (s *Server) postAbnormalHardStop(c *gin.Context) {
	if !s.requireAdmin(c) {
		return
	}
	s.execAbnormalAction(c, c.Param("id"), core.AbnormalActionHardStop)
}

func (s *Server) postAbnormalRecycle(c *gin.Context) {
	if !s.requireAdmin(c) {
		return
	}
	s.execAbnormalAction(c, c.Param("id"), core.AbnormalActionRecycle)
}

// postAbnormalBatch 处理批量处置：默认卡死→软停（保留已请求软停禁用态）、孤儿→回收；
// 返回逐项结果与处置后的剩余异常列表（状态与任务库一致）。
func (s *Server) postAbnormalBatch(c *gin.Context) {
	if !s.requireAdmin(c) {
		return
	}
	if s.store == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "task store not configured"})
		return
	}
	var body struct {
		IDs    []string `json:"ids"`
		Items  []string `json:"items"`
		Tasks  []string `json:"tasks"`
		Action string   `json:"action"`
		Mode   string   `json:"mode"`
	}
	if c.Request.Body != nil {
		if err := c.ShouldBindJSON(&body); err != nil && !errors.Is(err, io.EOF) {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid body: " + err.Error()})
			return
		}
	}
	ids := append([]string{}, body.IDs...)
	ids = append(ids, body.Items...)
	ids = append(ids, body.Tasks...)
	override := normalizeAbnormalAction(firstNonEmpty(body.Action, body.Mode))
	cfg, err := s.runtimeConfigFromRequest(c)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	items := s.currentAbnormalTasks(cfg)
	if len(ids) > 0 {
		want := map[string]bool{}
		for _, id := range ids {
			if id = strings.TrimSpace(id); id != "" {
				want[id] = true
			}
		}
		filtered := make([]core.AbnormalTask, 0, len(items))
		for _, it := range items {
			if want[it.ID] {
				filtered = append(filtered, it)
			}
		}
		items = filtered
	}

	type batchResult struct {
		ID           string `json:"id"`
		Kind         string `json:"kind"`
		Action       string `json:"action"`
		Status       string `json:"status"`
		TaskStatus   string `json:"task_status,omitempty"`
		Disabled     bool   `json:"disabled"`
		Removed      bool   `json:"removed"`
		SoftStop     bool   `json:"soft_stop_requested"`
		ErrorMessage string `json:"error,omitempty"`
	}
	results := make([]batchResult, 0, len(items))
	softStopped := make([]string, 0)
	recycled := make([]string, 0)
	hardStopped := make([]string, 0)
	for _, it := range items {
		action := override
		if action == "" {
			if it.Kind == core.AbnormalKindOrphan {
				action = core.AbnormalActionRecycle
			} else {
				action = core.AbnormalActionSoftStop
			}
		}
		switch action {
		case core.AbnormalActionSoftStop:
			updated, ok, _ := s.softStopTask(it.ID)
			if !ok {
				results = append(results, batchResult{ID: it.ID, Kind: it.Kind, Action: action, Status: it.Status, ErrorMessage: "not abnormal"})
				continue
			}
			softStopped = append(softStopped, it.ID)
			results = append(results, batchResult{
				ID: it.ID, Kind: it.Kind, Action: action,
				Status: core.AbnormalStatusSoftStopRequested, TaskStatus: string(updated.TaskStatus),
				Disabled: true, Removed: false, SoftStop: true,
			})
		case core.AbnormalActionRecycle:
			task, status, err := s.recycleTask(it.ID)
			if err != nil {
				results = append(results, batchResult{ID: it.ID, Kind: it.Kind, Action: action, Status: it.Status, ErrorMessage: err.Error()})
				continue
			}
			_ = status
			recycled = append(recycled, it.ID)
			results = append(results, batchResult{
				ID: it.ID, Kind: it.Kind, Action: action,
				Status: string(task.Status), TaskStatus: string(task.Status), Removed: true,
			})
		case core.AbnormalActionHardStop:
			task, _, err := s.hardStopTask(it.ID)
			if err != nil {
				results = append(results, batchResult{ID: it.ID, Kind: it.Kind, Action: action, Status: it.Status, ErrorMessage: err.Error()})
				continue
			}
			hardStopped = append(hardStopped, it.ID)
			results = append(results, batchResult{
				ID: it.ID, Kind: it.Kind, Action: action,
				Status: string(task.Status), TaskStatus: string(task.Status), Removed: true,
			})
		default:
			results = append(results, batchResult{ID: it.ID, Kind: it.Kind, Action: action, Status: it.Status, ErrorMessage: "unsupported action"})
		}
	}
	remaining := s.currentAbnormalTasks(cfg)
	c.JSON(http.StatusOK, gin.H{
		"ok":             true,
		"action":         core.AbnormalActionBatch,
		"results":        results,
		"soft_stopped":   softStopped,
		"recycled":       recycled,
		"hard_stopped":   hardStopped,
		"abnormal_tasks": remaining,
		"items":          remaining,
		"total":          len(remaining),
		"checked_at":     time.Now(),
	})
}

// helper for JSON null safety.
var _ = json.Marshal
