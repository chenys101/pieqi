//go:build windows

package core

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"pieqi/internal/agent"
	"pieqi/internal/config"
	"pieqi/internal/model"
	"pieqi/internal/sandbox"

	"github.com/chenys101/pieqi/sandboxd/contract"
	"github.com/chenys101/pieqi/sandboxd/controlpipe"
	"github.com/chenys101/pieqi/sandboxd/controlpipe/doctoradapter"
	"github.com/chenys101/pieqi/sandboxd/daemon"
	"github.com/chenys101/pieqi/sandboxd/doctor"
	"github.com/chenys101/pieqi/sandboxd/lifecycle"
	"github.com/chenys101/pieqi/sandboxd/version"
	"go.uber.org/zap"
)

// M5-6 生产 enabled=true 装配真实启动门（显式门）：
//   - 真实 AssembleSandboxRuntime 生产装配路径（无同进程 fake provider/探针注入）；
//   - 真实 srt-win ACL/deny（同一测试进程 PID 作 holder/deny-holder）；
//   - 真实 SecretDenyPolicy（BuildSandboxSecretDenyPolicy：temp dataRoot 基线 + 显式条目）；
//   - 真实 PersistentLeaseManager + 真实 SQLite TaskStore + 真实 AuditStore；
//   - 真实 fs-helper 子进程（临时构建 pieqi-gate.exe fs-helper）；
//   - 真实前台 sandboxd daemon（in-process：临时 state dir + 显式 consent + 唯一临时 pipe +
//     注入内存 doctor 报告的 selftest provider）；
//   - 真实 doctor 10 项探针（EnsureFreshForStartup 强制活探，非 fake/非缓存）。
//
// 默认 go test 不触发；仅 PIEQI_M56_PROD_REAL_GATE=1 时运行。真实 srt-win 操作仅限本
// worktree 的 .tmp-prod-real-gate/，结束校验 persistent_grants.state=none /
// profile_grant.state=none 并删除临时目录。不安装/不启停系统服务、不改注册表/计划任务、
// 不写真实 ~/.pieqi、不访问运行中 pieqi/3000、不构建/覆盖运行二进制。

const (
	m56ProdGateEnv         = "PIEQI_M56_PROD_REAL_GATE"
	m56ProdGateTempDirName = ".tmp-prod-real-gate"
)

func m56ProdGateUniquePipe(t *testing.T) string {
	t.Helper()
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		t.Fatalf("rand.Read: %v", err)
	}
	return controlpipe.PipePrefix + "pieqi-sandboxd-prod-real-gate-" + hex.EncodeToString(b[:])
}

type m56ProdGatePipeClient struct {
	t  *testing.T
	st controlpipe.Stream
}

func m56ProdGateDialPipe(t *testing.T, pipeName string) *m56ProdGatePipeClient {
	t.Helper()
	st, err := controlpipe.Dial(pipeName, 2*time.Second)
	if err != nil {
		t.Fatalf("controlpipe.Dial: %v", err)
	}
	return &m56ProdGatePipeClient{t: t, st: st}
}

func (c *m56ProdGatePipeClient) close() {
	if c != nil && c.st != nil {
		_ = c.st.Close()
	}
}

func (c *m56ProdGatePipeClient) send(kind contract.MessageKind, reqID string, payload any) {
	c.t.Helper()
	msg, err := contract.NewMessage(kind, reqID, payload)
	if err != nil {
		c.t.Fatalf("contract.NewMessage(%s): %v", kind, err)
	}
	_ = c.st.SetWriteDeadline(time.Now().Add(2 * time.Second))
	if err := contract.WriteMessage(c.st, msg); err != nil {
		c.t.Fatalf("contract.WriteMessage(%s): %v", kind, err)
	}
}

func (c *m56ProdGatePipeClient) read() contract.Message {
	c.t.Helper()
	_ = c.st.SetReadDeadline(time.Now().Add(2 * time.Second))
	msg, err := contract.ReadMessage(c.st)
	if err != nil {
		c.t.Fatalf("contract.ReadMessage: %v", err)
	}
	return msg
}

func (c *m56ProdGatePipeClient) hello(reqID string) contract.HelloResponse {
	c.t.Helper()
	c.send(contract.KindHello, reqID, contract.HelloRequest{
		RequestID:     reqID,
		Versions:      contract.VersionRange{Min: 1, Max: 1},
		ClientVersion: "m56-prod-real-gate",
	})
	msg := c.read()
	if msg.Kind != contract.KindHelloResult {
		c.t.Fatalf("hello result kind = %q", msg.Kind)
	}
	if msg.Error != nil {
		c.t.Fatalf("hello top-level error = %+v", msg.Error)
	}
	var resp contract.HelloResponse
	if err := contract.DecodeStrictJSON(msg.Payload, &resp); err != nil {
		c.t.Fatalf("decode hello response: %v", err)
	}
	if !resp.OK {
		c.t.Fatalf("hello failed: %+v", resp)
	}
	return resp
}

