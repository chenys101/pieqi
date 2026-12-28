package core

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"pieqi/internal/model"

	"github.com/google/uuid"
)

// M4-1 Attempt 正式化 + Attempt+1 创建路径。
//
// 口径（docs/notes/sandbox-v5-plan.md / ADR-0026）：
//   - 执行身份 = (LogicalTaskID, Attempt)；TaskID 每 Attempt 唯一；
//   - Attempt+1 复用旧 Attempt 的 LogicalTaskID，Attempt 递增；
//   - 新 Attempt 使用新 TaskID / 新 worktree / 新会话（不复用旧 worktree/session/审批/租约）；
//   - AttemptBaseRef 记录新 Attempt 的 base ref/commit 与来源节点状态；
//   - 复制 Node 依赖（DependsOn）与 AC（CoversAC/Verify/Role/Skills/Prompt 等规划上下文）；
//   - 旧 Attempt 保持 failed（禁止就地改 completed），只写 SupersededByTaskID 留痕；
//   - 下游调度按 Node completed 判定（见 dag_schedule.go），新 Attempt 成功后下游照常起跑。

// AttemptError 结构化 Attempt 创建错误（API 据此映射 HTTP 状态码/错误码）。
type AttemptError struct {
	Code    string
	Message string
	Err     error
}

func (e *AttemptError) Error() string {
	if e == nil {
		return ""
	}
	if e.Message != "" {
		return e.Message
	}
	if e.Code != "" {
		return "attempt error: " + e.Code
	}
	return "attempt error"
}

func (e *AttemptError) Unwrap() error { return e.Err }

// Attempt 错误码（稳定字符串，API/测试按它检索）。
const (
	AttemptCodeSourceNotFailed     = "attempt_source_not_failed"
	AttemptCodeNotLatest           = "attempt_not_latest"
	AttemptCodeInProgress          = "attempt_in_progress"
	AttemptCodeAlreadyExists       = "attempt_already_exists"
	AttemptCodeIdempotencyConflict = "attempt_idempotency_conflict"
	AttemptCodeMetaTask            = "attempt_meta_task_not_allowed"
	// AttemptCodeSandboxDowngradeUnconfirmed 沙箱任务降级为 off 必须显式确认。
	AttemptCodeSandboxDowngradeUnconfirmed = "sandbox_downgrade_confirmation_required"
)

// AttemptCreateOptions Attempt+1 创建选项。
type AttemptCreateOptions struct {
	// SandboxMode 可选模式覆盖（nil = 继承旧 Attempt 的 sandbox_mode_at_start）。
	// M4-3 的降级确认会传 off；覆盖为 off 时必须同时 ConfirmSandboxDowngrade=true。
	SandboxMode *model.SandboxMode
	// ConfirmSandboxDowngrade 显式确认将沙箱 Attempt 降级为无沙箱（sandbox_mode=off）。
	// 来源 sandbox_mode_at_start=sandbox 且本次覆盖为 off 时必填；未确认拒绝、不静默降级。
	ConfirmSandboxDowngrade bool
	// IdempotencyKey 可选幂等键：同一来源 Attempt 重复提交同一 key 返回既有新 Attempt。
	IdempotencyKey string
	// Actor 预留审计/事件字段（当前不参与逻辑）。
	Actor string
}

// AttemptCreateResult 创建结果。
type AttemptCreateResult struct {
	Task       *model.Task
	Previous   *model.Task
	Idempotent bool
}

