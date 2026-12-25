package doctor

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
)

func statusWithRoots(roots []string) CommandResult {
	b, _ := json.Marshal(map[string]any{
		"user": map[string]any{
			"marker_user_sid": fakeSID,
			"persistent_grants": map[string]any{
				"state": "present", "roots": roots, "pending": []string{},
			},
			"profile_grant": map[string]any{"state": "none"},
			"user":          map[string]any{"exists": true, "sid": fakeSID},
		},
	})
	return CommandResult{ExitCode: 0, Stdout: string(b)}
}

// 2026-12-24：HEAD 的共享授权会话把清理复核写成「PersistentGrants.State 必须为 none」，
// 宿主机上只要已有其他持久授权（并行沙箱任务/历史残留，本机实测 75 条）每轮 doctor 都
// 误判 probe_cleanup_failed → sandbox.enabled=true 启动 fail-closed。复核只认本轮 work 根。
func TestReleaseSession_IgnoresPreexistingPersistentGrants(t *testing.T) {
	work := filepath.Join(t.TempDir(), "work")
	other := `\\?\C:\preexisting\other-root`
	runner := &fakeCmdRunner{handler: func(ctx context.Context, name string, args []string, stdin string, env []string) (CommandResult, error) {
		if len(args) == 1 && args[0] == "status" {
			return statusWithRoots([]string{other}), nil
		}
		return CommandResult{ExitCode: 0}, nil
	}}
	st := &realState{
		cfg:    RealProbeConfig{SrtWinPath: `C:\ProgramData\pqsrt\srt-win.exe`, HolderPID: 42},
		runner: runner,
		verify: &fakeTrustVerifier{},
	}
	out := Outcome{Status: StatusPass}
	s := &sharedGrantSession{dirs: probeDirs{work: work}, sid: fakeSID, refs: 1}
	st.releaseSession(s, &out)
	if out.Status != StatusPass {
		t.Fatalf("preexisting unrelated grant must not fail cleanup: %+v", out)
	}
}

func TestReleaseSession_OwnRootStillPresentFails(t *testing.T) {
	work := filepath.Join(t.TempDir(), "work")
	runner := &fakeCmdRunner{handler: func(ctx context.Context, name string, args []string, stdin string, env []string) (CommandResult, error) {
		if len(args) == 1 && args[0] == "status" {
			return statusWithRoots([]string{`\\?\` + work}), nil
		}
		return CommandResult{ExitCode: 0}, nil
	}}
	st := &realState{
		cfg:    RealProbeConfig{SrtWinPath: `C:\ProgramData\pqsrt\srt-win.exe`, HolderPID: 42},
		runner: runner,
		verify: &fakeTrustVerifier{},
	}
	out := Outcome{Status: StatusPass}
	s := &sharedGrantSession{dirs: probeDirs{work: work}, sid: fakeSID, refs: 1}
	st.releaseSession(s, &out)
	if out.Status != StatusFail || out.ReasonCode != "probe_cleanup_failed" {
		t.Fatalf("own work root still present must fail closed: %+v", out)
	}
}

// 2026-12-25：srt-win 状态被并发占用（本机 acl recover 期间）导致一次 acl grant 失败后，
// acquireSession 把失败缓存在 st.session，后续每一轮 doctor 都直接复读该错误，
// 后台刷新永久 unhealthy 直到重启。失败只能在同轮内共享，新一轮必须重试。
func TestAcquireSession_FailureNotStickyAcrossRounds(t *testing.T) {
	grants := 0
	runner := &fakeCmdRunner{handler: func(ctx context.Context, name string, args []string, stdin string, env []string) (CommandResult, error) {
		if len(args) >= 2 && args[0] == "acl" && args[1] == "grant" {
			grants++
			if grants == 1 {
				return CommandResult{ExitCode: 1, Stderr: "busy"}, nil
			}
			return CommandResult{ExitCode: 0}, nil
		}
		return CommandResult{ExitCode: 0}, nil
	}}
	st := &realState{
		cfg:    RealProbeConfig{SrtWinPath: `C:/ProgramData/pqsrt/srt-win.exe`, HolderPID: 42, TempRoot: t.TempDir()},
		runner: runner,
		verify: &fakeTrustVerifier{},
		sid:    fakeSID,
	}
	// 第一轮：grant 失败（缓存失败，同轮后到的探针复读，不重复调用 grant）。
	if _, err := st.acquireSession(context.Background()); err == nil || grants != 1 {
		t.Fatalf("first acquire err=%v grants=%d, want acl_grant_failed and 1 grant", err, grants)
	}
	if _, err := st.acquireSession(context.Background()); err == nil || grants != 1 {
		t.Fatalf("same-round reuse err=%v grants=%d, want cached failure without new grant", err, grants)
	}
	// 新一轮 ResetForRun：清除失败缓存并允许重新授权成功。
	st.resetSessionFailure()
	s, err := st.acquireSession(context.Background())
	if err != nil || s == nil {
		t.Fatalf("acquire after reset err=%v", err)
	}
	if grants != 2 {
		t.Fatalf("grants=%d, want retry on new round", grants)
	}
	if st.session != s {
		t.Fatalf("active session lost after reset")
	}
}
