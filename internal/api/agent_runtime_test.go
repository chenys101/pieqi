package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"pieqi/internal/core"
	"pieqi/internal/model"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

type apiFakeRuntimeProvider struct {
	states map[string]core.AgentTaskRuntimeState
}

func (f apiFakeRuntimeProvider) TaskRuntimeState(taskID string) core.AgentTaskRuntimeState {
	if st, ok := f.states[taskID]; ok {
		st.TaskID = taskID
		return st
	}
	return core.AgentTaskRuntimeState{TaskID: taskID}
}

type abnormalAPITestEnv struct {
	srv *Server
	r   *gin.Engine
	ts  *core.TaskStore
	bs  *core.BotStore
}

func newAbnormalAPITestEnv(t *testing.T) *abnormalAPITestEnv {
	t.Helper()
	gin.SetMode(gin.TestMode)
	home := t.TempDir()
	ts, err := core.NewTaskStore(filepath.Join(home, "tasks"))
	if err != nil {
		t.Fatalf("NewTaskStore: %v", err)
	}
	t.Cleanup(func() { _ = ts.Close() })
	bs, err := core.NewBotStore(filepath.Join(home, "bots"))
	if err != nil {
		t.Fatalf("NewBotStore: %v", err)
	}
	bus := core.NewEventBus()
	runner := core.NewTaskRunner(zap.NewNop(), ts, nil, bus, nil, "", "bypassPermissions", false, "", 0, nil, 0, 0)
	srv := &Server{store: ts, bots: bs, runner: runner, bus: bus}
	r := gin.New()
	r.GET("/api/abnormal-tasks", srv.adminGate(), srv.listAbnormalTasks)
	r.POST("/api/abnormal-tasks/:id/soft-stop", srv.adminGate(), srv.postAbnormalSoftStop)
	r.POST("/api/abnormal-tasks/:id/hard-stop", srv.adminGate(), srv.postAbnormalHardStop)
	r.POST("/api/abnormal-tasks/:id/recycle", srv.adminGate(), srv.postAbnormalRecycle)
	r.POST("/api/abnormal-tasks/:id/action", srv.adminGate(), srv.postAbnormalTaskAction)
	r.POST("/api/abnormal-tasks/batch-dispose", srv.adminGate(), srv.postAbnormalBatch)
	return &abnormalAPITestEnv{srv: srv, r: r, ts: ts, bs: bs}
}

func (e *abnormalAPITestEnv) do(t *testing.T, method, path, body string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	e.r.ServeHTTP(w, req)
	return w
}

func (e *abnormalAPITestEnv) seed(t *testing.T, id string, status model.TaskStatus, eventAgo time.Duration) {
	t.Helper()
	_, err := e.ts.Create(&model.Task{
		ID: id, Title: "任务 " + id, Prompt: "p " + id,
		OriginBotID: "bot-1", OriginChannel: "web",
		Status: status,
		Events: []model.TaskEvent{{Type: model.EventUser, Text: "go " + id, At: time.Now().Add(-eventAgo)}},
	})
	if err != nil {
		t.Fatalf("create task %s: %v", id, err)
	}
}

type abnormalListResp struct {
	AbnormalTasks []core.AbnormalTask `json:"abnormal_tasks"`
	Items         []core.AbnormalTask `json:"items"`
	Total         int                 `json:"total"`
	Thresholds    map[string]any      `json:"thresholds"`
}

