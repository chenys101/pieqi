package core

import (
	"fmt"
	"time"

	"pieqi/internal/model"

	"go.uber.org/zap"
)

// 调度韧性（P1 第二批 S3 delta）：
//   - doctor 不健康熔断：不健康期间新票 planned 延后/跳过，而不是逐票 failed；
//     短退避窗口（有界）后自动放行，观察下一次启动结果。
//   - 仓库会话锁被占用：启动前门命中时不把票判死，退回 planned 排队并记录
//     可观测等待时长；释放后由调度补拉继续。

// sandboxDoctorUnhealthyBackoff doctor 不健康短退避窗口（有界）。
// 不健康通常是瞬态（srt-win 状态被占用 / 探针并发 / 账户锁定等），
// 短退避后再试一轮，避免一整波票逐张失败和派空转 fix。
const sandboxDoctorUnhealthyBackoff = 2 * time.Minute

func (tr *TaskRunner) noteDoctorUnhealthy() {
	if tr == nil {
		return
	}
	tr.doctorUnhealthyMu.Lock()
	tr.doctorUnhealthyUntil = time.Now().Add(sandboxDoctorUnhealthyBackoff)
	until := tr.doctorUnhealthyUntil
	tr.doctorUnhealthyMu.Unlock()
	if tr.logger != nil {
		tr.logger.Warn("sandbox doctor unhealthy; backing off",
			zap.Time("retry_after", until),
			zap.Duration("backoff", sandboxDoctorUnhealthyBackoff))
	}
}

func (tr *TaskRunner) clearDoctorUnhealthy() {
	if tr == nil {
		return
	}
	tr.doctorUnhealthyMu.Lock()
	tr.doctorUnhealthyUntil = time.Time{}
	tr.doctorUnhealthyMu.Unlock()
}

// sandboxDoctorUnhealthyGate 调度门禁：熔断窗口内跳过沙箱候选（保持 planned）。
// nil-safe；非沙箱候选直接放行；窗口过后自动放行（无需显式清除）。
func (tr *TaskRunner) sandboxDoctorUnhealthyGate(task *model.Task) error {
	if tr == nil || task == nil || !task.IsSandbox() {
		return nil
	}
	tr.doctorUnhealthyMu.Lock()
	until := tr.doctorUnhealthyUntil
	tr.doctorUnhealthyMu.Unlock()
	if time.Now().Before(until) {
		return fmt.Errorf("sandbox doctor unhealthy until %s (backoff %s)",
			until.Format(time.RFC3339), sandboxDoctorUnhealthyBackoff)
	}
	return nil
}

// handleSandboxDoctorUnhealthy 启动前门命中 doctor 不健康时的处置：
// 记录熔断窗口；需求票退回 planned 由调度器窗口后自动重试（返回 true）。
// 非需求票/退库失败返回 false，由调用方按既有 fail-closed 路径落 failed。
func (tr *TaskRunner) handleSandboxDoctorUnhealthy(task *model.Task, err error) bool {
	if SandboxWiringErrorCode(err) != SandboxWiringCodeDoctorUnhealthy {
		return false
	}
	tr.noteDoctorUnhealthy()
	if task == nil || tr == nil || tr.store == nil || task.RequirementID == "" {
		return false
	}
	tr.destroyOnStartError(task)
	updated, uerr := tr.store.Update(task.ID, func(t *model.Task) bool {
		if t.Status == model.TaskRunning || t.Status == model.TaskPending {
			t.Status = model.TaskPlanned
			t.Error = ""
			t.CurrentDecision = nil
			t.FinishedAt = nil
			return true
		}
		return false
	})
	if uerr != nil || updated == nil {
		return false
	}
	tr.appendEvent(task.ID, model.TaskEvent{Type: model.EventStatus,
		Text: fmt.Sprintf("沙箱 doctor 不健康：已退回 planned，退避 %s 后自动重试（%s）",
			sandboxDoctorUnhealthyBackoff, SandboxWiringCodeDoctorUnhealthy)})
	return true
}

// handleSandboxRepoSessionBusy 启动前门命中同仓沙箱会话锁占用时的处置：
// 不再把票判死——退回 planned 排队并记录可观测等待时长与锁错误码，
// 活跃会话终态释放锁后由调度补拉继续。
func (tr *TaskRunner) handleSandboxRepoSessionBusy(task *model.Task, err error, waited time.Duration) bool {
	code := SandboxWiringErrorCode(err)
	switch code {
	case SandboxWiringCodeRepoSessionBusy, SandboxWiringCodeRepoSessionTimeout, SandboxWiringCodeRepoSessionCanceled:
	default:
		return false
	}
	if task == nil || tr == nil || tr.store == nil {
		return false
	}
	tr.destroyOnStartError(task)
	updated, uerr := tr.store.Update(task.ID, func(t *model.Task) bool {
		if t.Status == model.TaskRunning || t.Status == model.TaskPending {
			t.Status = model.TaskPlanned
			t.Error = ""
			t.CurrentDecision = nil
			t.FinishedAt = nil
			return true
		}
		return false
	})
	if uerr != nil || updated == nil {
		return false
	}
	if waited < 0 {
		waited = 0
	}
	tr.appendEvent(task.ID, model.TaskEvent{Type: model.EventStatus,
		Text: fmt.Sprintf("同仓沙箱会话锁被占用（%s）：已退回 planned 排队，已等待 %s（等待有上限），释放后自动重试",
			code, waited.Round(time.Millisecond))})
	return true
}

// handleSandboxTransientStartError 启动前门/初始化失败的统一韧性处置入口。
// 返回 true = 已处置（调用方直接 return）；false = 交回既有 fail-closed 路径。
func (tr *TaskRunner) handleSandboxTransientStartError(task *model.Task, err error, waited time.Duration) bool {
	if tr == nil || err == nil {
		return false
	}
	if tr.handleSandboxAccountLocked(task, err) {
		return true
	}
	if tr.handleSandboxDoctorUnhealthy(task, err) {
		return true
	}
	if tr.handleSandboxRepoSessionBusy(task, err, waited) {
		return true
	}
	return false
}
