package sandbox

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// M2-4：Reaper —— 任务结束/取消/失败/崩溃重启后的 ACL/SID 幂等回收与启动对账。
//
// 冻结口径（v5 / G12 / M0-0 §9.1）：
//   - 按 TaskID / Attempt 精确前缀回收孤儿 ACL/SID（attempt:<TaskID>:<Attempt>）；
//   - 重复回收幂等（第二次无匹配返回 Count=0, err=nil）；
//   - 前缀边界严格：回收 task t1 attempt 1 绝不误删 t1 attempt 10 或 task t10；
//   - Reconcile 供 pieqi 启动对账：只回收 attempt:* 中不在活跃集合的孤儿，不碰非 attempt 主体。

// ReapRequest 回收请求。Attempt<=0 表示该任务全部 Attempt。
type ReapRequest struct {
	TaskID  string `json:"task_id"`
	Attempt int    `json:"attempt,omitempty"`
}

// ReapResult 回收结果。
type ReapResult struct {
	TaskID     string   `json:"task_id"`
	Attempt    int      `json:"attempt,omitempty"`
	Principals []string `json:"principals,omitempty"`
	Count      int      `json:"count"`
	Revision   uint64   `json:"revision,omitempty"`
}

// ActiveAttempt 对账时仍存活的 Attempt 逻辑身份。
type ActiveAttempt struct {
	TaskID  string `json:"task_id"`
	Attempt int    `json:"attempt"`
}

// ReconcileResult 启动对账结果。
type ReconcileResult struct {
	Reclaimed       []string `json:"reclaimed,omitempty"`
	Kept            []string `json:"kept,omitempty"`
	ReclaimedSecret []string `json:"reclaimed_secret,omitempty"`
	Count           int      `json:"count"`
}

// Reconciler 启动对账接口（pieqi 进程启动时调用；本批为接口+内存/fake 实现）。
type Reconciler interface {
	Reconcile(ctx context.Context, active []ActiveAttempt) (ReconcileResult, error)
}

// Reaper 回收器：可选同步撤销 LeaseManager 租约，再回收 ACL 后端 principal。
type Reaper struct {
	Backend ACLBackend
	Manager LeaseManager
	// Secrets 可选：显式秘密 deny 管理器；按 (TaskID, Attempt) holder 精确回收。
	Secrets *SecretDenyManager
	// Attempts 可选：Attempt 身份/根归属注册表；回收时退休对应 Attempt（M4-2）。
	Attempts *AttemptRegistry
	mu       sync.Mutex
}

// NewReaper 构造 Reaper；manager 可为 nil（崩溃重启后只有后端孤儿 ACL 可回收）。
func NewReaper(backend ACLBackend, manager ...LeaseManager) *Reaper {
	r := &Reaper{Backend: backend}
	if len(manager) > 0 {
		r.Manager = manager[0]
	}
	return r
}

func validReapTaskID(taskID string) string {
	taskID = strings.TrimSpace(taskID)
	if taskID == "" || strings.ContainsAny(taskID, ":*? \t\r\n") {
		return ""
	}
	return taskID
}

// principalAttemptValue 解析 attempt:<taskID>:<attempt> 中的 attempt 数字。
func principalAttemptValue(principal string) (taskID string, attempt int, ok bool) {
	p := strings.TrimSpace(principal)
	if !strings.HasPrefix(p, "attempt:") {
		return "", 0, false
	}
	rest := strings.TrimPrefix(p, "attempt:")
	idx := strings.LastIndex(rest, ":")
	if idx <= 0 || idx == len(rest)-1 {
		return "", 0, false
	}
	taskID = rest[:idx]
	numStr := rest[idx+1:]
	if numStr == "" {
		return "", 0, false
	}
	for _, c := range numStr {
		if c < '0' || c > '9' {
			return "", 0, false
		}
	}
	n, err := strconv.Atoi(numStr)
	if err != nil || n <= 0 {
		return "", 0, false
	}
	if validReapTaskID(taskID) == "" {
		return "", 0, false
	}
	return taskID, n, true
}

func principalMatchesReap(principal, taskID string, attempt int) bool {
	pTask, pAttempt, ok := principalAttemptValue(principal)
	if !ok || pTask != taskID {
		return false
	}
	if attempt > 0 && pAttempt != attempt {
		return false
	}
	return true
}