// CreateNextAttempt 为失败的来源 Attempt 创建 Attempt+1（显式用户动作）。
//
// 校验顺序（全部在 TaskStore 写锁内复核，避免并发重复 Attempt）：
//  1. 来源存在；编排 meta 任务（[plan]/[split]/[ac]）不可重试；
//  2. 来源状态必须为 failed（非 failed 拒绝，旧 Attempt 不就地改 completed）；
//  3. 同一 LogicalTaskID 下若已有活跃 Attempt（planned/pending/running/waiting_input）拒绝；
//  4. 来源必须是当前最新 Attempt（否则拒绝 stale 创建）；
//  5. 同一来源重试且 idempotency_key 匹配既有后继 Attempt → 幂等返回既有任务。
func CreateNextAttempt(ctx context.Context, store *TaskStore, requirements *RequirementStore, sourceTaskID string, opts AttemptCreateOptions) (*AttemptCreateResult, error) {
	if store == nil {
		return nil, fmt.Errorf("task store not wired")
	}
	sourceTaskID = strings.TrimSpace(sourceTaskID)
	if sourceTaskID == "" {
		return nil, fmt.Errorf("%w: task id required", ErrTaskNotFound)
	}
	srcSnap, ok := store.Get(sourceTaskID)
	if !ok || srcSnap == nil {
		return nil, fmt.Errorf("%w: %s", ErrTaskNotFound, sourceTaskID)
	}
	if err := validateAttemptSource(srcSnap); err != nil {
		return nil, err
	}
	if err := validateAttemptSandboxDowngrade(srcSnap, opts); err != nil {
		return nil, err
	}
	idem := strings.TrimSpace(opts.IdempotencyKey)
	baseRef, commit := resolveAttemptBaseRef(ctx, requirements, srcSnap)
	now := time.Now()

	store.mu.Lock()
	defer store.mu.Unlock()

	src, ok := store.tasks[sourceTaskID]
	if !ok || src == nil {
		return nil, fmt.Errorf("%w: %s", ErrTaskNotFound, sourceTaskID)
	}
	if err := validateAttemptSource(src); err != nil {
		return nil, err
	}
	if err := validateAttemptSandboxDowngrade(src, opts); err != nil {
		return nil, err
	}

	logicalID := src.EffectiveLogicalTaskID()
	srcAttempt := src.EffectiveAttempt()
	var maxAttempt int
	var nextExisting *model.Task
	activeOther := false
	for _, t := range store.tasks {
		if t == nil || t.EffectiveLogicalTaskID() != logicalID {
			continue
		}
		a := t.EffectiveAttempt()
		if a > maxAttempt {
			maxAttempt = a
		}
		if a == srcAttempt+1 {
			nextExisting = t
		}
		if t.ID != src.ID && attemptStatusInProgress(t.Status) {
			activeOther = true
		}
	}

	// 幂等：同一来源 + 同一 key → 返回既有后继 Attempt（不重复创建）。
	if nextExisting != nil && idem != "" && strings.TrimSpace(nextExisting.AttemptIdempotencyKey) == idem {
		return &AttemptCreateResult{
			Task:       snapshot(nextExisting),
			Previous:   snapshot(src),
			Idempotent: true,
		}, nil
	}
	if nextExisting != nil && idem != "" && strings.TrimSpace(nextExisting.AttemptIdempotencyKey) != "" {
		return nil, &AttemptError{
			Code:    AttemptCodeIdempotencyConflict,
			Message: fmt.Sprintf("attempt %d for logical task %s already exists with a different idempotency key", srcAttempt+1, logicalID),
		}
	}
	if activeOther {
		return nil, &AttemptError{
			Code:    AttemptCodeInProgress,
			Message: fmt.Sprintf("logical task %s already has an attempt in progress", logicalID),
		}
	}
	if maxAttempt > srcAttempt {
		if nextExisting != nil {
			return nil, &AttemptError{
				Code:    AttemptCodeAlreadyExists,
				Message: fmt.Sprintf("attempt %d for logical task %s already exists (status=%s)", srcAttempt+1, logicalID, nextExisting.Status),
			}
		}
		return nil, &AttemptError{
			Code:    AttemptCodeNotLatest,
			Message: fmt.Sprintf("source task is not the latest attempt (latest=%d source=%d)", maxAttempt, srcAttempt),
		}
	}

	next := buildNextAttemptTask(src, baseRef, commit, opts, now)
	created, err := store.createLocked(next)
	if err != nil {
		return nil, err
	}

	// 旧 Attempt 保持 failed；只记接替关系与时间线事件（不修改状态）。
	supersededAt := now
	src.SupersededByTaskID = created.ID
	src.SupersededAt = &supersededAt
	store.AppendEvent(src, model.TaskEvent{
		Type: model.EventStatus,
		Text: fmt.Sprintf("已被 Attempt %d 接替（task %s）", created.Attempt, created.ID),
		At:   now,
	})
	src.UpdatedAt = now
	if err := store.persist(src); err != nil {
		delete(store.tasks, created.ID)
		if store.backend != nil {
			_ = store.backend.DeleteTask(created.ID)
		}
		return nil, err
	}

	return &AttemptCreateResult{
		Task:     snapshot(created),
		Previous: snapshot(src),
	}, nil
}

