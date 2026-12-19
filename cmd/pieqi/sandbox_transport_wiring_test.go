package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"pieqi/internal/agent"
	"pieqi/internal/agent/transport"
	"pieqi/internal/core"
	"pieqi/internal/model"

	"github.com/chenys101/pieqi/sandboxd/doctor"
	"go.uber.org/zap"
)

func TestSandboxTransportFactoryFor_DisabledReturnsNil(t *testing.T) {
	if got := sandboxTransportFactoryFor(nil, nil); got != nil {
		t.Fatalf("disabled factory=%v want nil", got)
	}
}

func TestSandboxTransportFactoryFor_Dispatch(t *testing.T) {
	store, _ := newCmdWiringStore(t)
	work := t.TempDir()
	nonSandbox, err := store.Create(&model.Task{ProjectID: "p", ProjectPath: work, WorktreePath: work, Prompt: "p", Agent: agent.AgentClaude})
	if err != nil {
		t.Fatal(err)
	}
	sandboxTask, err := store.Create(&model.Task{ProjectID: "p", ProjectPath: work, WorktreePath: work, Prompt: "p", Agent: agent.AgentClaude, SandboxMode: model.SandboxModeSandbox})
	if err != nil {
		t.Fatal(err)
	}
	factory := sandboxTransportFactoryFor(new(core.SandboxRuntime), store)
	if factory == nil {
		t.Fatal("sandbox runtime must yield non-nil dispatcher")
	}
	missingCmd := filepath.Join(t.TempDir(), "missing-agent.exe")
	// 非任务（TaskID 空）走 LocalFactory：由启动失败暴露，不是沙箱路由错误。
	if _, err := factory(context.Background(), transport.Spec{Command: missingCmd}); err == nil || strings.Contains(err.Error(), "sandbox transport:") {
		t.Fatalf("empty task id should fall back to LocalFactory, err=%v", err)
	}
	// 未知任务 fail-closed。
	if _, err := factory(context.Background(), transport.Spec{Command: missingCmd, TaskID: "no-such-task"}); err == nil || !strings.Contains(err.Error(), "not found (fail-closed)") {
		t.Fatalf("unknown task err=%v", err)
	}
	// 非沙箱任务走 LocalFactory（不是沙箱路由错误）。
	if _, err := factory(context.Background(), transport.Spec{Command: missingCmd, TaskID: nonSandbox.ID, Attempt: 1}); err == nil || strings.Contains(err.Error(), "sandbox transport:") {
		t.Fatalf("non-sandbox task should fall back to LocalFactory, err=%v", err)
	}
	// 沙箱任务 Attempt 不匹配 fail-closed（不落到 LocalFactory）。
	if _, err := factory(context.Background(), transport.Spec{Command: missingCmd, TaskID: sandboxTask.ID, Attempt: 2}); err == nil || !strings.Contains(err.Error(), "attempt mismatch") {
		t.Fatalf("attempt mismatch err=%v", err)
	}
	// 沙箱任务路由到 SandboxRuntime 工厂（零值 runtime 配置缺失 fail-closed），绝不回退 LocalFactory。
	if _, err := factory(context.Background(), transport.Spec{Command: missingCmd, TaskID: sandboxTask.ID, Attempt: 1}); err == nil || core.SandboxWiringErrorCode(err) != core.SandboxWiringCodeTransportUnavailable {
		t.Fatalf("sandbox task err=%v code=%q", err, core.SandboxWiringErrorCode(err))
	}
}

func TestAssembleSandboxRuntimeForServer_TransportWiring(t *testing.T) {
	store, dataRoot := newCmdWiringStore(t)
	tmp := t.TempDir()
	srtWin := writeCmdDoctorExecutable(t, tmp, "srt-win.exe")
	fsHelper := writeCmdDoctorExecutable(t, tmp, "pieqi-helper.exe")
	secretDir := filepath.Join(tmp, "secret-vault")
	if err := os.MkdirAll(secretDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := cmdWiringConfig(secretDir)
	env := map[string]string{
		sandboxEnvUserSID:      cmdDoctorTestSID,
		sandboxEnvSrtWinPath:   srtWin,
		sandboxEnvFSHelperPath: fsHelper,
		sandboxEnvHolderPID:    "4242",
	}
	const hostSID = "S-1-5-21-1-2-3-1099"
	var captured core.SandboxWiringOptions
	deps := sandboxWiringDeps{
		Getenv:         mapGetenv(env),
		CurrentUserSID: func() (string, error) { return hostSID, nil },
		ACLRunner:      &sandboxFakeACLRunner{},
		DoctorProbeBuilder: func(_ context.Context, opts core.SandboxWiringOptions) ([]doctor.Probe, error) {
			captured = opts
			return cmdDoctorProbeSpecsHealthy("", nil), nil
		},
		Now: time.Now,
	}
	rt, err := assembleSandboxRuntimeForServerWithDeps(context.Background(), cfg, dataRoot, zap.NewNop(), store, fsHelper, deps)
	if err != nil || rt == nil {
		t.Fatalf("assemble rt=%v err=%v", rt, err)
	}
	defer func() { _ = rt.Close() }()
	if captured.TransportSrtWinPath != srtWin ||
		captured.TransportUserSID != hostSID ||
		captured.TransportSandboxSID != cmdDoctorTestSID ||
		captured.TransportHolderPID != 4242 {
		t.Fatalf("transport options=%+v", captured)
	}
}

func TestAssembleSandboxRuntimeForServer_HostUserSIDFailClosed(t *testing.T) {
	store, dataRoot := newCmdWiringStore(t)
	tmp := t.TempDir()
	srtWin := writeCmdDoctorExecutable(t, tmp, "srt-win.exe")
	fsHelper := writeCmdDoctorExecutable(t, tmp, "pieqi-helper.exe")
	secretDir := filepath.Join(tmp, "secret-vault")
	if err := os.MkdirAll(secretDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := cmdWiringConfig(secretDir)
	env := map[string]string{
		sandboxEnvUserSID:      cmdDoctorTestSID,
		sandboxEnvSrtWinPath:   srtWin,
		sandboxEnvFSHelperPath: fsHelper,
		sandboxEnvHolderPID:    "4242",
	}
	deps := sandboxWiringDeps{
		Getenv:         mapGetenv(env),
		CurrentUserSID: func() (string, error) { return "", os.ErrInvalid },
		ACLRunner:      &sandboxFakeACLRunner{},
		DoctorProbeBuilder: func(_ context.Context, _ core.SandboxWiringOptions) ([]doctor.Probe, error) {
			return cmdDoctorProbeSpecsHealthy("", nil), nil
		},
		Now: time.Now,
	}
	rt, err := assembleSandboxRuntimeForServerWithDeps(context.Background(), cfg, dataRoot, zap.NewNop(), store, fsHelper, deps)
	if rt != nil || core.SandboxWiringErrorCode(err) != core.SandboxWiringCodeTransportUnavailable {
		t.Fatalf("rt=%v err=%v code=%q", rt, err, core.SandboxWiringErrorCode(err))
	}
}
