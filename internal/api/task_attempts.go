package api

import (
	"errors"
	"io"
	"net/http"
	"strings"

	"pieqi/internal/agent"
	"pieqi/internal/core"
	"pieqi/internal/model"

	"github.com/gin-gonic/gin"
)

// createAttemptReq POST /api/tasks/:id/attempts 请求体（全部可选）。
type createAttemptReq struct {
	// SandboxMode / SandboxEnabled / Sandbox 显式覆盖新 Attempt 的 sandbox_mode_at_start；
	// 缺省继承旧 Attempt（M4-3 降级确认会传 off；本批只做创建路径）。
	SandboxMode    string `json:"sandbox_mode,omitempty"`
	SandboxEnabled *bool  `json:"sandbox_enabled,omitempty"`
	Sandbox        *bool  `json:"sandbox,omitempty"`
	// ConfirmSandboxDowngrade 显式确认把沙箱任务降级为无沙箱（sandbox_mode=off）。
	// 来源 sandbox_mode_at_start=sandbox 且本次覆盖为 off 时必填 true；否则 400
	// sandbox_downgrade_confirmation_required，不落库、不自动降级。
	ConfirmSandboxDowngrade bool `json:"confirm_sandbox_downgrade,omitempty"`
	// IdempotencyKey 可选幂等键（也支持 Idempotency-Key 请求头）；同一来源重试返回既有 Attempt。
	IdempotencyKey string `json:"idempotency_key,omitempty"`
	// Start 是否创建后立即启动（缺省 true）。false 时新 Attempt 保持 planned，可经 /start 启动。
	Start *bool `json:"start,omitempty"`
}

