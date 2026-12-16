package core

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"pieqi/internal/model"
)

// HookService 管理 PreToolUse hook 的待决策注册与阻塞等待。
// M0-4：hook token create-only + pending 按 (taskID, decisionID) 隔离。
type HookService struct {
	mu         sync.Mutex
	pending    map[pendingKey]*pendingDecision
	tokens     map[string]hookTokenBinding
	attempts   map[string]string
	seen       map[string]struct{}
	timeout    time.Duration
	onPending  func(taskID, toolUseID, toolName, summary string)
	onDecision func(taskID, decisionID, toolName, decision, reason string)
}

type pendingKey struct {
	taskID     string
	attempt    int
	decisionID string
}

type hookTokenBinding struct {
	taskID  string
	attempt int
}

type pendingDecision struct {
	key        pendingKey
	taskID     string
	attempt    int
	toolUseID  string
	toolName   string
	summary    string
	choiceCh   chan string
	registered chan struct{}
}

var (
	ErrHookTokenInvalid      = errors.New("invalid hook token")
	ErrHookTaskMismatch      = errors.New("hook task mismatch")
	ErrHookRequestIDRequired = errors.New("hook request_id required")
	ErrHookReplay            = errors.New("hook request replay rejected")
)

func NewHookService(timeout time.Duration) *HookService {
	if timeout <= 0 {
		timeout = 2 * time.Hour
	}
	return &HookService{
		pending:  make(map[pendingKey]*pendingDecision),
		tokens:   make(map[string]hookTokenBinding),
		attempts: make(map[string]string),
		seen:     make(map[string]struct{}),
		timeout:  timeout,
	}
}

func (h *HookService) SetOnPending(fn func(taskID, toolUseID, toolName, summary string)) {
	h.onPending = fn
}

// SetOnDecision 注册决策回调（M1-4 事件发射：allow/deny/timeout 都记 PermissionDecision）。
func (h *HookService) SetOnDecision(fn func(taskID, decisionID, toolName, decision, reason string)) {
	h.onDecision = fn
}

func (h *HookService) notifyDecision(taskID, decisionID, toolName, decision, reason string) {
	if h.onDecision != nil {
		h.onDecision(taskID, decisionID, toolName, decision, reason)
	}
}

type HookPayload struct {
	TaskID    string `json:"task_id"`
	Attempt   int    `json:"attempt,omitempty"`
	ToolName  string `json:"tool_name"`
	ToolUseID string `json:"tool_use_id"`
	Summary   string `json:"summary"`
	RequestID string `json:"request_id,omitempty"`
}

type HookResult struct {
	PermissionDecision string `json:"permission_decision"`
	Reason             string `json:"reason"`
}

