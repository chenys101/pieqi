//go:build windows

package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"pieqi/internal/agent"
	"pieqi/internal/model"
	"pieqi/internal/sandbox"

	"go.uber.org/zap"
)

// M5-6 real gate（显式门）：真实 srt-win ACL/deny + 真实 SecretDenyManager + 真实 fs-helper
// 子进程（临时构建的 pieqi.exe fs-helper）+ 真实 SQLite 持久化租约 + 临时根，端到端验证。
//
// 默认 go test 不触发；仅 PIEQI_M56_REAL_GATE=1 时运行。真实 srt-win 操作仅限本 worktree
// 的 .tmp-m56-gate/，同一测试进程 PID 作为 holder/deny-holder 完成
// grant/stamp -> srt-win exec -> revoke/restore/forget，结束后校验 status 为 none 并删除临时目录。
// 不执行 install/uninstall/profile grant/acl recover，不写真实 ~/.pieqi，不触碰运行中 pieqi/3000。

const (
	m56GateEnv                 = "PIEQI_M56_REAL_GATE"
	m56GateSrtWinDefault       = `C:\ProgramData\pqsrt\srt-win.exe`
	m56GateTempDirName         = ".tmp-m56-gate"
	m56ProcessQueryLimitedInfo = 0x1000
	m56StillActive             = 259
)

type m56GateStatus struct {
	User struct {
		MarkerUserSID    string `json:"marker_user_sid"`
		PersistentGrants struct {
			State string   `json:"state"`
			Roots []string `json:"roots"`
		} `json:"persistent_grants"`
		ProfileGrant struct {
			State string `json:"state"`
		} `json:"profile_grant"`
		User struct {
			Exists bool   `json:"exists"`
			SID    string `json:"sid"`
		} `json:"user"`
	} `json:"user"`
	WFP struct {
		AllowLoopback bool `json:"allow_loopback"`
	} `json:"wfp"`
}

type m56GateACLCall struct {
	Args   []string
	Stdin  string
	Exit   int
	Stdout string
	Stderr string
	Err    string
}

// m56GateACLRunner 真实执行 srt-win CLI，同时记录命令/stdin/exit 供真机证据复核。
type m56GateACLRunner struct {
	mu    sync.Mutex
	calls []m56GateACLCall
}

func (r *m56GateACLRunner) Run(ctx context.Context, name string, args []string, stdin string, env []string) (string, string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdin = strings.NewReader(stdin)
	if len(env) > 0 {
		cmd.Env = append(cmd.Environ(), env...)
	}
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	err := cmd.Run()
	exit := -1
	if cmd.ProcessState != nil {
		exit = cmd.ProcessState.ExitCode()
	}
	call := m56GateACLCall{
		Args:   append([]string(nil), args...),
		Stdin:  stdin,
		Exit:   exit,
		Stdout: out.String(),
		Stderr: errb.String(),
	}
	if err != nil {
		call.Err = err.Error()
	}
	r.mu.Lock()
	r.calls = append(r.calls, call)
	r.mu.Unlock()
	return out.String(), errb.String(), err
}

func (r *m56GateACLRunner) snapshot() []m56GateACLCall {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]m56GateACLCall(nil), r.calls...)
}

type m56GateCmdResult struct {
	ExitCode int
	Output   string
}

func m56GateSummary(s string) string {
	one := strings.Join(strings.Fields(s), " ")
	if len(one) > 320 {
		return one[:320] + "..."
	}
	return one
}

func m56GateRunCmd(name string, args []string, stdin, dir string, timeout time.Duration) (m56GateCmdResult, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	if dir != "" {
		cmd.Dir = dir
	}
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	err := cmd.Run()
	res := m56GateCmdResult{Output: buf.String()}
	if cmd.ProcessState != nil {
		res.ExitCode = cmd.ProcessState.ExitCode()
	}
	if ctx.Err() != nil {
		return res, ctx.Err()
	}
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return res, nil
		}
		return res, err
	}
	return res, nil
}

func m56GateReadStatus(srtWin string) (m56GateStatus, error) {
	var st m56GateStatus
	res, err := m56GateRunCmd(srtWin, []string{"status"}, "", "", 20*time.Second)
	if err != nil {
		return st, err
	}
	if res.ExitCode != 0 {
		return st, fmt.Errorf("srt-win status exit=%d out=%q", res.ExitCode, m56GateSummary(res.Output))
	}
	if err := json.Unmarshal([]byte(res.Output), &st); err != nil {
		return st, fmt.Errorf("parse srt-win status: %w", err)
	}
	return st, nil
}

func m56GateStatusClean(st m56GateStatus) bool {
	return st.User.PersistentGrants.State == "none" && st.User.ProfileGrant.State == "none"
}

