package core

import (
	"context"
	"time"

	"github.com/chenys101/pieqi/sandboxd/doctor"
	"go.uber.org/zap"
)

// 沙箱控制面（sandboxd）运行时自愈（2026-12-31）。
//
// 背景：sandboxd 是宿主机上的独立控制面守护进程，pieqi 只做 doctor 探针。
// 它一旦退出（被调用方 Job 连坐 / 手动终止 / 崩溃），controlplane.reachable
// 探针就会超时，之后所有沙箱任务在启动前 fail-fast（2026-12-31 11:18、15:33
// 两波均如此），直到有人手动重拉 sandboxd。
//
// 这里补两层最小自愈（钩子由 cmd/pieqi 注入；nil 表示禁用、保持原 fail-closed）：
//  1. 任务启动的 doctor 检查若因 controlplane 可达性类探针失败判不健康，尝试
//     拉起一次 sandboxd 并复验一次；
//  2. 后台看门狗按周期轻量探测控制面管道，不可达即尝试拉起。
//
// 两次拉起之间有冷却（防风暴）；任何一步失败仍按原错误返回，不伪造健康报告。

const (
	// DefaultSandboxdWatchdogInterval 后台控制面看门狗默认周期。
	DefaultSandboxdWatchdogInterval = 20 * time.Second
	// defaultSandboxdHealCooldown 两次拉起尝试的最小间隔（防风暴）。
	defaultSandboxdHealCooldown = 10 * time.Second
)

func normalizeSandboxdWatchdogInterval(d time.Duration) time.Duration {
	if d <= 0 {
		return DefaultSandboxdWatchdogInterval
	}
	return d
}

func (rt *SandboxRuntime) sandboxdClock() time.Time {
	if rt != nil && rt.sandboxdNow != nil {
		return rt.sandboxdNow()
	}
	return time.Now()
}

func (rt *SandboxRuntime) sandboxdCooldown() time.Duration {
	if rt != nil && rt.sandboxdHealCooldownDur > 0 {
		return rt.sandboxdHealCooldownDur
	}
	return defaultSandboxdHealCooldown
}

// doctorReportControlPlaneDown 判断报告是否因控制面（sandboxd）不可达/超时判不健康。
// 只认 controlplane.reachable 的 controlplane_timeout / controlplane_unreachable 两类
// fail-closed 原因；配置类错误（not_configured/invalid_config）不触发自愈拉起。
func doctorReportControlPlaneDown(rep doctor.Report) bool {
	for _, c := range rep.Checks {
		if c.Name != doctor.ProbeControlPlaneReachable {
			continue
		}
		if c.Status != doctor.StatusFail {
			return false
		}
		switch c.ReasonCode {
		case "controlplane_timeout", "controlplane_unreachable":
			return true
		default:
			return false
		}
	}
	return false
}

// tryHealSandboxd 在冷却允许时调用注入的 SandboxdEnsure 拉起一次控制面。
// 返回是否真的拉起成功（调用方据此决定是否复验 doctor）。
func (rt *SandboxRuntime) tryHealSandboxd(ctx context.Context) bool {
	if rt == nil || rt.sandboxdEnsure == nil {
		return false
	}
	rt.sandboxdHealMu.Lock()
	now := rt.sandboxdClock()
	if !rt.sandboxdLastHeal.IsZero() && now.Sub(rt.sandboxdLastHeal) < rt.sandboxdCooldown() {
		rt.sandboxdHealMu.Unlock()
		return false
	}
	rt.sandboxdLastHeal = now
	rt.sandboxdHealMu.Unlock()

	healCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sandboxdHealTimeout)
	defer cancel()
	if rt.logger != nil {
		rt.logger.Warn("sandboxd control plane unreachable; attempting self-heal launch")
	}
	if err := rt.sandboxdEnsure(healCtx); err != nil {
		if rt.logger != nil {
			rt.logger.Warn("sandboxd self-heal launch failed", zap.Error(err))
		}
		return false
	}
	if rt.logger != nil {
		rt.logger.Info("sandboxd self-heal launch succeeded; control plane reachable again")
	}
	return true
}

const sandboxdHealTimeout = 10 * time.Second

// startSandboxdWatchdog 启动后台控制面看门狗（幂等；仅 Probe+Ensure 均注入时启动）。
func (rt *SandboxRuntime) startSandboxdWatchdog() {
	if rt == nil || rt.sandboxdProbe == nil || rt.sandboxdEnsure == nil {
		return
	}
	rt.sandboxdWatchdogMu.Lock()
	if rt.sandboxdWatchdogStop != nil {
		rt.sandboxdWatchdogMu.Unlock()
		return
	}
	interval := normalizeSandboxdWatchdogInterval(rt.sandboxdWatchdogInterval)
	stop := make(chan struct{})
	rt.sandboxdWatchdogStop = stop
	rt.sandboxdWatchdogWG.Add(1)
	rt.sandboxdWatchdogMu.Unlock()

	go func() {
		defer rt.sandboxdWatchdogWG.Done()
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				rt.sandboxdWatchdogTick()
			}
		}
	}()
}

func (rt *SandboxRuntime) stopSandboxdWatchdog() {
	if rt == nil {
		return
	}
	rt.sandboxdWatchdogMu.Lock()
	stop := rt.sandboxdWatchdogStop
	rt.sandboxdWatchdogStop = nil
	rt.sandboxdWatchdogMu.Unlock()
	if stop != nil {
		close(stop)
	}
	rt.sandboxdWatchdogWG.Wait()
}

// sandboxdWatchdogTick 执行一次看门狗检查：探测控制面，不可达则自愈并复探。
func (rt *SandboxRuntime) sandboxdWatchdogTick() {
	if rt == nil || rt.sandboxdProbe == nil {
		return
	}
	probe := func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		return rt.sandboxdProbe(ctx)
	}
	if err := probe(); err == nil {
		return
	} else if rt.logger != nil {
		rt.logger.Warn("sandboxd control plane watchdog probe failed; attempting self-heal", zap.Error(err))
	}
	if !rt.tryHealSandboxd(context.Background()) {
		return
	}
	if err := probe(); err != nil && rt.logger != nil {
		rt.logger.Warn("sandboxd control plane still unreachable after self-heal", zap.Error(err))
	}
}