func validateAttemptSource(src *model.Task) error {
	if src == nil {
		return fmt.Errorf("%w: nil task", ErrTaskNotFound)
	}
	if IsMetaRequirementTask(src) {
		return &AttemptError{
			Code:    AttemptCodeMetaTask,
			Message: "requirement meta task cannot create next attempt",
		}
	}
	// 2026-12-28：cancelled 与 failed 一样允许 Attempt+1 —— 用户拒绝审批会按 F-2 直接
	// 置 cancelled，没有重试入口的话一次误拒就只能整批重新物化；cancelled 同样是一次
	// 已终止的 Attempt，新 Attempt 走新 TaskID/worktree，旧 Attempt 保留 cancelled 留痕。
	if src.Status != model.TaskFailed && src.Status != model.TaskCancelled {
		return &AttemptError{
			Code:    AttemptCodeSourceNotFailed,
			Message: fmt.Sprintf("task status is %s, want failed or cancelled", src.Status),
		}
	}
	return nil
}

// validateAttemptSandboxDowngrade 沙箱 Attempt 显式降级为 off 必须带确认（M4-3）：
// 未确认不得静默降级/自动新建非沙箱 Attempt；非沙箱来源/继承沙箱/显式开启沙箱不需要确认。
func validateAttemptSandboxDowngrade(src *model.Task, opts AttemptCreateOptions) error {
	if src == nil || !src.IsSandbox() {
		return nil
	}
	if opts.SandboxMode == nil {
		// 缺省继承旧 Attempt 的 sandbox_mode_at_start（仍为沙箱），不是降级。
		return nil
	}
	if model.NormalizeSandboxMode(string(*opts.SandboxMode)).IsSandbox() {
		return nil
	}
	if opts.ConfirmSandboxDowngrade {
		return nil
	}
	return &AttemptError{
		Code:    AttemptCodeSandboxDowngradeUnconfirmed,
		Message: "sandbox attempt downgrade to off requires explicit confirmation (confirm_sandbox_downgrade=true)",
	}
}

func attemptStatusInProgress(st model.TaskStatus) bool {
	switch st {
	case model.TaskPlanned, model.TaskPending, model.TaskRunning, model.TaskWaitingInput:
		return true
	default:
		return false
	}
}