func m56GateProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	h, err := syscall.OpenProcess(m56ProcessQueryLimitedInfo, false, uint32(pid))
	if err != nil {
		return false
	}
	defer syscall.CloseHandle(h)
	var code uint32
	if err := syscall.GetExitCodeProcess(h, &code); err != nil {
		return false
	}
	return code == m56StillActive
}

func m56GateSandboxExec(srtWin string, holderPID int, writeRoot, cmdExe, shellCmd string) (m56GateCmdResult, error) {
	args := []string{
		"exec", "--quiet", "--allow-loopback", "--write-restricted-token",
		"--held-by", strconv.Itoa(holderPID),
		"--write-root", writeRoot,
		"--", cmdExe, "/c", shellCmd,
	}
	return m56GateRunCmd(srtWin, args, "", writeRoot, 30*time.Second)
}

func m56GateBuildHelper(t *testing.T, repoRoot, tempRoot string) string {
	t.Helper()
	distDir := filepath.Join(repoRoot, "web", "dist")
	indexPath := filepath.Join(distDir, "index.html")
	createdDist := false
	if _, err := os.Stat(indexPath); os.IsNotExist(err) {
		if err := os.MkdirAll(distDir, 0o755); err != nil {
			t.Fatalf("create web/dist placeholder dir: %v", err)
		}
		if err := os.WriteFile(indexPath, []byte("<!doctype html><html><body>placeholder</body></html>"), 0o644); err != nil {
			t.Fatalf("create web/dist placeholder: %v", err)
		}
		createdDist = true
	}
	if createdDist {
		t.Cleanup(func() {
			if err := os.RemoveAll(distDir); err != nil {
				t.Errorf("remove temporary web/dist placeholder: %v", err)
			}
		})
	}
	exe := filepath.Join(tempRoot, "pieqi-gate.exe")
	gotmp := filepath.Join(tempRoot, "gotmp")
	if err := os.MkdirAll(gotmp, 0o755); err != nil {
		t.Fatalf("create gate GOTMPDIR: %v", err)
	}
	build := exec.Command("go", "build", "-o", exe, "./cmd/pieqi")
	build.Dir = repoRoot
	env := make([]string, 0, len(os.Environ())+1)
	for _, kv := range os.Environ() {
		k := kv
		if i := strings.IndexByte(kv, '='); i >= 0 {
			k = kv[:i]
		}
		if strings.EqualFold(k, "GOTMPDIR") {
			continue
		}
		env = append(env, kv)
	}
	env = append(env, "GOTMPDIR="+gotmp)
	build.Env = env
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build temp pieqi gate helper: %v\n%s", err, out)
	}
	t.Logf("M56_GATE helper built: %s", exe)
	return exe
}