// Reap 按 TaskID(+Attempt) 回收租约与 ACL/SID；幂等。
func (r *Reaper) Reap(ctx context.Context, req ReapRequest) (ReapResult, error) {
	res := ReapResult{TaskID: strings.TrimSpace(req.TaskID), Attempt: req.Attempt}
	if r == nil || r.Backend == nil {
		return res, &ACLError{Code: ACLCodeInvalidRequest, Detail: "reaper requires acl backend"}
	}
	taskID := validReapTaskID(req.TaskID)
	if taskID == "" {
		return res, &ACLError{Code: ACLCodeInvalidRequest, Detail: "valid task_id required for reap"}
	}
	res.TaskID = taskID
	if req.Attempt < 0 {
		return res, &ACLError{Code: ACLCodeInvalidRequest, Detail: "attempt must be >= 0"}
	}
	if err := ctxErr(ctx); err != nil {
		return res, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.Manager != nil {
		rev, err := r.Manager.RevokeTask(taskID, req.Attempt)
		if err != nil {
			return res, err
		}
		res.Revision = rev
	}
	prefix := "attempt:" + taskID + ":"
	principals, err := r.Backend.ListPrincipals(prefix)
	if err != nil {
		return res, err
	}
	var matched []string
	for _, p := range principals {
		if principalMatchesReap(p, taskID, req.Attempt) {
			matched = append(matched, p)
		}
	}
	sort.Strings(matched)
	for _, p := range matched {
		if err := ctxErr(ctx); err != nil {
			res.Principals = append(res.Principals, p)
			res.Count = len(res.Principals)
			return res, err
		}
		if err := r.Backend.RevokePrincipal(p); err != nil {
			return res, err
		}
		res.Principals = append(res.Principals, p)
	}
	res.Count = len(res.Principals)
	if r.Secrets != nil {
		if _, serr := r.Secrets.ReleaseTask(taskID, req.Attempt); serr != nil {
			return res, serr
		}
	}
	if r.Attempts != nil {
		r.Attempts.RetireByTask(taskID, req.Attempt)
	}
	return res, nil
}

// ReapTask 回收某任务全部 Attempt 的 ACL/SID。
func (r *Reaper) ReapTask(ctx context.Context, taskID string) (ReapResult, error) {
	return r.Reap(ctx, ReapRequest{TaskID: taskID})
}

// ReapAttempt 回收某任务单个 Attempt 的 ACL/SID。
func (r *Reaper) ReapAttempt(ctx context.Context, taskID string, attempt int) (ReapResult, error) {
	return r.Reap(ctx, ReapRequest{TaskID: taskID, Attempt: attempt})
}

// Reconcile 启动对账：回收所有 attempt:* 中不在 active 集合的孤儿 principal。
func (r *Reaper) Reconcile(ctx context.Context, active []ActiveAttempt) (ReconcileResult, error) {
	var res ReconcileResult
	if r == nil || r.Backend == nil {
		return res, &ACLError{Code: ACLCodeInvalidRequest, Detail: "reaper requires acl backend"}
	}
	if err := ctxErr(ctx); err != nil {
		return res, err
	}
	keep := make(map[string]struct{}, len(active))
	for _, a := range active {
		tid := validReapTaskID(a.TaskID)
		if tid == "" {
			continue
		}
		attempt := a.Attempt
		if attempt <= 0 {
			attempt = 1
		}
		keep[AttemptPrincipal(tid, attempt)] = struct{}{}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	principals, err := r.Backend.ListPrincipals("attempt:")
	if err != nil {
		return res, err
	}
	sort.Strings(principals)
	for _, p := range principals {
		taskID, attempt, ok := principalAttemptValue(p)
		if !ok {
			continue // 非 attempt principal 不归 reaper 管
		}
		if _, ok := keep[p]; ok {
			res.Kept = append(res.Kept, p)
			continue
		}
		if err := ctxErr(ctx); err != nil {
			return res, err
		}
		if err := r.Backend.RevokePrincipal(p); err != nil {
			return res, err
		}
		if r.Manager != nil {
			if _, err := r.Manager.RevokeTask(taskID, attempt); err != nil {
				return res, err
			}
		}
		if r.Attempts != nil {
			r.Attempts.RetireByTask(taskID, attempt)
		}
		res.Reclaimed = append(res.Reclaimed, p)
	}
	// 崩溃后可能只留下 manager 租约而 ACL principal 已不存在；同样按 (TaskID, Attempt)
	// 回收孤儿租约并退休旧 Attempt，活跃集合内的一律保留。
	if r.Manager != nil {
		seen := make(map[string]struct{})
		for _, g := range r.Manager.Plan().Grants {
			principal := strings.TrimSpace(g.Principal)
			if principal == "" {
				principal = AttemptPrincipal(g.TaskID, g.Attempt)
			}
			pTask, pAttempt, ok := principalAttemptValue(principal)
			if !ok {
				continue
			}
			if _, ok := keep[principal]; ok {
				continue
			}
			key := pTask + ":" + strconv.Itoa(pAttempt)
			if _, done := seen[key]; done {
				continue
			}
			seen[key] = struct{}{}
			if err := ctxErr(ctx); err != nil {
				return res, err
			}
			if _, err := r.Manager.RevokeTask(pTask, pAttempt); err != nil {
				return res, err
			}
			if r.Attempts != nil {
				r.Attempts.RetireByTask(pTask, pAttempt)
			}
			res.Reclaimed = append(res.Reclaimed, principal)
		}
	}
	if r.Secrets != nil {
		released, serr := r.Secrets.ReleaseInactive(active)
		res.ReclaimedSecret = released
		if serr != nil {
			return res, serr
		}
	}
	res.Count = len(res.Reclaimed)
	return res, nil
}

var _ Reconciler = (*Reaper)(nil)

// ReapError 预留结构化回收错误包装（当前直接透传 ACLError/ctx）。
type ReapError struct {
	Code      string `json:"code"`
	TaskID    string `json:"task_id,omitempty"`
	Attempt   int    `json:"attempt,omitempty"`
	Principal string `json:"principal,omitempty"`
	Detail    string `json:"detail,omitempty"`
	Err       error  `json:"-"`
}

func (e *ReapError) Error() string {
	if e == nil {
		return ""
	}
	msg := "sandbox: " + e.Code
	if e.TaskID != "" {
		msg += " task=" + e.TaskID
	}
	if e.Principal != "" {
		msg += fmt.Sprintf(" principal=%q", e.Principal)
	}
	if e.Detail != "" {
		msg += ": " + e.Detail
	}
	if e.Err != nil {
		msg += ": " + e.Err.Error()
	}
	return msg
}

func (e *ReapError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

func (e *ReapError) ReasonCode() string {
	if e == nil {
		return ""
	}
	return e.Code
}