func buildNextAttemptTask(src *model.Task, baseRef, commit string, opts AttemptCreateOptions, now time.Time) *model.Task {
	logicalID, attempt := src.NextAttempt()
	sandboxMode := src.SandboxMode
	if opts.SandboxMode != nil {
		sandboxMode = model.NormalizeSandboxMode(string(*opts.SandboxMode))
	}
	// 新 Attempt 不复用旧 worktree/分支：requirement 票留空 WorktreePath，由 Start 以新
	// TaskID 建 task/<newID> worktree；短路径直接跑项目目录（WorktreePath==ProjectPath）时
	// 保持原路径语义，避免误建 git worktree。
	worktreePath := ""
	if src.WorktreePath != "" && src.ProjectPath != "" &&
		strings.EqualFold(filepath.Clean(src.WorktreePath), filepath.Clean(src.ProjectPath)) {
		worktreePath = src.WorktreePath
	}
	source := src.Source
	if source == "" {
		source = model.SourceHTTP
	}
	next := &model.Task{
		ID:             uuid.New().String(),
		Source:         source,
		Agent:          src.Agent,
		Model:          src.Model,
		Mode:           src.Mode,
		Modes:          append([]model.ModeOption(nil), src.Modes...),
		ProjectID:      src.ProjectID,
		ProjectPath:    src.ProjectPath,
		WorktreePath:   worktreePath,
		Worktree:       src.Worktree,
		Status:         model.TaskPlanned,
		Prompt:         src.Prompt,
		Title:          src.Title,
		Role:           src.Role,
		Skills:         append([]string(nil), src.Skills...),
		CoversAC:       append([]string(nil), src.CoversAC...),
		Verify:         src.Verify,
		DependsOn:      append([]string(nil), src.DependsOn...),
		RequirementID:  src.RequirementID,
		NodeID:         src.NodeID,
		LogicalTaskID:  logicalID,
		Attempt:        attempt,
		SandboxMode:    sandboxMode,
		OriginChannel:  src.OriginChannel,
		OriginChatID:   src.OriginChatID,
		OriginIdentity: src.OriginIdentity,
		OriginBotID:    src.OriginBotID,
		AttemptBaseRef: &model.AttemptBaseRef{
			BaseRef:       baseRef,
			Commit:        commit,
			SourceTaskID:  src.ID,
			SourceAttempt: src.EffectiveAttempt(),
			NodeID:        src.NodeID,
			NodeStatus:    src.Status,
			NodeCompleted: NodeDone(src),
			CapturedAt:    now,
		},
		AttemptIdempotencyKey: strings.TrimSpace(opts.IdempotencyKey),
	}
	// Attempt+1 按**新** Attempt 自身的模式/布局固化（继承或降级都在同一时点判定）：
	// 不能沿用旧 Attempt 的布局快照，否则显式降级后布局仍写着 worktree。
	next.SandboxLayout = SandboxLayoutSnapshot(next)
	return next
}

// resolveAttemptBaseRef 解析新 Attempt 的 worktree 起点：需求集成分支（合入 tip）优先，
// 其次仓库默认基线，最后回退旧 Attempt 的 BaseRef；无 git / 解析失败时留空（best-effort）。
func resolveAttemptBaseRef(ctx context.Context, requirements *RequirementStore, src *model.Task) (baseRef, commit string) {
	if src == nil {
		return "", ""
	}
	repo := strings.TrimSpace(src.ProjectPath)
	if src.RequirementID != "" && requirements != nil {
		if req, ok := requirements.Get(src.RequirementID); ok && req != nil {
			if br := strings.TrimSpace(req.IntegrationBranch); br != "" {
				baseRef = br
			}
			if repo == "" {
				repo = strings.TrimSpace(req.ProjectPath)
			}
		}
	}
	if baseRef == "" && repo != "" {
		if resolved, err := resolveBaseRef(ctx, repo); err == nil {
			baseRef = strings.TrimSpace(resolved)
		}
	}
	if baseRef == "" && src.AttemptBaseRef != nil {
		baseRef = strings.TrimSpace(src.AttemptBaseRef.BaseRef)
	}
	if baseRef != "" && repo != "" {
		if out, err := gitOutputCtx(ctx, repo, "rev-parse", "--verify", baseRef+"^{commit}"); err == nil {
			commit = strings.TrimSpace(out)
		}
	}
	return baseRef, commit
}

// sameLogicalNode 判断两个 Task 是否属于同一逻辑节点/逻辑任务（Attempt+1 共享 LogicalTaskID；
// 旧数据缺 LogicalTaskID 时回退 RequirementID+NodeID）。
func sameLogicalNode(a, b *model.Task) bool {
	if a == nil || b == nil {
		return false
	}
	if la, lb := a.EffectiveLogicalTaskID(), b.EffectiveLogicalTaskID(); la != "" && la == lb {
		return true
	}
	if a.RequirementID == "" || a.RequirementID != b.RequirementID {
		return false
	}
	na, nb := strings.TrimSpace(a.NodeID), strings.TrimSpace(b.NodeID)
	return na != "" && na == nb
}