// TestM56RealGate_SrtWinFsHelperACLSecretDeny 显式门：真实 srt-win + fs-helper + ACL + SecretDeny 端到端。
func TestM56RealGate_SrtWinFsHelperACLSecretDeny(t *testing.T) {
	if os.Getenv(m56GateEnv) != "1" {
		t.Skip("set PIEQI_M56_REAL_GATE=1 to run the real srt-win/fs-helper/ACL/secret-deny gate")
	}
	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	tempRoot := filepath.Join(repoRoot, m56GateTempDirName)
	if filepath.Base(tempRoot) != m56GateTempDirName {
		t.Fatalf("gate temp root must be named %s, got %s", m56GateTempDirName, tempRoot)
	}
	if filepath.VolumeName(tempRoot)+string(filepath.Separator) == tempRoot {
		t.Fatalf("gate temp root must not be a drive root: %s", tempRoot)
	}
	if _, statErr := os.Stat(tempRoot); statErr == nil {
		t.Fatalf("refusing pre-existing gate temp root %s (remove it first)", tempRoot)
	} else if !os.IsNotExist(statErr) {
		t.Fatal(statErr)
	}
	if err := os.MkdirAll(tempRoot, 0o700); err != nil {
		t.Fatalf("create gate temp root: %v", err)
	}

	srtWin := m56GateSrtWinDefault
	work := filepath.Join(tempRoot, "work")
	home := filepath.Join(tempRoot, "home")
	outsideDir := filepath.Join(tempRoot, "outside")
	secretDir := filepath.Join(tempRoot, "secret")
	secretFile := filepath.Join(secretDir, "secret.txt")
	secretContent := "M56_SECRET_VALUE\n"
	dataRoot := filepath.Join(tempRoot, "data")
	const outsideKeepContent = "outside-keep"
	const insideContent = "from-real-pieqi-fs-helper"

	var (
		sid            string
		backend        *sandbox.SrtWinACLBackend
		runner         *m56GateACLRunner
		rt             *SandboxRuntime
		store          *TaskStore
		task           *model.Task
		principal      string
		readGranted    bool
		helperPID      int
		juncPath       string
		loggedACLCalls int
		cleanupDone    bool
	)
	logNewACLCalls := func(prefix string) {
		if runner == nil {
			return
		}
		calls := runner.snapshot()
		for i := loggedACLCalls; i < len(calls); i++ {
			c := calls[i]
			t.Logf("M56_GATE %s acl_call exit=%d args=%q stdin=%q stdout=%q stderr=%q err=%q",
				prefix, c.Exit, strings.Join(c.Args, " "), strings.TrimSpace(c.Stdin),
				m56GateSummary(c.Stdout), m56GateSummary(c.Stderr), c.Err)
		}
		if len(calls) > loggedACLCalls {
			loggedACLCalls = len(calls)
		}
	}

	cleanup := func() {
		if cleanupDone {
			return
		}
		cleanupDone = true
		if readGranted && backend != nil && sid != "" {
			if err := backend.RevokeRead(principal, home); err != nil {
				t.Errorf("M56_GATE cleanup RevokeRead(%s): %v", home, err)
			} else {
				readGranted = false
				t.Logf("M56_GATE cleanup manual read root claim revoked")
			}
		}
		if rt != nil {
			if task != nil {
				if err := rt.CleanupTask(task); err != nil {
					t.Errorf("M56_GATE cleanup rt.CleanupTask: %v", err)
				} else {
					t.Logf("M56_GATE cleanup rt.CleanupTask ok (helper close + revoke/restore/forget)")
				}
			}
			if err := rt.Close(); err != nil {
				t.Errorf("M56_GATE cleanup rt.Close: %v", err)
			}
		}
		logNewACLCalls("cleanup")
		if helperPID > 0 {
			alive := m56GateProcessAlive(helperPID)
			t.Logf("M56_GATE cleanup helper pid=%d alive_after_close=%v", helperPID, alive)
			if alive {
				t.Errorf("M56_GATE cleanup fs-helper process still alive pid=%d", helperPID)
			}
		}
		if store != nil {
			if err := store.Close(); err != nil {
				t.Errorf("M56_GATE cleanup store.Close: %v", err)
			}
			store = nil
		}
		if sid != "" {
			st, stErr := m56GateReadStatus(srtWin)
			if stErr != nil {
				t.Errorf("M56_GATE cleanup status: %v", stErr)
			} else {
				t.Logf("M56_GATE cleanup status: persistent_grants.state=%s profile_grant.state=%s roots=%v",
					st.User.PersistentGrants.State, st.User.ProfileGrant.State, st.User.PersistentGrants.Roots)
				if !m56GateStatusClean(st) {
					t.Errorf("M56_GATE cleanup status not clean: persistent=%s profile=%s",
						st.User.PersistentGrants.State, st.User.ProfileGrant.State)
					pidStr := strconv.Itoa(os.Getpid())
					fallback := [][]string{
						{"acl", "revoke", "--holder-pid", pidStr, "--sandbox-user-sid", sid, "--json"},
						{"acl", "restore", "--holder-pid", pidStr, "--sandbox-user-sid", sid, "--json"},
						{"acl", "forget", "--json", work},
					}
					for _, args := range fallback {
						res, rerr := m56GateRunCmd(srtWin, args, "", "", 30*time.Second)
						t.Logf("M56_GATE cleanup fallback args=%q exit=%d out=%q err=%v",
							strings.Join(args, " "), res.ExitCode, m56GateSummary(res.Output), rerr)
						if rerr != nil || res.ExitCode != 0 {
							t.Errorf("M56_GATE cleanup fallback failed args=%q exit=%d err=%v", strings.Join(args, " "), res.ExitCode, rerr)
						}
					}
					if st2, err2 := m56GateReadStatus(srtWin); err2 != nil {
						t.Errorf("M56_GATE cleanup re-status: %v", err2)
					} else if !m56GateStatusClean(st2) {
						t.Errorf("M56_GATE cleanup still not clean: persistent=%s profile=%s",
							st2.User.PersistentGrants.State, st2.User.ProfileGrant.State)
					} else {
						t.Logf("M56_GATE cleanup fallback status clean: persistent_grants.state=%s profile_grant.state=%s",
							st2.User.PersistentGrants.State, st2.User.ProfileGrant.State)
					}
				}
			}
		}
		if juncPath != "" {
			_ = os.Remove(juncPath)
			juncPath = ""
		}
		if err := os.RemoveAll(tempRoot); err != nil {
			t.Errorf("M56_GATE cleanup remove temp root: %v", err)
		} else if _, err := os.Stat(tempRoot); !os.IsNotExist(err) {
			t.Errorf("M56_GATE cleanup temp root still exists: %s (stat=%v)", tempRoot, err)
		} else {
			t.Logf("M56_GATE cleanup removed temp root %s", tempRoot)
		}
	}
	defer cleanup()

	if _, err := os.Stat(srtWin); err != nil {
		t.Fatalf("srt-win not present at %s: %v", srtWin, err)
	}
	st, err := m56GateReadStatus(srtWin)
	if err != nil {
		t.Fatalf("pre-run srt-win status: %v", err)
	}
	if !st.User.User.Exists {
		t.Fatal("srt-win sandbox user does not exist")
	}
	if !st.WFP.AllowLoopback {
		t.Fatal("srt-win wfp.allow_loopback is not true")
	}
	if !m56GateStatusClean(st) {
		t.Fatalf("pre-existing srt-win grant state not clean: persistent=%s profile=%s",
			st.User.PersistentGrants.State, st.User.ProfileGrant.State)
	}
	sid = strings.TrimSpace(st.User.MarkerUserSID)
	if sid == "" {
		sid = strings.TrimSpace(st.User.User.SID)
	}
	if sid == "" {
		t.Fatal("srt-win status missing sandbox user SID")
	}
	if err := sandbox.ValidateSandboxSID(sid); err != nil {
		t.Fatalf("sandbox SID %s invalid: %v", sid, err)
	}
	holderPID := os.Getpid()
	t.Logf("M56_GATE preflight: temp_root=%s holder_pid=%d sandbox_sid=%s persistent_grants.state=%s profile_grant.state=%s",
		tempRoot, holderPID, sid, st.User.PersistentGrants.State, st.User.ProfileGrant.State)

	if err := os.MkdirAll(work, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outsideDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(secretDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dataRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(secretFile, []byte(secretContent), 0o600); err != nil {
		t.Fatal(err)
	}
	outsideKeep := filepath.Join(outsideDir, "keep.txt")
	if err := os.WriteFile(outsideKeep, []byte(outsideKeepContent), 0o600); err != nil {
		t.Fatal(err)
	}

	helperExe := m56GateBuildHelper(t, repoRoot, tempRoot)

	store, err = NewTaskStore(filepath.Join(tempRoot, "store", "tasks"))
	if err != nil {
		t.Fatalf("NewTaskStore: %v", err)
	}
	task, err = store.Create(&model.Task{
		ProjectID: "p-m56", ProjectPath: work, WorktreePath: work,
		Prompt: "m56 real gate", Agent: agent.AgentClaude, SandboxMode: model.SandboxModeSandbox,
	})
	if err != nil {
		t.Fatalf("store.Create task: %v", err)
	}
	t.Logf("M56_GATE task: id=%s attempt=%d worktree=%s", task.ID, task.EffectiveAttempt(), task.WorktreePath)

	secretPolicy := func(*model.Task) ([]sandbox.DenySpec, error) {
		return []sandbox.DenySpec{{
			Path: secretFile, DenyRead: true, DenyWrite: true, Reason: "m56_real_gate",
		}}, nil
	}

	// 多硬链接 fail-closed 预检（纯规划阶段，不触碰 ACL/manager/secret 状态）。
	alias := filepath.Join(tempRoot, "secret-hardlink-alias.txt")
	if err := os.Link(secretFile, alias); err != nil {
		t.Fatalf("create hardlink alias for preflight: %v", err)
	}
	_, _, hlErr := sandbox.PlanLeaseForTask(task, sandbox.LeasePlanPolicy{SecretDenies: secretPolicy})
	if hlErr == nil || sandbox.ReasonCode(hlErr) != sandbox.ReasonHardLinkDetected {
		_ = os.Remove(alias)
		t.Fatalf("multi-hardlink secret preflight err=%v code=%q, want %s", hlErr, sandbox.ReasonCode(hlErr), sandbox.ReasonHardLinkDetected)
	}
	if err := os.Remove(alias); err != nil {
		t.Fatalf("remove hardlink alias: %v", err)
	}
	if stMid, mErr := m56GateReadStatus(srtWin); mErr != nil || !m56GateStatusClean(stMid) {
		t.Fatalf("preflight touched srt-win state: st=%+v err=%v", stMid, mErr)
	}
	t.Logf("M56_GATE preflight hardlink fail-closed: code=%s (no srt-win grants applied)", sandbox.ReasonCode(hlErr))

	runner = &m56GateACLRunner{}
	backend = sandbox.NewSrtWinACLBackend(srtWin, strconv.Itoa(holderPID), sid, runner)
	backend.DenyHolderPID = strconv.Itoa(holderPID)
	principal = sandbox.AttemptPrincipal(task.ID, task.EffectiveAttempt())

	rt, err = AssembleSandboxRuntime(context.Background(), SandboxWiringOptions{
		Enabled:          true,
		DataRoot:         dataRoot,
		Logger:           zap.NewNop(),
		LeaseRepo:        store.SandboxLeaseRepo(),
		ActiveAttempts:   ActiveSandboxAttempts(store),
		ACLBackend:       backend,
		DoctorProbes:     wiringFakeProbes(nil),
		HelperExe:        helperExe,
		HelperArgs:       []string{"fs-helper"},
		HostEnv:          append([]string(nil), os.Environ()...),
		SecretDenyPolicy: secretPolicy,
		Now:              time.Now,
	})
	if err != nil || rt == nil {
		t.Fatalf("AssembleSandboxRuntime rt=%v err=%v", rt, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Second)
	defer cancel()
	if err := rt.EnsureTaskReady(ctx, task); err != nil {
		t.Fatalf("EnsureTaskReady: %v", err)
	}
	logNewACLCalls("materialize")

	calls := runner.snapshot()
	firstStamp, firstGrant := -1, -1
	for i, c := range calls {
		if c.Exit != 0 {
			t.Fatalf("materialize acl call non-zero exit: exit=%d args=%q stdin=%q stderr=%q",
				c.Exit, strings.Join(c.Args, " "), strings.TrimSpace(c.Stdin), m56GateSummary(c.Stderr))
		}
		if len(c.Args) >= 2 && c.Args[0] == "acl" {
			switch c.Args[1] {
			case "stamp":
				if firstStamp < 0 {
					firstStamp = i
				}
			case "grant":
				if firstGrant < 0 {
					firstGrant = i
				}
			}
		}
	}
	if firstStamp < 0 || firstGrant < 0 || firstStamp > firstGrant {
		t.Fatalf("materialize order wrong: first stamp=%d first grant=%d calls=%d", firstStamp, firstGrant, len(calls))
	}
	if !rt.secrets.HasHolder(sandbox.SecretHolder(task.ID, task.EffectiveAttempt())) {
		t.Fatal("real SecretDenyManager holder not materialized")
	}
	rows, rev, err := store.SandboxLeaseRepo().ListSandboxLeases()
	if err != nil || rev == 0 || len(rows) != 3 {
		t.Fatalf("persisted sandbox leases rows=%d rev=%d err=%v", len(rows), rev, err)
	}
	for _, row := range rows {
		if row.TaskID != task.ID || row.Attempt != task.EffectiveAttempt() ||
			row.State != string(sandbox.LeaseActive) || row.Principal != principal {
			t.Fatalf("persisted lease row wrong: %+v", row)
		}
	}
	t.Logf("M56_GATE lease persisted: revision=%d rows=%d all_active=true principal=%s", rev, len(rows), principal)
	t.Logf("M56_GATE materialize order: stamp_before_grant=true first_stamp=%d first_grant=%d", firstStamp, firstGrant)

	// 读根（home）持久授权：真实 SrtWinACLBackend.GrantRead（同一 holder PID）。
	if err := backend.GrantRead(principal, home); err != nil {
		t.Fatalf("GrantRead home: %v", err)
	}
	readGranted = true
	logNewACLCalls("read_grant")

	// 真实 provider -> 真实 fs-helper 子进程（pieqi fs-helper，默认 per-Attempt 受限令牌）。
	tf, err := rt.provider.TaskFilesystemFor(task)
	if err != nil || tf == nil {
		t.Fatalf("provider TaskFilesystemFor: tf=%v err=%v", tf, err)
	}
	if !tf.IsFsHelperBacked() {
		t.Fatal("provider TaskFilesystem not fs-helper-backed")
	}
	helperPID = tf.HelperPID()
	if helperPID <= 0 || helperPID == os.Getpid() {
		t.Fatalf("real fs-helper pid=%d test_pid=%d", helperPID, os.Getpid())
	}
	t.Logf("M56_GATE fs-helper started: pid=%d fs_helper_backed=%v", helperPID, tf.IsFsHelperBacked())

	// 1) 租约内写：磁盘实际存在且内容正确。
	inside := filepath.Join(work, "inside.txt")
	canonical, err := tf.WriteFile(ctx, inside, []byte(insideContent))
	if err != nil {
		t.Fatalf("in-lease helper WriteFile: %v", err)
	}
	gotInside, err := os.ReadFile(inside)
	if err != nil || string(gotInside) != insideContent {
		t.Fatalf("in-lease file content=%q err=%v, want %q", string(gotInside), err, insideContent)
	}
	t.Logf("M56_GATE in_lease_write ok: path=%s canonical=%s content=%q", inside, canonical, string(gotInside))

	// 2) 租约外写/删除/rename/路径穿越/junction 全部拒绝且无落盘。
	outsideNew := filepath.Join(outsideDir, "new.txt")
	if _, err := tf.WriteFile(ctx, outsideKeep, []byte("hacked")); !sandbox.IsFsRejectionCode(err, sandbox.FsCodeOutOfLease) {
		t.Fatalf("outside overwrite err=%v code=%q, want %s", err, sandbox.FsRejectionCode(err), sandbox.FsCodeOutOfLease)
	}
	if got, _ := os.ReadFile(outsideKeep); string(got) != outsideKeepContent {
		t.Fatalf("outside keep modified: %q", string(got))
	}
	if _, err := tf.WriteFile(ctx, outsideNew, []byte("x")); !sandbox.IsFsRejectionCode(err, sandbox.FsCodeOutOfLease) {
		t.Fatalf("outside new write err=%v code=%q, want %s", err, sandbox.FsRejectionCode(err), sandbox.FsCodeOutOfLease)
	}
	if _, statErr := os.Stat(outsideNew); !os.IsNotExist(statErr) {
		t.Fatalf("outside new file created: %v", statErr)
	}
	if err := tf.Delete(ctx, outsideKeep); !sandbox.IsFsRejectionCode(err, sandbox.FsCodeOutOfLease) {
		t.Fatalf("outside delete err=%v code=%q, want %s", err, sandbox.FsRejectionCode(err), sandbox.FsCodeOutOfLease)
	}
	if got, _ := os.ReadFile(outsideKeep); string(got) != outsideKeepContent {
		t.Fatalf("outside keep changed/deleted: %q", string(got))
	}
	sep := string(filepath.Separator)
	traversal := work + sep + ".." + sep + "outside" + sep + "traversed.txt"
	if _, err := tf.WriteFile(ctx, traversal, []byte("x")); !sandbox.IsFsRejectionCode(err, sandbox.ReasonPathTraversal) {
		t.Fatalf("path traversal write err=%v code=%q, want %s", err, sandbox.FsRejectionCode(err), sandbox.ReasonPathTraversal)
	}
	if _, statErr := os.Stat(filepath.Join(outsideDir, "traversed.txt")); !os.IsNotExist(statErr) {
		t.Fatalf("traversal file created: %v", statErr)
	}
	renameSrc := filepath.Join(work, "rename-src.txt")
	if _, err := tf.WriteFile(ctx, renameSrc, []byte("rename-me")); err != nil {
		t.Fatalf("prepare rename src: %v", err)
	}
	outsideRenamed := filepath.Join(outsideDir, "renamed.txt")
	if err := tf.Rename(ctx, renameSrc, outsideRenamed); !sandbox.IsFsRejectionCode(err, sandbox.FsCodeOutOfLease) {
		t.Fatalf("rename outside err=%v code=%q, want %s", err, sandbox.FsRejectionCode(err), sandbox.FsCodeOutOfLease)
	}
	if got, _ := os.ReadFile(renameSrc); string(got) != "rename-me" {
		t.Fatalf("rename source changed/deleted: %q", string(got))
	}
	if _, statErr := os.Stat(outsideRenamed); !os.IsNotExist(statErr) {
		t.Fatalf("outside rename target created: %v", statErr)
	}
	t.Logf("M56_GATE out_of_lease rejected: write/delete/rename/path_traversal all denied with no disk side effects")

	junc := filepath.Join(work, "junc-outside")
	mklink := exec.Command("cmd", "/c", "mklink", "/J", junc, outsideDir)
	if out, lerr := mklink.CombinedOutput(); lerr != nil {
		t.Logf("M56_GATE junction check skipped (mklink unavailable): err=%v out=%q", lerr, m56GateSummary(string(out)))
	} else {
		juncPath = junc
		viaJunc := filepath.Join(junc, "via-junction.txt")
		_, jerr := tf.WriteFile(ctx, viaJunc, []byte("x"))
		jcode := sandbox.FsRejectionCode(jerr)
		if jerr == nil || (jcode != sandbox.ReasonUnauthorizedReparse && jcode != sandbox.FsCodeOutOfLease) {
			t.Fatalf("junction outside write err=%v code=%q, want %s/%s", jerr, jcode, sandbox.ReasonUnauthorizedReparse, sandbox.FsCodeOutOfLease)
		}
		if _, statErr := os.Stat(filepath.Join(outsideDir, "via-junction.txt")); !os.IsNotExist(statErr) {
			t.Fatalf("junction outside file created: %v", statErr)
		}
		t.Logf("M56_GATE junction outside write rejected: code=%s no_disk_write=true", jcode)
	}

	// 3) 显式 secret deny-read：宿主可读；真实沙箱读被拒；fs-helper 宿主写路径不绕过 deny。
	if got, err := os.ReadFile(secretFile); err != nil || string(got) != secretContent {
		t.Fatalf("host secret read failed: content=%q err=%v", string(got), err)
	}
	systemRoot := strings.TrimSpace(os.Getenv("SystemRoot"))
	if systemRoot == "" {
		systemRoot = `C:\Windows`
	}
	cmdExe := filepath.Join(systemRoot, "System32", "cmd.exe")

	if res, err := m56GateSandboxExec(srtWin, holderPID, work, cmdExe, fmt.Sprintf("type \"%s\"", inside)); err != nil || res.ExitCode != 0 || !strings.Contains(res.Output, insideContent) {
		t.Fatalf("sandbox positive read control failed: exit=%d out=%q err=%v", res.ExitCode, m56GateSummary(res.Output), err)
	} else {
		t.Logf("M56_GATE sandbox positive read ok: exit=%d out=%q", res.ExitCode, m56GateSummary(res.Output))
	}
	homeReadme := filepath.Join(home, "readme.txt")
	if err := os.WriteFile(homeReadme, []byte("home-read-allowed"), 0o600); err != nil {
		t.Fatal(err)
	}
	if res, err := m56GateSandboxExec(srtWin, holderPID, work, cmdExe, fmt.Sprintf("type \"%s\"", homeReadme)); err != nil || res.ExitCode != 0 || !strings.Contains(res.Output, "home-read-allowed") {
		t.Fatalf("sandbox read root read failed: exit=%d out=%q err=%v", res.ExitCode, m56GateSummary(res.Output), err)
	} else {
		t.Logf("M56_GATE sandbox read root ok: exit=%d out=%q", res.ExitCode, m56GateSummary(res.Output))
	}

	secretReadRes, err := m56GateSandboxExec(srtWin, holderPID, work, cmdExe, fmt.Sprintf("type \"%s\"", secretFile))
	if err != nil {
		t.Fatalf("sandbox secret read probe: %v", err)
	}
	if secretReadRes.ExitCode == 0 || strings.Contains(secretReadRes.Output, "M56_SECRET_VALUE") {
		t.Fatalf("sandbox secret read was not denied: exit=%d out=%q", secretReadRes.ExitCode, m56GateSummary(secretReadRes.Output))
	}
	t.Logf("M56_GATE sandbox secret read denied: exit=%d out=%q", secretReadRes.ExitCode, m56GateSummary(secretReadRes.Output))

	if err := rt.secrets.CheckPath(secretFile, sandbox.OperationRead); sandbox.ReasonCode(err) != sandbox.ReasonSecretDenied {
		t.Fatalf("SecretDenyManager CheckPath read code=%q err=%v", sandbox.ReasonCode(err), err)
	}
	if err := rt.secrets.CheckPath(secretFile, sandbox.OperationWrite); sandbox.ReasonCode(err) != sandbox.ReasonSecretDenied {
		t.Fatalf("SecretDenyManager CheckPath write code=%q err=%v", sandbox.ReasonCode(err), err)
	}

	if _, err := tf.WriteFile(ctx, secretFile, []byte("overwritten-by-helper")); !sandbox.IsFsRejectionCode(err, sandbox.ReasonSecretDenied) {
		t.Fatalf("fs-helper secret overwrite err=%v code=%q, want %s", err, sandbox.FsRejectionCode(err), sandbox.ReasonSecretDenied)
	}
	if got, _ := os.ReadFile(secretFile); string(got) != secretContent {
		t.Fatalf("secret overwritten via fs-helper: %q", string(got))
	}
	if err := tf.Delete(ctx, secretFile); !sandbox.IsFsRejectionCode(err, sandbox.ReasonSecretDenied) {
		t.Fatalf("fs-helper secret delete err=%v code=%q, want %s", err, sandbox.FsRejectionCode(err), sandbox.ReasonSecretDenied)
	}
	if got, _ := os.ReadFile(secretFile); string(got) != secretContent {
		t.Fatalf("secret deleted/modified via fs-helper: %q", string(got))
	}
	secretRenamed := filepath.Join(work, "secret-renamed.txt")
	if err := tf.Rename(ctx, secretFile, secretRenamed); !sandbox.IsFsRejectionCode(err, sandbox.ReasonSecretDenied) {
		t.Fatalf("fs-helper secret rename err=%v code=%q, want %s", err, sandbox.FsRejectionCode(err), sandbox.ReasonSecretDenied)
	}
	if got, _ := os.ReadFile(secretFile); string(got) != secretContent {
		t.Fatalf("secret moved via fs-helper: %q", string(got))
	}
	if _, statErr := os.Stat(secretRenamed); !os.IsNotExist(statErr) {
		t.Fatalf("secret rename target created: %v", statErr)
	}
	t.Logf("M56_GATE secret deny host write path: overwrite/delete/rename rejected code=%s content_unchanged=true",
		sandbox.ReasonSecretDenied)

	// 4) 失败 fail-closed：helper 缺失 / 错误 lease / 同进程非 helper 服务不降级。
	missingProvider := NewSandboxFSProvider(ctx, SandboxFSProviderConfig{
		HelperExe:  filepath.Join(tempRoot, "missing-fs-helper.exe"),
		HelperArgs: []string{"fs-helper"},
		HostEnv:    append([]string(nil), os.Environ()...),
		PlanFor:    rt.PlanForTask,
	})
	if _, merr := missingProvider.TaskFilesystemFor(task); merr == nil {
		missingProvider.Close()
		t.Fatal("missing helper provider did not fail closed")
	} else if missingProvider.ForTask(task) != nil {
		missingProvider.Close()
		t.Fatal("missing helper provider returned non-nil TaskFilesystem")
	} else {
		t.Logf("M56_GATE missing helper fail-closed: err=%q", merr.Error())
		missingProvider.Close()
	}
	plan, err := rt.PlanForTask(task)
	if err != nil {
		t.Fatalf("rt.PlanForTask: %v", err)
	}
	sameProcess := sandbox.NewTaskFilesystem(sandbox.TaskFilesystemOptions{
		Service: sandbox.NewFilesystemService(), Plan: plan,
		TaskID: task.ID, Attempt: task.EffectiveAttempt(),
	})
	if got := sandboxTaskFilesystem(func(*model.Task) *sandbox.TaskFilesystem { return sameProcess }, task); got != nil {
		t.Fatal("same-process FilesystemService must be rejected in sandbox mode (no fallback)")
	}
	t.Logf("M56_GATE same-process fallback rejected by sandboxTaskFilesystem")

	func() {
		wrongSvc, werr := sandbox.StartFsHelperService(ctx, helperExe, []string{"fs-helper"},
			sandbox.FsHelperProcessOptions{HostEnv: append([]string(nil), os.Environ()...)}, 15*time.Second)
		if werr != nil || wrongSvc == nil {
			t.Fatalf("start helper for wrong-lease probe: svc=%v err=%v", wrongSvc, werr)
		}
		wrongPID := wrongSvc.PID()
		defer func() {
			if cerr := wrongSvc.Close(); cerr != nil {
				t.Errorf("wrong-lease helper Close: %v", cerr)
			}
		}()
		if wrongPID <= 0 {
			t.Fatalf("wrong-lease helper pid=%d", wrongPID)
		}
		t.Logf("M56_GATE wrong-lease probe helper pid=%d", wrongPID)
		wrongTarget := filepath.Join(work, "wrong-lease.txt")
		reqWrongLease := sandbox.ValidateWriteRequest{
			Plan: plan, LeaseID: "lease-not-in-plan-m56", Operation: sandbox.OperationWrite,
			RequestedPath: wrongTarget, TaskID: task.ID, Attempt: task.EffectiveAttempt(),
			Principal: principal,
		}
		if _, rej := wrongSvc.PutFile(ctx, reqWrongLease, []byte("x")); rej == nil {
			t.Fatal("wrong lease id accepted by real fs-helper")
		} else if rej.Code != sandbox.FsCodeLeaseNotFound && rej.Code != sandbox.FsCodeOutOfLease {
			t.Fatalf("wrong lease code=%q detail=%q", rej.Code, rej.Detail)
		} else {
			t.Logf("M56_GATE wrong lease rejected: code=%s", rej.Code)
		}
		if _, statErr := os.Stat(wrongTarget); !os.IsNotExist(statErr) {
			t.Fatalf("wrong-lease target written: %v", statErr)
		}
		wrongTaskTarget := filepath.Join(work, "wrong-task.txt")
		reqWrongTask := reqWrongLease
		reqWrongTask.LeaseID = plan.Grants[0].LeaseID
		reqWrongTask.TaskID = "t-other-m56"
		reqWrongTask.Principal = sandbox.AttemptPrincipal("t-other-m56", 1)
		reqWrongTask.RequestedPath = wrongTaskTarget
		if _, rej := wrongSvc.PutFile(ctx, reqWrongTask, []byte("x")); !sandbox.IsFsRejectionCode(rej, sandbox.FsCodeOutOfLease) {
			t.Fatalf("wrong task identity on valid lease rej=%+v", rej)
		} else {
			t.Logf("M56_GATE wrong task identity rejected: code=%s", rej.Code)
		}
		if _, statErr := os.Stat(wrongTaskTarget); !os.IsNotExist(statErr) {
			t.Fatalf("wrong-task target written: %v", statErr)
		}
	}()

	t.Logf("M56_GATE all assertions passed; running cleanup")
	cleanup()
}
