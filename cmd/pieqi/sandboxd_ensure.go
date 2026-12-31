package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/chenys101/pieqi/sandboxd/controlpipe"
	"go.uber.org/zap"
)

// 控制面（sandboxd）自愈接线（2026-12-31）。
//
// 背景：sandboxd 是宿主机上独立运行的控制面守护进程，pieqi 只通过命名管道做 doctor
// 探测。它一旦退出（被调用方 Job 连坐 / 手动终止 / 崩溃），所有沙箱任务都会在启动
// 前因 controlplane.reachable 超时 fail-fast，直到有人手动重拉。
//
// 这里提供两个可注入 core.SandboxRuntime 的钩子：
//   - Probe：按配置的管道名 Dial 后立即关闭（与 doctor controlplane.reachable 探针
//     同口径，但不跑整套 10 项探针、不写审计）；
//   - Ensure：探测不可达时拉起同目录 sandboxd.exe（配置 <dataRoot>/sandbox/sandboxd.json，
//     stdout/stderr 追加到 <dataRoot>/sandbox/sandboxd.log），以脱离调用方 Job 的分离
//     进程启动，并等待管道就绪。幂等：拉起前先探测，已可达直接返回。

// newSandboxdControlPlaneProbe 构造控制面轻量探测函数；pipeName 为空返回 nil（禁用）。
func newSandboxdControlPlaneProbe(pipeName string) func(context.Context) error {
	pipeName = strings.TrimSpace(pipeName)
	if pipeName == "" {
		return nil
	}
	return func(ctx context.Context) error {
		if ctx == nil {
			ctx = context.Background()
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		stream, err := controlpipe.Dial(pipeName, time.Second)
		if err != nil {
			return err
		}
		if stream != nil {
			_ = stream.Close()
		}
		return nil
	}
}

// newSandboxdEnsurer 构造控制面自愈拉起闭包；pipeName 为空返回 nil（禁用）。
func newSandboxdEnsurer(dataRoot, execPath, pipeName string, logger *zap.Logger) func(context.Context) error {
	pipeName = strings.TrimSpace(pipeName)
	if pipeName == "" {
		return nil
	}
	probe := newSandboxdControlPlaneProbe(pipeName)
	dataRoot = strings.TrimSpace(dataRoot)
	execPath = strings.TrimSpace(execPath)

	ping := func(ctx context.Context, d time.Duration) error {
		if probe == nil {
			return nil
		}
		pctx, cancel := context.WithTimeout(ctx, d)
		defer cancel()
		return probe(pctx)
	}

	return func(ctx context.Context) error {
		if ctx == nil {
			ctx = context.Background()
		}
		// 幂等：已可达（并发恢复 / 无需拉起）直接成功。
		if err := ping(ctx, 1500*time.Millisecond); err == nil {
			return nil
		}
		bin, err := resolveSandboxdExecutable(execPath)
		if err != nil {
			return err
		}
		cfgPath := filepath.Join(dataRoot, "sandbox", "sandboxd.json")
		if st, serr := os.Stat(cfgPath); serr != nil || st.IsDir() {
			return fmt.Errorf("sandboxd config unavailable: %s", cfgPath)
		}
		logPath := filepath.Join(dataRoot, "sandbox", "sandboxd.log")
		if err := spawnSandboxdDetached(bin, cfgPath, logPath); err != nil {
			return fmt.Errorf("start sandboxd: %w", err)
		}
		if logger != nil {
			logger.Info("sandboxd self-heal: launch requested",
				zap.String("binary", filepath.Base(bin)), zap.String("log", logPath))
		}
		deadline := time.Now().Add(8 * time.Second)
		for {
			if perr := ping(ctx, 800*time.Millisecond); perr == nil {
				return nil
			}
			if time.Now().After(deadline) {
				return errors.New("sandboxd control plane did not become reachable after launch")
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(250 * time.Millisecond):
			}
		}
	}
}

// resolveSandboxdExecutable 解析 sandboxd 可执行文件：优先同目录（与 pieqi.exe 同放的
// 运行位布局 ~/.pieqi/bin），否则回退 PATH。
func resolveSandboxdExecutable(execPath string) (string, error) {
	var candidates []string
	if strings.TrimSpace(execPath) != "" {
		candidates = append(candidates, filepath.Join(filepath.Dir(execPath), "sandboxd.exe"))
	}
	if p, err := exec.LookPath("sandboxd.exe"); err == nil {
		candidates = append(candidates, p)
	}
	for _, c := range candidates {
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			return c, nil
		}
	}
	return "", errors.New("sandboxd executable not found beside pieqi or in PATH")
}