func randomHookToken() (string, error) {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate hook token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// IssueHookToken 为 print 路径的 (taskID, attempt) 生成独立随机 hook token。
func (h *HookService) IssueHookToken(taskID string, attempt int) (string, error) {
	if h == nil || strings.TrimSpace(taskID) == "" {
		return "", fmt.Errorf("issue hook token: task_id required")
	}
	attempt = normalizeAttempt(attempt)
	key := fmt.Sprintf("%s|%d", taskID, attempt)
	h.mu.Lock()
	defer h.mu.Unlock()
	if tok, ok := h.attempts[key]; ok {
		return tok, nil
	}
	raw, err := randomHookToken()
	if err != nil {
		return "", err
	}
	tok := fmt.Sprintf("hook:%d:%s", attempt, raw)
	h.tokens[tok] = hookTokenBinding{taskID: taskID, attempt: attempt}
	h.attempts[key] = tok
	return tok, nil
}

// AuthenticateHookToken 校验 token 并返回绑定的 TaskID+Attempt。
func (h *HookService) AuthenticateHookToken(token string) (taskID string, attempt int, ok bool) {
	if h == nil || token == "" {
		return "", 0, false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	b, ok := h.tokens[token]
	if !ok {
		return "", 0, false
	}
	return b.taskID, b.attempt, true
}

// RevokeHookTokens 回收某任务的全部 hook token（任务终态/删除时调用）。
func (h *HookService) RevokeHookTokens(taskID string) {
	h.RevokeHookTokensForAttempt(taskID, 0)
}

// RevokeHookTokensForAttempt 精确回收某 (TaskID, Attempt) 的 hook token（attempt<=0 表示全部 Attempt）。
// M4-2：旧 Attempt 失效后其 token 不可再用，新 Attempt 也不能复用旧 token。
func (h *HookService) RevokeHookTokensForAttempt(taskID string, attempt int) {
	if h == nil || taskID == "" {
		return
	}
	targetAttempt := 0
	if attempt > 0 {
		targetAttempt = normalizeAttempt(attempt)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	var revokedTokens []string
	for tok, b := range h.tokens {
		if b.taskID != taskID {
			continue
		}
		if targetAttempt > 0 && b.attempt != targetAttempt {
			continue
		}
		revokedTokens = append(revokedTokens, tok)
		delete(h.tokens, tok)
	}
	if targetAttempt > 0 {
		delete(h.attempts, fmt.Sprintf("%s|%d", taskID, targetAttempt))
	} else {
		prefix := taskID + "|"
		for key := range h.attempts {
			if strings.HasPrefix(key, prefix) {
				delete(h.attempts, key)
			}
		}
	}
	// 清理该任务 token 前缀下的重放记录，避免 seen 无限增长（内存泄漏）。
	for _, tok := range revokedTokens {
		seenPrefix := tok + "|"
		for key := range h.seen {
			if strings.HasPrefix(key, seenPrefix) {
				delete(h.seen, key)
			}
		}
	}
}

// AbandonTask 让该任务所有 pending hook 立即 deny 并清掉（任务终态/取消时防悬挂）。
func (h *HookService) AbandonTask(taskID string) {
	h.AbandonAttempt(taskID, 0)
}

// AbandonAttempt 让某 (TaskID, Attempt) 的 pending hook 立即 deny 并清掉（attempt<=0 表示全部 Attempt）。
func (h *HookService) AbandonAttempt(taskID string, attempt int) {
	if h == nil || taskID == "" {
		return
	}
	targetAttempt := 0
	if attempt > 0 {
		targetAttempt = normalizeAttempt(attempt)
	}
	h.mu.Lock()
	var victims []*pendingDecision
	for k, pd := range h.pending {
		if k.taskID != taskID {
			continue
		}
		if targetAttempt > 0 && k.attempt != targetAttempt {
			continue
		}
		victims = append(victims, pd)
		delete(h.pending, k)
	}
	// 任务结束时也按该任务 token 前缀清理重放表（即使调用方只调 AbandonTask）。
	for tok, b := range h.tokens {
		if b.taskID != taskID {
			continue
		}
		if targetAttempt > 0 && b.attempt != targetAttempt {
			continue
		}
		seenPrefix := tok + "|"
		for key := range h.seen {
			if strings.HasPrefix(key, seenPrefix) {
				delete(h.seen, key)
			}
		}
	}
	h.mu.Unlock()
	for _, pd := range victims {
		select {
		case pd.choiceCh <- "deny":
		default:
		}
	}
}

// RetireAttempt 回收某 (TaskID, Attempt) 的 hook token 并放弃其 pending（M4-2 Attempt 失效边界）。
func (h *HookService) RetireAttempt(taskID string, attempt int) {
	h.RevokeHookTokensForAttempt(taskID, attempt)
	h.AbandonAttempt(taskID, attempt)
}

func normalizeAttempt(attempt int) int {
	return model.NormalizeAttempt(attempt)
}

// RegisterPending 注册一个待决策，阻塞等待 Intervene 或超时。
func (h *HookService) RegisterPending(p HookPayload) HookResult {
	decisionID := strings.TrimSpace(p.ToolUseID)
	if decisionID == "" {
		decisionID = strings.TrimSpace(p.RequestID)
	}
	if decisionID == "" {
		decisionID = "hook-" + fmt.Sprintf("%d", time.Now().UnixNano())
	}
	attempt := normalizeAttempt(p.Attempt)
	key := pendingKey{taskID: p.TaskID, attempt: attempt, decisionID: decisionID}
	pd := &pendingDecision{
		key:        key,
		taskID:     p.TaskID,
		attempt:    attempt,
		toolUseID:  decisionID,
		toolName:   p.ToolName,
		summary:    p.Summary,
		choiceCh:   make(chan string, 1),
		registered: make(chan struct{}),
	}

	h.mu.Lock()
	if _, exists := h.pending[key]; exists {
		h.mu.Unlock()
		h.notifyDecision(p.TaskID, decisionID, p.ToolName, "deny", "task already has a pending decision")
		return HookResult{PermissionDecision: "deny", Reason: "task already has a pending decision"}
	}
	h.pending[key] = pd
	h.mu.Unlock()

	if h.onPending != nil {
		h.onPending(p.TaskID, decisionID, p.ToolName, p.Summary)
	}

	timer := time.NewTimer(h.timeout)
	defer timer.Stop()

	select {
	case choice := <-pd.choiceCh:
		if choice == "approve" {
			h.notifyDecision(p.TaskID, decisionID, p.ToolName, "allow", "user approved")
			return HookResult{PermissionDecision: "allow", Reason: "user approved"}
		}
		h.notifyDecision(p.TaskID, decisionID, p.ToolName, "deny", "user denied")
		return HookResult{PermissionDecision: "deny", Reason: "user denied"}
	case <-timer.C:
		h.mu.Lock()
		if cur, ok := h.pending[key]; ok && cur == pd {
			delete(h.pending, key)
		}
		h.mu.Unlock()
		h.notifyDecision(p.TaskID, decisionID, p.ToolName, "deny", "decision timeout")
		return HookResult{PermissionDecision: "deny", Reason: "decision timeout"}
	}
}

// RegisterPendingWithToken 是 /internal/hook 的唯一入口：token create-only，
// 只允许创建 pending；从 token 派生 TaskID+Attempt，不信任 body task_id；
// request_id 一次性防重放。
func (h *HookService) RegisterPendingWithToken(token string, p HookPayload) (HookResult, error) {
	bindingTask, bindingAttempt, ok := h.AuthenticateHookToken(token)
	if !ok {
		return HookResult{PermissionDecision: "deny", Reason: "invalid hook token"}, ErrHookTokenInvalid
	}
	if strings.TrimSpace(p.TaskID) != "" && p.TaskID != bindingTask {
		return HookResult{PermissionDecision: "deny", Reason: "hook task mismatch"}, ErrHookTaskMismatch
	}
	reqID := strings.TrimSpace(p.RequestID)
	if reqID == "" {
		return HookResult{PermissionDecision: "deny", Reason: "request_id required"}, ErrHookRequestIDRequired
	}
	seenKey := token + "|" + reqID
	h.mu.Lock()
	if _, used := h.seen[seenKey]; used {
		h.mu.Unlock()
		return HookResult{PermissionDecision: "deny", Reason: "replayed hook request"}, ErrHookReplay
	}
	h.seen[seenKey] = struct{}{}
	h.mu.Unlock()

	p.TaskID = bindingTask
	p.Attempt = bindingAttempt
	if strings.TrimSpace(p.ToolUseID) == "" {
		p.ToolUseID = reqID
	}
	return h.RegisterPending(p), nil
}

// Resolve 投递用户决策。返回 error 若任务无待决策或 decisionID 不匹配。
func (h *HookService) Resolve(taskID, decisionID, choice string) error {
	return h.ResolveAttempt(taskID, 0, decisionID, choice)
}

// ResolveAttempt 严格校验 taskID + decisionID + attempt 归属。
func (h *HookService) ResolveAttempt(taskID string, attempt int, decisionID, choice string) error {
	if choice != "approve" && choice != "deny" {
		return fmt.Errorf("hook path only supports approve/deny, got %q", choice)
	}
	if strings.TrimSpace(taskID) == "" || strings.TrimSpace(decisionID) == "" {
		return fmt.Errorf("task_id and decision_id are required")
	}
	h.mu.Lock()
	var pd *pendingDecision
	var key pendingKey
	if attempt > 0 {
		key = pendingKey{taskID: taskID, attempt: attempt, decisionID: decisionID}
		pd = h.pending[key]
	} else {
		for k, cand := range h.pending {
			if k.taskID == taskID && k.decisionID == decisionID {
				key = k
				pd = cand
				break
			}
		}
	}
	if pd == nil {
		h.mu.Unlock()
		return fmt.Errorf("no pending decision for task %s decision %s", taskID, decisionID)
	}
	delete(h.pending, key)
	h.mu.Unlock()
	pd.choiceCh <- choice
	return nil
}

// HasPending 判断任务是否有待决策。
func (h *HookService) HasPending(taskID string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	for k := range h.pending {
		if k.taskID == taskID {
			return true
		}
	}
	return false
}

// PendingDecision 返回任务的待决策信息。
func (h *HookService) PendingDecision(taskID string) (toolName, summary, toolUseID string, ok bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for k, pd := range h.pending {
		if k.taskID == taskID {
			return pd.toolName, pd.summary, pd.toolUseID, true
		}
	}
	return "", "", "", false
}

var _ = model.TaskWaitingInput