// createTaskAttempt POST /api/tasks/:id/attempts — Attempt+1 显式创建入口（M4-1）。
//
// 仅接受 failed / cancelled 的来源 Attempt（cancelled 例如用户拒绝审批，2026-12-28 起
// 也可显式重试）；新 Attempt 复用 LogicalTaskID、Attempt+1、新 TaskID；
// 复制 Node 依赖与 AC；旧 Attempt 保持原状态并记录 SupersededByTaskID；下游按 Node completed
// 判定（新 Attempt 成功后下游照常起跑）。鉴权沿用 /api 组（host:admin / 远程有效凭据）。
func (s *Server) createTaskAttempt(c *gin.Context) {
	if s == nil || s.store == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "task store not configured"})
		return
	}
	id := strings.TrimSpace(c.Param("id"))
	var body createAttemptReq
	if err := c.ShouldBindJSON(&body); err != nil && !errors.Is(err, io.EOF) {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	idem := strings.TrimSpace(body.IdempotencyKey)
	if idem == "" {
		idem = strings.TrimSpace(c.GetHeader("Idempotency-Key"))
	}
	autoStart := true
	if body.Start != nil {
		autoStart = *body.Start
	}

	src, ok := s.store.Get(id)
	if !ok || src == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "task not found", "code": "task_not_found"})
		return
	}

	var sandboxOverride *model.SandboxMode
	effectiveSandbox := src.IsSandbox()
	if strings.TrimSpace(body.SandboxMode) != "" || body.SandboxEnabled != nil || body.Sandbox != nil {
		on := effectiveSandbox
		if strings.TrimSpace(body.SandboxMode) != "" {
			on = model.NormalizeSandboxMode(body.SandboxMode) == model.SandboxModeSandbox
		}
		if body.SandboxEnabled != nil {
			on = *body.SandboxEnabled
		}
		if body.Sandbox != nil {
			on = *body.Sandbox
		}
		mode := model.SandboxModeOff
		if on {
			mode = model.SandboxModeSandbox
		}
		sandboxOverride = &mode
		effectiveSandbox = on
	}
	// M4-3：沙箱任务显式降级为无沙箱必须带确认；未确认拒绝（不静默降级/不自动新建非沙箱 Attempt）。
	if src.IsSandbox() && !effectiveSandbox && !body.ConfirmSandboxDowngrade {
		c.JSON(http.StatusBadRequest, gin.H{
			"error": "sandbox attempt downgrade requires explicit confirmation",
			"code":  core.AttemptCodeSandboxDowngradeUnconfirmed,
			"hint":  "set confirm_sandbox_downgrade=true to create a non-sandbox Attempt+1",
		})
		return
	}
	// M1-7：沙箱任务按 agent×transport 能力矩阵准入（创建时拒绝，不静默回退/改配置）。
	if effectiveSandbox && (src.Status == model.TaskFailed || src.Status == model.TaskCancelled) && !core.IsMetaRequirementTask(src) {
		agentName := strings.TrimSpace(src.Agent)
		if agentName == "" {
			if resolved, err := s.resolveAgent(""); err == nil {
				agentName = resolved
			}
		}
		if agentName != "" {
			if err := agent.CheckSandboxTransport(agentName, s.effectiveClaudeTransport()); err != nil {
				writeSandboxTransportError(c, err)
				return
			}
		}
	}

	res, err := core.CreateNextAttempt(c.Request.Context(), s.store, s.requirements, id, core.AttemptCreateOptions{
		SandboxMode:             sandboxOverride,
		ConfirmSandboxDowngrade: body.ConfirmSandboxDowngrade,
		IdempotencyKey:          idem,
	})
	if err != nil {
		writeAttemptError(c, err)
		return
	}

	if !res.Idempotent {
		// 2.4：Attempt+1 接替旧 Attempt 时销毁旧沙箱资源（Close→锁→cleanup→私有配置/worktree），
		// 不把旧 lease/ACL/fs-helper 留给新 Attempt 继承。
		if s.runner != nil && res.Previous != nil {
			_ = s.runner.DestroySandboxTask(res.Previous.ID, core.SandboxDestroyReasonDelete)
		}
		// M4-2：旧 Attempt 失效即回收其 hook token/pending，新 Attempt 不复用旧凭据。
		if s.hooks != nil && res.Previous != nil {
			s.hooks.RetireAttempt(res.Previous.ID, res.Previous.EffectiveAttempt())
		}
		if s.bus != nil {
			if res.Previous != nil {
				s.bus.Publish(core.Event{Type: "task_updated", TaskID: res.Previous.ID, Task: res.Previous})
			}
			if res.Task != nil {
				s.bus.Publish(core.Event{Type: "task_created", TaskID: res.Task.ID, Task: res.Task})
			}
		}
		// 默认立即启动（与 POST /api/tasks 的 create→Start 一致）；Start 对 planned 票
		// 先经 ActivatePlanned 检查依赖（Node completed），依赖未满足则保持 planned。
		//
		// 需求票必须走调度门禁（StartReadyInRequirement → startPlannedTasks），不能直接
		// Start：直起会绕过实现类并行上限与同仓沙箱会话串行，多张沙箱 Attempt+1 同仓
		// 同时起跑时，后到者等仓库会话锁 30s 后 fail-closed（sandbox_repo_session_busy）。
		if autoStart && s.runner != nil && res.Task != nil && res.Task.Status == model.TaskPlanned {
			if rid := strings.TrimSpace(res.Task.RequirementID); rid != "" {
				s.runner.StartReadyInRequirement(rid)
			} else {
				s.runner.Start(c.Request.Context(), res.Task)
			}
			if cur, ok := s.store.Get(res.Task.ID); ok && cur != nil {
				res.Task = cur
			}
		}
	}

	status := http.StatusCreated
	if res.Idempotent {
		status = http.StatusOK
	}
	resp := gin.H{
		"task":             res.Task,
		"task_id":          res.Task.ID,
		"logical_task_id":  res.Task.EffectiveLogicalTaskID(),
		"attempt":          res.Task.EffectiveAttempt(),
		"previous_task_id": res.Previous.ID,
		"idempotent":       res.Idempotent,
	}
	if res.Task.AttemptBaseRef != nil {
		resp["attempt_base_ref"] = res.Task.AttemptBaseRef
	}
	c.JSON(status, resp)
}

func writeAttemptError(c *gin.Context, err error) {
	if err == nil {
		return
	}
	if errors.Is(err, core.ErrTaskNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error(), "code": "task_not_found"})
		return
	}
	var ae *core.AttemptError
	if errors.As(err, &ae) {
		status := http.StatusConflict
		if ae.Code == core.AttemptCodeSandboxDowngradeUnconfirmed {
			status = http.StatusBadRequest
		}
		c.JSON(status, gin.H{"error": ae.Message, "code": ae.Code})
		return
	}
	c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
}