func (c *m56ProdGatePipeClient) selftest(reqID string, timeoutMS int) contract.SelfTestResponse {
	c.t.Helper()
	c.send(contract.KindSelfTest, reqID, contract.SelfTestRequest{RequestID: reqID, TimeoutMS: timeoutMS})
	msg := c.read()
	if msg.Kind != contract.KindSelfTestResult {
		c.t.Fatalf("selftest result kind = %q", msg.Kind)
	}
	if msg.Error != nil {
		c.t.Fatalf("selftest top-level error = %+v", msg.Error)
	}
	var resp contract.SelfTestResponse
	if err := contract.DecodeStrictJSON(msg.Payload, &resp); err != nil {
		c.t.Fatalf("decode selftest response: %v", err)
	}
	return resp
}

func m56ProdGateStartDaemon(t *testing.T, tempRoot, sid, pipeName string) (d *daemon.Daemon, stateDir string, cancel context.CancelFunc, done <-chan error) {
	t.Helper()
	stateDir = filepath.Join(tempRoot, "daemon-state")
	user, err := (lifecycle.OSProbe{}).CurrentUser()
	if err != nil {
		t.Fatalf("lifecycle CurrentUser: %v", err)
	}
	store, err := lifecycle.NewStore(stateDir)
	if err != nil {
		t.Fatalf("lifecycle.NewStore: %v", err)
	}
	now := time.Now()
	if err := store.Save(lifecycle.PersistedState{
		State:            lifecycle.StateInstalled,
		InstalledVersion: version.Version,
		ContractVersion:  version.ContractVersion(),
		UpdatedAt:        now,
		Consent:          &lifecycle.ConsentRecord{Version: lifecycle.ConsentVersion, User: user, GrantedAt: now},
	}); err != nil {
		t.Fatalf("lifecycle Store.Save: %v", err)
	}
	checkedAt := now.UTC()
	inMemoryReport := doctor.Report{
		ReportID:        "prod-real-gate-inmemory",
		DoctorVersion:   doctor.DoctorVersion,
		ContractVersion: contract.ContractVersion,
		Backend:         "prod-real-gate-inmemory",
		StartedAt:       checkedAt,
		CheckedAt:       checkedAt,
		DurationMS:      1,
		Health:          doctor.HealthHealthy,
		Summary:         doctor.Summary{Total: 1, Passed: 1, RequiredTotal: 1},
		Checks: []doctor.CheckResult{{
			Name:       "daemon.selftest",
			Category:   doctor.CategoryControlPlane,
			Kind:       doctor.KindPositive,
			Required:   true,
			Capability: contract.FeatureLoopbackNamedPipe,
			Status:     doctor.StatusPass,
			Evidence:   "in-memory doctor report for foreground sandboxd selftest",
			CheckedAt:  checkedAt,
		}},
	}
	d, err = daemon.New(daemon.Config{
		StateDir:        stateDir,
		PipeName:        pipeName,
		Security:        controlpipe.SecurityConfig{SandboxSIDs: []string{sid}},
		SelfTestTimeout: 2 * time.Second,
		DoctorRunner: doctoradapter.DoctorRunnerFunc(func(context.Context) (doctor.Report, error) {
			return inMemoryReport, nil
		}),
	})
	if err != nil {
		t.Fatalf("daemon.New: %v", err)
	}
	var runCtx context.Context
	runCtx, cancel = context.WithCancel(context.Background())
	doneCh := make(chan error, 1)
	go func() { doneCh <- d.Run(runCtx) }()
	deadline := time.Now().Add(5 * time.Second)
	for {
		st, derr := controlpipe.Dial(pipeName, 80*time.Millisecond)
		if derr == nil {
			_ = st.Close()
			break
		}
		select {
		case runErr := <-doneCh:
			cancel()
			t.Fatalf("sandboxd daemon Run returned before pipe ready: %v", runErr)
		default:
		}
		if time.Now().After(deadline) {
			cancel()
			t.Fatalf("sandboxd daemon pipe never became dialable: %v", derr)
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Logf("M56_PROD_GATE daemon started: pipe=%s state_dir_isolated=true consent=explicit", pipeName)
	return d, stateDir, cancel, doneCh
}

// TestM56ProdRealGate_ProductionEnabledRealStartup 显式门：生产 enabled=true 装配真实启动 +
// 前台 sandboxd daemon/controlpipe + 真实 doctor 10 项探针 + 真实租约/secret deny 绑定链路。
func TestM56ProdRealGate_ProductionEnabledRealStartup(t *testing.T) {
	if os.Getenv(m56ProdGateEnv) != "1" {
		t.Skip("set PIEQI_M56_PROD_REAL_GATE=1 to run the production enabled=true real startup gate")
	}
	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	tempRoot := filepath.Join(repoRoot, m56ProdGateTempDirName)
	if filepath.Base(tempRoot) != m56ProdGateTempDirName {
		t.Fatalf("gate temp root must be named %s, got %s", m56ProdGateTempDirName, tempRoot)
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
	homeDir := filepath.Join(tempRoot, "home")
	outsideDir := filepath.Join(tempRoot, "outside")
	secretDir := filepath.Join(tempRoot, "secret")
	secretFile := filepath.Join(secretDir, "secret.txt")
	secretContent := "M56_PROD_GATE_SECRET_VALUE\n"
	dataRoot := filepath.Join(tempRoot, "data")
	const outsideKeepContent = "outside-keep"
	const insideContent = "from-real-prod-gate-fs-helper"

	var (
		sid            string
		backend        *sandbox.SrtWinACLBackend
		runner         *m56GateACLRunner
		rt             *SandboxRuntime
		store          *TaskStore
		task           *model.Task
		principal      string
		helperPID      int
		loggedACLCalls int
		daemonInst     *daemon.Daemon
		daemonStateDir string
		daemonCancel   context.CancelFunc
		daemonDone     <-chan error
		daemonStarted  bool
		daemonStopped  bool
		taskCleaned    bool
		runtimeClosed  bool
		storeClosed    bool
		cleanupDone    bool
		pipeName       string
		holderPID      = os.Getpid()
	)

	logNewACLCalls := func(prefix string) {
		if runner == nil {
			return
		}
		calls := runner.snapshot()
		for i := loggedACLCalls; i < len(calls); i++ {
			c := calls[i]
			t.Logf("M56_PROD_GATE %s acl_call exit=%d args=%q stdin=%q stdout=%q stderr=%q err=%q",
				prefix, c.Exit, strings.Join(c.Args, " "), strings.TrimSpace(c.Stdin),
				m56GateSummary(c.Stdout), m56GateSummary(c.Stderr), c.Err)
		}
		if len(calls) > loggedACLCalls {
			loggedACLCalls = len(calls)
		}
	}

	stopDaemon := func() {
		if daemonStopped {
			return
		}
		daemonStopped = true
		if daemonCancel != nil {
			daemonCancel()
		}
		if daemonDone != nil {
			select {
			case derr := <-daemonDone:
				if derr != nil {
					t.Errorf("M56_PROD_GATE daemon Run error on cancel: %v", derr)
				}
			case <-time.After(5 * time.Second):
				t.Errorf("M56_PROD_GATE daemon did not return after ctx cancel")
			}
		}
		if daemonInst != nil {
			if derr := daemonInst.Stop(); derr != nil {
				t.Errorf("M56_PROD_GATE daemon Stop: %v", derr)
			}
		}
		if daemonStarted && pipeName != "" {
			st, dialErr := controlpipe.Dial(pipeName, 150*time.Millisecond)
			if dialErr == nil {
				_ = st.Close()
				t.Errorf("M56_PROD_GATE daemon pipe still connectable after stop")
			}
			if _, err := os.Stat(filepath.Join(daemonStateDir, "lifecycle.lock")); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("M56_PROD_GATE daemon lifecycle lock not released: %v", err)
			}
			t.Logf("M56_PROD_GATE daemon stopped: pipe_closed=true lifecycle_lock_released=true")
		}
		daemonStarted = false
	}

	cleanup := func() {
		if cleanupDone {
			return
		}
		cleanupDone = true
		if rt != nil && task != nil && !taskCleaned {
			if cerr := rt.CleanupTask(task); cerr != nil {
				t.Errorf("M56_PROD_GATE cleanup rt.CleanupTask: %v", cerr)
			} else {
				taskCleaned = true
				t.Logf("M56_PROD_GATE cleanup rt.CleanupTask ok")
			}
		}
		logNewACLCalls("cleanup")
		if rt != nil && !runtimeClosed {
			if cerr := rt.Close(); cerr != nil {
				t.Errorf("M56_PROD_GATE cleanup rt.Close: %v", cerr)
			}
			runtimeClosed = true
		}
		if helperPID > 0 {
			alive := m56GateProcessAlive(helperPID)
			t.Logf("M56_PROD_GATE cleanup helper pid=%d alive_after_close=%v", helperPID, alive)
			if alive {
				t.Errorf("M56_PROD_GATE cleanup fs-helper process still alive pid=%d", helperPID)
			}
		}
		stopDaemon()
		if store != nil && !storeClosed {
			if cerr := store.Close(); cerr != nil {
				t.Errorf("M56_PROD_GATE cleanup store.Close: %v", cerr)
			}
			storeClosed = true
		}
		if sid != "" && srtWin != "" {
			st, stErr := m56GateReadStatus(srtWin)
			if stErr != nil {
				t.Errorf("M56_PROD_GATE cleanup status: %v", stErr)
			} else {
				t.Logf("M56_PROD_GATE cleanup status: persistent_grants.state=%s profile_grant.state=%s roots=%v",
					st.User.PersistentGrants.State, st.User.ProfileGrant.State, st.User.PersistentGrants.Roots)
				if !m56GateStatusClean(st) {
					t.Errorf("M56_PROD_GATE cleanup status not clean: persistent=%s profile=%s",
						st.User.PersistentGrants.State, st.User.ProfileGrant.State)
					pidStr := strconv.Itoa(holderPID)
					fallback := [][]string{
						{"acl", "revoke", "--holder-pid", pidStr, "--sandbox-user-sid", sid, "--json"},
					}
					if strings.TrimSpace(work) != "" {
						fallback = append(fallback, []string{"acl", "forget", "--json", work})
					}
					fallback = append(fallback, []string{"acl", "restore", "--holder-pid", pidStr, "--sandbox-user-sid", sid, "--json"})
					for _, args := range fallback {
						res, rerr := m56GateRunCmd(srtWin, args, "", "", 30*time.Second)
						t.Logf("M56_PROD_GATE cleanup fallback args=%q exit=%d out=%q err=%v",
							strings.Join(args, " "), res.ExitCode, m56GateSummary(res.Output), rerr)
						if rerr != nil || res.ExitCode != 0 {
							t.Errorf("M56_PROD_GATE cleanup fallback failed args=%q exit=%d err=%v",
								strings.Join(args, " "), res.ExitCode, rerr)
						}
					}
					if st2, err2 := m56GateReadStatus(srtWin); err2 != nil {
						t.Errorf("M56_PROD_GATE cleanup re-status: %v", err2)
					} else if !m56GateStatusClean(st2) {
						t.Errorf("M56_PROD_GATE cleanup still not clean: persistent=%s profile=%s",
							st2.User.PersistentGrants.State, st2.User.ProfileGrant.State)
					} else {
						t.Logf("M56_PROD_GATE cleanup fallback status clean: persistent_grants.state=%s profile_grant.state=%s",
							st2.User.PersistentGrants.State, st2.User.ProfileGrant.State)
					}
				}
			}
		}
		if err := os.RemoveAll(tempRoot); err != nil {
			t.Errorf("M56_PROD_GATE cleanup remove temp root: %v", err)
		} else if _, err := os.Stat(tempRoot); !os.IsNotExist(err) {
			t.Errorf("M56_PROD_GATE cleanup temp root still exists: %s (stat=%v)", tempRoot, err)
		} else {
			t.Logf("M56_PROD_GATE cleanup removed temp root %s", tempRoot)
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
	t.Logf("M56_PROD_GATE preflight: temp_root=%s holder_pid=%d sandbox_sid=%s persistent_grants.state=%s profile_grant.state=%s",
		tempRoot, holderPID, sid, st.User.PersistentGrants.State, st.User.ProfileGrant.State)

	for _, dir := range []string{work, homeDir, outsideDir, secretDir, dataRoot} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
	}
	if err := os.WriteFile(secretFile, []byte(secretContent), 0o600); err != nil {
		t.Fatal(err)
	}
	outsideKeep := filepath.Join(outsideDir, "keep.txt")
	if err := os.WriteFile(outsideKeep, []byte(outsideKeepContent), 0o600); err != nil {
		t.Fatal(err)
	}
	// temp dataRoot 宿主私有基线文件（真实 SecretDenyPolicy 基线会合并这些路径）。
	baselineFiles := []string{
		filepath.Join(dataRoot, "config.yaml"),
		filepath.Join(dataRoot, "feishu_binding.json"),
		filepath.Join(dataRoot, "lark_credentials.json"),
		filepath.Join(dataRoot, "cloudflared_token"),
	}
	for _, p := range baselineFiles {
		if err := os.WriteFile(p, []byte("prod-real-gate-baseline\n"), 0o600); err != nil {
			t.Fatalf("write baseline file: %v", err)
		}
	}
	if err := os.MkdirAll(filepath.Join(dataRoot, "secrets"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataRoot, "secrets", "host_credential.json"), []byte(`{"placeholder":"prod-real-gate"}`+"\n"), 0o600); err != nil {
		t.Fatalf("write baseline host credential placeholder: %v", err)
	}

	helperExe := m56GateBuildHelper(t, repoRoot, tempRoot)
	t.Logf("M56_PROD_GATE helper built: %s", helperExe)

	pipeName = m56ProdGateUniquePipe(t)
	daemonInst, daemonStateDir, daemonCancel, daemonDone = m56ProdGateStartDaemon(t, tempRoot, sid, pipeName)
	daemonStarted = true

	// 真实 daemon 控制面 hello + selftest（注入内存 doctor 报告；非真实探针）。
	client := m56ProdGateDialPipe(t, pipeName)
	client.hello("prod-gate-hello")
	selftestResp := client.selftest("prod-gate-selftest", 1000)
	client.close()
	if !selftestResp.OK {
		t.Fatalf("daemon selftest failed: %+v", selftestResp)
	}
	if werr := contract.ValidateSelfTestResponse(selftestResp); werr != nil {
		t.Fatalf("daemon selftest response invalid: %+v", werr)
	}
	if selftestResp.ReportVersion != doctor.DoctorVersion || selftestResp.Backend != "prod-real-gate-inmemory" {
		t.Fatalf("daemon selftest metadata: version=%q backend=%q", selftestResp.ReportVersion, selftestResp.Backend)
	}
	if selftestResp.Summary == nil || selftestResp.Summary.Total != 1 || selftestResp.Summary.Passed != 1 ||
		selftestResp.Summary.RequiredFailed != 0 {
		t.Fatalf("daemon selftest summary: %+v", selftestResp.Summary)
	}
	if len(selftestResp.Items) != 1 || selftestResp.Items[0].Name != "daemon.selftest" ||
		selftestResp.Items[0].Status != contract.SelfTestPass {
		t.Fatalf("daemon selftest items: %+v", selftestResp.Items)
	}
	t.Logf("M56_PROD_GATE daemon hello+selftest ok: backend=%s items=%d summary=%d/%d",
		selftestResp.Backend, len(selftestResp.Items), selftestResp.Summary.Passed, selftestResp.Summary.Total)

	store, err = NewTaskStore(filepath.Join(dataRoot, "tasks"))
	if err != nil {
		t.Fatalf("NewTaskStore: %v", err)
	}
	task, err = store.Create(&model.Task{
		ProjectID: "p-prod-gate", ProjectPath: work, WorktreePath: work,
		Prompt: "m56 prod real gate", Agent: agent.AgentClaude, SandboxMode: model.SandboxModeSandbox,
	})
	if err != nil {
		t.Fatalf("store.Create task: %v", err)
	}
	t.Logf("M56_PROD_GATE task: id=%s attempt=%d worktree=%s", task.ID, task.EffectiveAttempt(), task.WorktreePath)

	cfg := &config.Config{}
	cfg.Sandbox.Enabled = true
	cfg.Sandbox.ControlPlanePipeName = pipeName
	cfg.Sandbox.SecretDeny = []config.SandboxSecretDenySpec{{
		Path: secretFile, DenyRead: true, DenyWrite: true, Reason: "prod_real_gate",
	}}
	secretPolicy, err := BuildSandboxSecretDenyPolicy(cfg, dataRoot)
	if err != nil {
		t.Fatalf("BuildSandboxSecretDenyPolicy: %v", err)
	}
	policySpecs, err := secretPolicy(task)
	if err != nil {
		t.Fatalf("secretPolicy(task): %v", err)
	}
	t.Logf("M56_PROD_GATE secret policy specs: count=%d (temp baseline + explicit)", len(policySpecs))

	runner = &m56GateACLRunner{}
	backend = sandbox.NewSrtWinACLBackend(srtWin, strconv.Itoa(holderPID), sid, runner)
	backend.DenyHolderPID = strconv.Itoa(holderPID)
	principal = sandbox.AttemptPrincipal(task.ID, task.EffectiveAttempt())

	ctx, cancel := context.WithTimeout(context.Background(), 240*time.Second)
	defer cancel()

	// 生产 enabled=true 装配：无 DoctorProbes/DoctorProbeBuilder/Provider/ProviderFactory 注入，
	// 走默认真实 10 项 doctor 探针 + 默认真实 fs-helper provider。
	opts := SandboxWiringOptions{
		Enabled:                    true,
		DataRoot:                   dataRoot,
		Logger:                     zap.NewNop(),
		LeaseRepo:                  store.SandboxLeaseRepo(),
		ActiveAttempts:             ActiveSandboxAttempts(store),
		AuditDir:                   filepath.Join(dataRoot, "sandbox", "audit"),
		ACLBackend:                 backend,
		DoctorListeners:            &doctor.PortConfig{Listeners: []doctor.ListenerInfo{{Name: "server", Kind: "http", Address: "127.0.0.1:3999", Port: 3999, Sensitive: true, AuthMode: "host_credential"}}},
		DoctorFSHelperExe:          helperExe,
		DoctorFSHelperArgs:         []string{"fs-helper"},
		DoctorControlPlanePipeName: pipeName,
		DoctorSrtWinPath:           srtWin,
		DoctorSandboxSID:           sid,
		DoctorHolderPID:            holderPID,
		HelperExe:                  helperExe,
		HelperArgs:                 []string{"fs-helper"},
		HostEnv:                    append([]string(nil), os.Environ()...),
		Now:                        time.Now,
		SecretDenyPolicy:           secretPolicy,
	}
	rt, err = AssembleSandboxRuntime(ctx, opts)
	if err != nil || rt == nil {
		t.Fatalf("AssembleSandboxRuntime rt=%v err=%v", rt, err)
	}
	if rt.audit == nil || rt.auditSink == nil || rt.leases == nil || rt.attempts == nil ||
		rt.secrets == nil || rt.apply == nil || rt.reaper == nil || rt.provider == nil || rt.doctor == nil {
		t.Fatalf("runtime components not initialized: audit=%v sink=%v leases=%v attempts=%v secrets=%v apply=%v reaper=%v provider=%v doctor=%v",
			rt.audit != nil, rt.auditSink != nil, rt.leases != nil, rt.attempts != nil, rt.secrets != nil,
			rt.apply != nil, rt.reaper != nil, rt.provider != nil, rt.doctor != nil)
	}
	if err := validateSandboxPrivateDir(filepath.Join(dataRoot, "sandbox", "audit")); err != nil {
		t.Fatalf("audit dir invalid: %v", err)
	}
	auditHealth := rt.AuditHealth()
	if auditHealth.Dropped != 0 || auditHealth.WriteFailures != 0 || auditHealth.Degraded {
		t.Fatalf("audit health not clean: %+v", auditHealth)
	}
	t.Logf("M56_PROD_GATE runtime assembled: audit=true leases=true attempts=true secrets=true apply=true reaper=true provider=true doctor=true audit_health_clean=true")

	assertHealthy10 := func(phase string, rep doctor.Report) {
		t.Helper()
		t.Logf("M56_PROD_GATE %s doctor report: health=%s cache_status=%s total=%d passed=%d failed=%d skipped=%d required_total=%d required_failed=%d canceled=%v duration_ms=%d",
			phase, rep.Health, rep.CacheStatus, rep.Summary.Total, rep.Summary.Passed, rep.Summary.Failed,
			rep.Summary.Skipped, rep.Summary.RequiredTotal, rep.Summary.RequiredFailed, rep.Canceled, rep.DurationMS)
		for _, c := range rep.Checks {
			t.Logf("M56_PROD_GATE %s probe %s status=%s required=%v reason=%q denial_source=%q evidence=%q",
				phase, c.Name, c.Status, c.Required, c.ReasonCode, c.DenialSource, c.Evidence)
		}
		if rep.Canceled {
			t.Fatalf("%s doctor canceled", phase)
		}
		if rep.CacheStatus != "force" {
			t.Fatalf("%s doctor cache_status=%q want force", phase, rep.CacheStatus)
		}
		if rep.Health != doctor.HealthHealthy {
			t.Fatalf("%s doctor health=%q want healthy", phase, rep.Health)
		}
		if rep.Summary.Total != 10 || rep.Summary.Passed != 10 || rep.Summary.Failed != 0 || rep.Summary.RequiredFailed != 0 {
			t.Fatalf("%s doctor summary not 10/10: %+v", phase, rep.Summary)
		}
		seen := map[string]bool{}
		for _, c := range rep.Checks {
			if c.Status != doctor.StatusPass {
				t.Fatalf("%s doctor probe %s status=%s reason=%s", phase, c.Name, c.Status, c.ReasonCode)
			}
			seen[c.Name] = true
		}
		for _, spec := range doctor.StandardProbeSpecs() {
			if !seen[spec.Name] {
				t.Fatalf("%s doctor report missing probe %s", phase, spec.Name)
			}
		}
	}
	assertHealthy10("startup", rt.lastReport)

	rows0, _, err := store.SandboxLeaseRepo().ListSandboxLeases()
	if err != nil {
		t.Fatalf("list sandbox leases before materialize: %v", err)
	}
	if len(rows0) != 0 {
		t.Fatalf("startup assembly created lease rows unexpectedly: %+v", rows0)
	}

	if err := rt.EnsureTaskReady(ctx, task); err != nil {
		t.Fatalf("EnsureTaskReady (doctor revalidate + attempt activate + real lease materialize): %v", err)
	}
	assertHealthy10("pre_task", rt.lastReport)
	logNewACLCalls("materialize")

	holder := sandbox.SecretHolder(task.ID, task.EffectiveAttempt())
	if !rt.secrets.HasHolder(holder) {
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
	if rt.leases.CurrentRevision() != rev || rt.apply.AppliedRevision() != rev {
		t.Fatalf("revision mismatch: lease=%d apply=%d persisted=%d",
			rt.leases.CurrentRevision(), rt.apply.AppliedRevision(), rev)
	}
	t.Logf("M56_PROD_GATE lease persisted: revision=%d rows=%d all_active=true principal=%s", rev, len(rows), principal)

	// 真实 provider -> 真实 fs-helper 子进程（默认 per-Attempt 受限令牌）。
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
	t.Logf("M56_PROD_GATE fs-helper started: pid=%d fs_helper_backed=%v", helperPID, tf.IsFsHelperBacked())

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
	t.Logf("M56_PROD_GATE in_lease_write ok: path=%s canonical=%s content=%q", inside, canonical, string(gotInside))

	// 2) 租约外写/删除/rename/路径穿越全部拒绝且无落盘。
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
	t.Logf("M56_PROD_GATE out_of_lease rejected: write/delete/rename/path_traversal all denied with no disk side effects")

	// 3) 显式 secret deny：宿主可读；真实沙箱读被拒；fs-helper 宿主写路径不绕过 deny。
	if got, err := os.ReadFile(secretFile); err != nil || string(got) != secretContent {
		t.Fatalf("host secret read failed: content=%q err=%v", string(got), err)
	}
	if err := rt.secrets.CheckPath(secretFile, sandbox.OperationRead); sandbox.ReasonCode(err) != sandbox.ReasonSecretDenied {
		t.Fatalf("SecretDenyManager CheckPath read code=%q err=%v", sandbox.ReasonCode(err), err)
	}
	if err := rt.secrets.CheckPath(secretFile, sandbox.OperationWrite); sandbox.ReasonCode(err) != sandbox.ReasonSecretDenied {
		t.Fatalf("SecretDenyManager CheckPath write code=%q err=%v", sandbox.ReasonCode(err), err)
	}
	systemRoot := strings.TrimSpace(os.Getenv("SystemRoot"))
	if systemRoot == "" {
		systemRoot = "C:\\Windows"
	}
	cmdExe := filepath.Join(systemRoot, "System32", "cmd.exe")
	if res, err := m56GateSandboxExec(srtWin, holderPID, work, cmdExe, fmt.Sprintf("type \"%s\"", inside)); err != nil || res.ExitCode != 0 || !strings.Contains(res.Output, insideContent) {
		t.Fatalf("sandbox positive read control failed: exit=%d out=%q err=%v", res.ExitCode, m56GateSummary(res.Output), err)
	} else {
		t.Logf("M56_PROD_GATE sandbox positive read ok: exit=%d out=%q", res.ExitCode, m56GateSummary(res.Output))
	}
	secretReadRes, err := m56GateSandboxExec(srtWin, holderPID, work, cmdExe, fmt.Sprintf("type \"%s\"", secretFile))
	if err != nil {
		t.Fatalf("sandbox secret read probe: %v", err)
	}
	if secretReadRes.ExitCode == 0 || strings.Contains(secretReadRes.Output, "M56_PROD_GATE_SECRET_VALUE") {
		t.Fatalf("sandbox secret read was not denied: exit=%d out=%q", secretReadRes.ExitCode, m56GateSummary(secretReadRes.Output))
	}
	t.Logf("M56_PROD_GATE sandbox secret read denied: exit=%d out=%q", secretReadRes.ExitCode, m56GateSummary(secretReadRes.Output))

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
	t.Logf("M56_PROD_GATE secret deny host write path: overwrite/delete/rename rejected code=%s content_unchanged=true",
		sandbox.ReasonSecretDenied)

	// 4) 无同进程 fake 降级：同进程 FilesystemService 被 sandboxTaskFilesystem 拒绝为 nil。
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
	t.Logf("M56_PROD_GATE same-process fallback rejected by sandboxTaskFilesystem; provider is real fs-helper pid=%d", helperPID)

	// 5) 终态清理：真实 CleanupTask 关闭 helper + revoke/forget/restore，校验状态与持久化。
	if err := rt.CleanupTask(task); err != nil {
		t.Fatalf("rt.CleanupTask: %v", err)
	}
	taskCleaned = true
	logNewACLCalls("cleanup")
	if helperPID > 0 {
		alive := m56GateProcessAlive(helperPID)
		t.Logf("M56_PROD_GATE cleanup helper pid=%d alive_after_close=%v", helperPID, alive)
		if alive {
			t.Fatalf("M56_PROD_GATE cleanup fs-helper process still alive pid=%d", helperPID)
		}
	}
	if rt.secrets.HasHolder(holder) {
		t.Fatal("secret deny holder still active after CleanupTask")
	}
	rowsAfter, revAfter, err := store.SandboxLeaseRepo().ListSandboxLeases()
	if err != nil || len(rowsAfter) != 3 {
		t.Fatalf("leases after cleanup rows=%d rev=%d err=%v", len(rowsAfter), revAfter, err)
	}
	for _, row := range rowsAfter {
		if row.State != string(sandbox.LeaseRevoked) {
			t.Fatalf("lease row not revoked after cleanup: %+v", row)
		}
	}
	t.Logf("M56_PROD_GATE lease cleanup: revision=%d rows=%d all_revoked=true secret_holder_released=true", revAfter, len(rowsAfter))
	stClean, err := m56GateReadStatus(srtWin)
	if err != nil {
		t.Fatalf("post-cleanup srt-win status: %v", err)
	}
	if !m56GateStatusClean(stClean) {
		t.Fatalf("post-cleanup srt-win status not clean: persistent=%s profile=%s",
			stClean.User.PersistentGrants.State, stClean.User.ProfileGrant.State)
	}
	t.Logf("M56_PROD_GATE post-cleanup status: persistent_grants.state=%s profile_grant.state=%s roots=%v",
		stClean.User.PersistentGrants.State, stClean.User.ProfileGrant.State, stClean.User.PersistentGrants.Roots)

	// 6) 关闭运行时后重开真实 AuditStore，验证 doctor_check 审计持久化（10/10 记录）。
	if err := rt.Close(); err != nil {
		t.Fatalf("rt.Close: %v", err)
	}
	runtimeClosed = true
	func() {
		auditStore, oerr := sandbox.OpenAuditStore(sandbox.AuditStoreOptions{Dir: filepath.Join(dataRoot, "sandbox", "audit")})
		if oerr != nil {
			t.Fatalf("reopen AuditStore: %v", oerr)
		}
		defer func() {
			if cerr := auditStore.Close(); cerr != nil {
				t.Errorf("close reopened AuditStore: %v", cerr)
			}
		}()
		page, qerr := auditStore.Query(sandbox.AuditQuery{EventType: doctor.AuditEventTypeDoctorCheck, Limit: 10})
		if qerr != nil {
			t.Fatalf("query doctor_check audit: %v", qerr)
		}
		if len(page.Events) < 2 {
			t.Fatalf("doctor_check audit events=%d want >=2 (startup + pre_task)", len(page.Events))
		}
		for i, ev := range page.Events {
			health, _ := ev.Payload["health"].(string)
			checks, _ := ev.Payload["checks"].([]any)
			passCount := 0
			for _, ch := range checks {
				m, _ := ch.(map[string]any)
				if status, _ := m["status"].(string); status == doctor.StatusPass {
					passCount++
				}
			}
			if health != doctor.HealthHealthy || len(checks) != 10 || passCount != 10 {
				t.Fatalf("doctor_check[%d] audit wrong: health=%q checks=%d passed=%d", i, health, len(checks), passCount)
			}
			t.Logf("M56_PROD_GATE audit doctor_check[%d]: seq=%d health=%s checks=%d passed=%d", i, ev.Seq, health, len(checks), passCount)
		}
	}()

	stopDaemon()
	if store != nil {
		if cerr := store.Close(); cerr != nil {
			t.Fatalf("store.Close: %v", cerr)
		}
		storeClosed = true
	}

	t.Logf("M56_PROD_GATE all assertions passed; running cleanup")
	cleanup()
}