// TestAbnormalTasks · P1-D / TK-15（AC-25.1 / AC-25.3 / AC-25.4）：
// 聚合任务库+运行时状态判定卡死/孤儿（正常 running 排除）；阈值可配置；
// 软停 / 强停 / 回收 / 批量处置 API 与状态一致；非管理员 403。
func TestAbnormalTasks(t *testing.T) {
	e := newAbnormalAPITestEnv(t)
	now := time.Now()
	e.srv.SetAgentRuntimeProvider(apiFakeRuntimeProvider{states: map[string]core.AgentTaskRuntimeState{
		"stuck-1":  {ActiveAdapter: true, ActiveTurn: true, Known: true},
		"normal-1": {ActiveAdapter: true, ActiveTurn: true, Known: true},
		"stuck-2":  {ActiveAdapter: true, ActiveTurn: true, Known: true},
		"orphan-1": {ActiveAdapter: false, ActiveTurn: false, Known: true},
		"orphan-2": {ActiveAdapter: false, ActiveTurn: false, Known: true},
	}})
	e.seed(t, "stuck-1", model.TaskRunning, 45*time.Minute)
	e.seed(t, "orphan-1", model.TaskRunning, time.Minute)
	e.seed(t, "normal-1", model.TaskRunning, time.Minute)
	e.seed(t, "done-1", model.TaskCompleted, 2*time.Hour)

	// 1) 列表：stuck + orphan 两项；正常 running 与终态不进入列表。
	w := e.do(t, http.MethodGet, "/api/abnormal-tasks", "", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("list status=%d body=%s", w.Code, w.Body.String())
	}
	var list abnormalListResp
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
		t.Fatalf("parse list: %v body=%s", err, w.Body.String())
	}
	if list.Total != 2 || len(list.Items) != 2 || len(list.AbnormalTasks) != 2 {
		t.Fatalf("list total=%d items=%+v", list.Total, list.Items)
	}
	byID := map[string]core.AbnormalTask{}
	for _, it := range list.Items {
		byID[it.ID] = it
	}
	if it, ok := byID["stuck-1"]; !ok || it.Kind != core.AbnormalKindStuck || it.Reason != core.AbnormalReasonStalled {
		t.Fatalf("stuck-1 item=%+v present=%v", it, ok)
	}
	if it, ok := byID["orphan-1"]; !ok || it.Kind != core.AbnormalKindOrphan {
		t.Fatalf("orphan-1 item=%+v present=%v", it, ok)
	}
	if _, ok := byID["normal-1"]; ok {
		t.Fatal("normal running task must be excluded from abnormal list")
	}
	if tmin, ok := list.Thresholds["stalled_minutes"]; !ok || int(tmin.(float64)) != 30 {
		t.Errorf("default thresholds=%v, want stalled_minutes=30", list.Thresholds)
	}

	// 2) 阈值可配置：stalled_minutes=60 → 45min 的 stuck-1 不再判卡死（有活跃轮次，正常排除）。
	w = e.do(t, http.MethodGet, "/api/abnormal-tasks?stalled_minutes=60", "", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("list threshold status=%d body=%s", w.Code, w.Body.String())
	}
	var list2 abnormalListResp
	_ = json.Unmarshal(w.Body.Bytes(), &list2)
	if list2.Total != 1 || list2.Items[0].ID != "orphan-1" {
		t.Fatalf("threshold=60m list=%+v", list2.Items)
	}
	if w := e.do(t, http.MethodGet, "/api/abnormal-tasks?stalled_minutes=abc", "", nil); w.Code != http.StatusBadRequest {
		t.Fatalf("invalid threshold status=%d, want 400", w.Code)
	}

	// 3) 软停卡死：保留条目为「已请求软停」禁用态，任务仍 running。
	w = e.do(t, http.MethodPost, "/api/abnormal-tasks/stuck-1/soft-stop", "", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("soft-stop status=%d body=%s", w.Code, w.Body.String())
	}
	var softResp struct {
		OK       bool               `json:"ok"`
		Action   string             `json:"action"`
		Status   string             `json:"status"`
		Disabled bool               `json:"disabled"`
		TaskID   string             `json:"task_id"`
		Task     *model.Task        `json:"task"`
		Item     *core.AbnormalTask `json:"item"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &softResp)
	if !softResp.OK || softResp.Action != "soft_stop" || softResp.Status != core.AbnormalStatusSoftStopRequested || !softResp.Disabled {
		t.Fatalf("soft stop resp=%+v", softResp)
	}
	w = e.do(t, http.MethodGet, "/api/abnormal-tasks", "", nil)
	var afterSoft abnormalListResp
	_ = json.Unmarshal(w.Body.Bytes(), &afterSoft)
	foundSoft := false
	for _, it := range afterSoft.Items {
		if it.ID == "stuck-1" {
			foundSoft = true
			if it.Status != core.AbnormalStatusSoftStopRequested || !it.Disabled || !it.SoftStopRequested {
				t.Errorf("stuck-1 after soft stop=%+v", it)
			}
		}
	}
	if !foundSoft {
		t.Fatal("soft-stopped stuck task should remain in abnormal list (disabled state)")
	}
	if tk, _ := e.ts.Get("stuck-1"); tk == nil || tk.Status != model.TaskRunning {
		t.Errorf("soft stop should not force-cancel task: %+v", tk)
	}

	// 4) 强停卡死：任务落 cancelled，异常列表移除。
	w = e.do(t, http.MethodPost, "/api/abnormal-tasks/stuck-1/hard-stop", "", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("hard-stop status=%d body=%s", w.Code, w.Body.String())
	}
	var hardResp struct {
		OK         bool   `json:"ok"`
		Action     string `json:"action"`
		Status     string `json:"status"`
		TaskStatus string `json:"task_status"`
		Removed    bool   `json:"removed"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &hardResp)
	if !hardResp.OK || hardResp.Action != "hard_stop" || hardResp.Status != "cancelled" || !hardResp.Removed {
		t.Fatalf("hard stop resp=%+v", hardResp)
	}
	if tk, _ := e.ts.Get("stuck-1"); tk == nil || tk.Status != model.TaskCancelled {
		t.Fatalf("hard stop store status=%+v, want cancelled", tk)
	}

	// 5) 回收孤儿：任务落 failed（清理无活跃轮次任务），异常列表移除。
	w = e.do(t, http.MethodPost, "/api/abnormal-tasks/orphan-1/recycle", "", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("recycle status=%d body=%s", w.Code, w.Body.String())
	}
	var recResp struct {
		OK         bool   `json:"ok"`
		Action     string `json:"action"`
		Status     string `json:"status"`
		TaskStatus string `json:"task_status"`
		Removed    bool   `json:"removed"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &recResp)
	if !recResp.OK || recResp.Action != "recycle" || recResp.Status != "failed" || !recResp.Removed {
		t.Fatalf("recycle resp=%+v", recResp)
	}
	if tk, _ := e.ts.Get("orphan-1"); tk == nil || tk.Status != model.TaskFailed {
		t.Fatalf("recycle store status=%+v, want failed", tk)
	}
	w = e.do(t, http.MethodGet, "/api/abnormal-tasks", "", nil)
	var listAfterDispose abnormalListResp
	_ = json.Unmarshal(w.Body.Bytes(), &listAfterDispose)
	if listAfterDispose.Total != 0 {
		t.Fatalf("after dispose list=%+v, want empty", listAfterDispose.Items)
	}
	// 已终态/非异常再次软停 → 409。
	if w := e.do(t, http.MethodPost, "/api/abnormal-tasks/stuck-1/soft-stop", "", nil); w.Code != http.StatusConflict {
		t.Fatalf("soft-stop terminal status=%d, want 409", w.Code)
	}
	// 不存在任务 → 404。
	if w := e.do(t, http.MethodPost, "/api/abnormal-tasks/no-such/hard-stop", "", nil); w.Code != http.StatusNotFound {
		t.Fatalf("hard-stop missing status=%d, want 404", w.Code)
	}

	// 6) 批量处置：卡死默认软停（保留已请求软停禁用态），孤儿回收；状态与任务库一致。
	e.seed(t, "stuck-2", model.TaskRunning, 50*time.Minute)
	e.seed(t, "orphan-2", model.TaskRunning, time.Minute)
	// 让 stuck-2 有活跃轮次，避免被 threshold 影响；orphan-2 无活跃。
	e.srv.SetAgentRuntimeProvider(apiFakeRuntimeProvider{states: map[string]core.AgentTaskRuntimeState{
		"normal-1": {ActiveAdapter: true, ActiveTurn: true, Known: true},
		"stuck-2":  {ActiveAdapter: true, ActiveTurn: true, Known: true},
		"orphan-2": {ActiveAdapter: false, ActiveTurn: false, Known: true},
	}})
	w = e.do(t, http.MethodPost, "/api/abnormal-tasks/batch-dispose", `{}`, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("batch status=%d body=%s", w.Code, w.Body.String())
	}
	var batchResp struct {
		OK      bool `json:"ok"`
		Results []struct {
			ID       string `json:"id"`
			Kind     string `json:"kind"`
			Action   string `json:"action"`
			Status   string `json:"status"`
			Disabled bool   `json:"disabled"`
			Removed  bool   `json:"removed"`
		} `json:"results"`
		SoftStopped   []string            `json:"soft_stopped"`
		Recycled      []string            `json:"recycled"`
		AbnormalTasks []core.AbnormalTask `json:"abnormal_tasks"`
		Total         int                 `json:"total"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &batchResp); err != nil {
		t.Fatalf("parse batch: %v body=%s", err, w.Body.String())
	}
	if !batchResp.OK || len(batchResp.Results) != 2 {
		t.Fatalf("batch resp=%+v", batchResp)
	}
	resByID := map[string]struct {
		Kind     string
		Action   string
		Status   string
		Disabled bool
		Removed  bool
	}{}
	for _, r := range batchResp.Results {
		resByID[r.ID] = struct {
			Kind     string
			Action   string
			Status   string
			Disabled bool
			Removed  bool
		}{r.Kind, r.Action, r.Status, r.Disabled, r.Removed}
	}
	if r, ok := resByID["stuck-2"]; !ok || r.Action != "soft_stop" || r.Status != core.AbnormalStatusSoftStopRequested || !r.Disabled || r.Removed {
		t.Fatalf("batch stuck-2 result=%+v", r)
	}
	if r, ok := resByID["orphan-2"]; !ok || r.Action != "recycle" || r.Status != "failed" || !r.Removed {
		t.Fatalf("batch orphan-2 result=%+v", r)
	}
	if len(batchResp.SoftStopped) != 1 || batchResp.SoftStopped[0] != "stuck-2" {
		t.Errorf("soft_stopped=%v", batchResp.SoftStopped)
	}
	if len(batchResp.Recycled) != 1 || batchResp.Recycled[0] != "orphan-2" {
		t.Errorf("recycled=%v", batchResp.Recycled)
	}
	// 剩余异常列表：stuck-2 仍在（已请求软停禁用态）；orphan-2 已回收移除。
	if batchResp.Total != 1 || len(batchResp.AbnormalTasks) != 1 || batchResp.AbnormalTasks[0].ID != "stuck-2" ||
		batchResp.AbnormalTasks[0].Status != core.AbnormalStatusSoftStopRequested || !batchResp.AbnormalTasks[0].Disabled {
		t.Fatalf("batch remaining=%+v total=%d", batchResp.AbnormalTasks, batchResp.Total)
	}
	if tk, _ := e.ts.Get("stuck-2"); tk == nil || tk.Status != model.TaskRunning {
		t.Errorf("stuck-2 task status=%+v, want running (soft stop only)", tk)
	}
	if tk, _ := e.ts.Get("orphan-2"); tk == nil || tk.Status != model.TaskFailed || tk.FinishedAt == nil {
		t.Errorf("orphan-2 store status=%+v, want failed+finished", tk)
	}
	_ = now

	// 7) 非管理员 403（列出与处置都拒绝，且不改状态）。
	denyHeaders := map[string]string{"X-Pieqi-Role": "member"}
	if w := e.do(t, http.MethodGet, "/api/abnormal-tasks", "", denyHeaders); w.Code != http.StatusForbidden {
		t.Fatalf("non-admin list status=%d body=%s, want 403", w.Code, w.Body.String())
	}
	if w := e.do(t, http.MethodPost, "/api/abnormal-tasks/stuck-2/hard-stop", "", denyHeaders); w.Code != http.StatusForbidden {
		t.Fatalf("non-admin hard-stop status=%d body=%s, want 403", w.Code, w.Body.String())
	}
	if tk, _ := e.ts.Get("stuck-2"); tk == nil || tk.Status != model.TaskRunning {
		t.Errorf("non-admin action changed task status: %+v", tk)
	}
}
