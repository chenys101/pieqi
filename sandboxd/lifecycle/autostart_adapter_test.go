package lifecycle

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chenys101/pieqi/sandboxd/version"
)

const (
	wsTestUser   = "tester"
	wsTestExe    = "C:/Program Files/Pieqi/sandboxd.exe"
	wsTestConfig = "C:/ProgramData/Pieqi/config.json"
)

func wsTestSpec() AutostartSpec {
	return AutostartSpec{
		User:           wsTestUser,
		Mechanism:      MechanismScheduledTask,
		ExecutablePath: wsTestExe,
		ConfigPath:     wsTestConfig,
		DelayedStart:   true,
	}
}

func wsTaskXMLFor(exe, cfg string) string {
	return `<?xml version="1.0" encoding="UTF-8"?><Task version="1.2" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task"><Triggers><LogonTrigger><UserId>` +
		wsTestUser + `</UserId></LogonTrigger></Triggers><Principals><Principal id="Author"><UserId>` +
		wsTestUser + `</UserId><LogonType>InteractiveToken</LogonType><RunLevel>LeastPrivilege</RunLevel></Principal></Principals><Actions Context="Author"><Exec><Command>` +
		exe + `</Command><Arguments>run --config "` + cfg + `"</Arguments></Exec></Actions></Task>`
}

func hasArgPair(args []string, first, second string) bool {
	for i := 0; i+1 < len(args); i++ {
		if args[i] == first && args[i+1] == second {
			return true
		}
	}
	return false
}

func hasArg(args []string, want string) bool {
	for _, a := range args {
		if a == want {
			return true
		}
	}
	return false
}

func assertSanitizedError(t *testing.T, err error, forbidden ...string) {
	t.Helper()
	if err == nil {
		t.Fatal("expected error")
	}
	msg := err.Error()
	for _, s := range forbidden {
		if s == "" {
			continue
		}
		if strings.Contains(msg, s) {
			t.Fatalf("error leaks sensitive fragment %q: %q", s, msg)
		}
	}
}

func TestWindowsScheduledTaskAutostartCommandSpecAndTaskName(t *testing.T) {
	bs := string(rune(92))
	taskName, err := BuildWindowsTaskName(wsTestUser, "interactive")
	if err != nil {
		t.Fatalf("BuildWindowsTaskName: %v", err)
	}
	prefix := bs + "Pieqi" + bs + "Sandboxd-"
	if !strings.HasPrefix(taskName, prefix) || !strings.Contains(taskName, wsTestUser) || !strings.Contains(taskName, "interactive") {
		t.Fatalf("unexpected task name %q", taskName)
	}
	otherSession, err := BuildWindowsTaskName(wsTestUser, "session2")
	if err != nil || otherSession == taskName {
		t.Fatalf("session collision: %q vs %q err=%v", taskName, otherSession, err)
	}
	otherUser, err := BuildWindowsTaskName("other", "interactive")
	if err != nil || otherUser == taskName {
		t.Fatalf("user collision: %q vs %q err=%v", taskName, otherUser, err)
	}
	for _, bad := range []string{"", bs + "Pieqi" + bs + "Sandboxd-bad*", prefix + "bad" + string([]byte{10}), prefix + "..", prefix} {
		if err := ValidateWindowsTaskName(bad); err == nil {
			t.Fatalf("ValidateWindowsTaskName(%q) should fail", bad)
		}
	}

	def, err := BuildWindowsScheduledTaskDefinition(wsTestSpec(), wsTestUser, "interactive")
	if err != nil {
		t.Fatalf("BuildWindowsScheduledTaskDefinition: %v", err)
	}
	if def.TaskName != taskName || def.User != wsTestUser || def.SessionID != "interactive" {
		t.Fatalf("unexpected def identity: %+v", def)
	}
	if def.ActionArguments != `run --config "`+wsTestConfig+`"` {
		t.Fatalf("action args = %q", def.ActionArguments)
	}
	if def.ActionCommandLine != `"`+wsTestExe+`" run --config "`+wsTestConfig+`"` {
		t.Fatalf("action cmd = %q", def.ActionCommandLine)
	}
	if !def.AllowStartIfOnBatteries || !def.DontStopIfGoingOnBatteries || !def.StartWhenAvailable || !def.DelayedStart {
		t.Fatalf("battery/delay settings not enabled: %+v", def)
	}

	cmds, err := BuildWindowsScheduledTaskCommands(def)
	if err != nil {
		t.Fatalf("BuildWindowsScheduledTaskCommands: %v", err)
	}
	if !hasArgPair(cmds.Query, "/TN", def.TaskName) || !hasArg(cmds.Query, "/Query") || !hasArg(cmds.Query, "/XML") {
		t.Fatalf("query args = %#v", cmds.Query)
	}
	if !hasArg(cmds.Create, "/Create") || !hasArgPair(cmds.Create, "/SC", "ONLOGON") ||
		!hasArgPair(cmds.Create, "/RL", "LIMITED") || !hasArgPair(cmds.Create, "/RU", wsTestUser) ||
		!hasArgPair(cmds.Create, "/TN", def.TaskName) || !hasArgPair(cmds.Create, "/TR", def.ActionCommandLine) {
		t.Fatalf("create args = %#v", cmds.Create)
	}
	if !hasArgPair(cmds.Change, "/RL", "LIMITED") || !hasArgPair(cmds.Change, "/RU", wsTestUser) || !hasArgPair(cmds.Change, "/TR", def.ActionCommandLine) {
		t.Fatalf("change args = %#v", cmds.Change)
	}
	if !hasArg(cmds.Disable, "/DISABLE") || !hasArgPair(cmds.Delete, "/TN", def.TaskName) || !hasArg(cmds.Delete, "/F") {
		t.Fatalf("disable/delete args = %#v %#v", cmds.Disable, cmds.Delete)
	}
	for _, args := range [][]string{cmds.Query, cmds.Create, cmds.Change, cmds.Disable, cmds.Delete} {
		for _, a := range args {
			if strings.ContainsAny(a, string([]byte{10, 13, 0})) {
				t.Fatalf("command arg contains control character: %q", a)
			}
		}
		joined := strings.ToLower(strings.Join(args, " "))
		for _, forbidden := range []string{"/rp", "highest", "localsystem", "credential", "password"} {
			if strings.Contains(joined, forbidden) {
				t.Fatalf("command %#v contains forbidden token %q", args, forbidden)
			}
		}
		if strings.Contains(joined, "system") {
			t.Fatalf("command %#v contains system principal", args)
		}
	}

	fake := NewFakeCommandRunner()
	fake.SetHandler(func(ctx context.Context, name string, args []string) (CommandOutput, error) {
		if strings.HasPrefix(strings.Join(args, " "), "/Query") {
			return CommandOutput{ExitCode: 1, Stderr: "ERROR: The system cannot find the file specified."}, nil
		}
		return CommandOutput{ExitCode: 0}, nil
	})
	p := NewWindowsScheduledTaskAutostart(wsTestUser, fake)
	p.AllowSystemChanges = true
	p.SessionID = "interactive"
	if err := p.Enable(context.Background(), wsTestSpec()); err != nil {
		t.Fatalf("Enable: %v", err)
	}
	calls := fake.Calls()
	if len(calls) != 2 {
		t.Fatalf("calls = %#v", calls)
	}
	if calls[0].Name != "schtasks" || calls[1].Name != "schtasks" {
		t.Fatalf("runner names = %q %q", calls[0].Name, calls[1].Name)
	}
	if !hasArg(calls[0].Args, "/Query") || !hasArg(calls[1].Args, "/Create") {
		t.Fatalf("sequence = %#v %#v", calls[0].Args, calls[1].Args)
	}
}

func TestWindowsScheduledTaskAutostartIdempotentLifecycle(t *testing.T) {
	ctx := context.Background()
	fake := NewFakeCommandRunner()
	exists := false
	disabled := false
	fake.SetHandler(func(ctx context.Context, name string, args []string) (CommandOutput, error) {
		if name != "schtasks" || len(args) == 0 {
			return CommandOutput{ExitCode: 2}, nil
		}
		switch args[0] {
		case "/Query":
			if !exists {
				return CommandOutput{ExitCode: 1, Stderr: "ERROR: The system cannot find the file specified."}, nil
			}
			return CommandOutput{ExitCode: 0, Stdout: wsTaskXMLFor(wsTestExe, wsTestConfig)}, nil
		case "/Create":
			exists = true
			disabled = false
			return CommandOutput{ExitCode: 0}, nil
		case "/Change":
			if hasArg(args, "/DISABLE") {
				disabled = true
			} else {
				exists = true
			}
			return CommandOutput{ExitCode: 0}, nil
		case "/Delete":
			exists = false
			disabled = false
			return CommandOutput{ExitCode: 0}, nil
		default:
			return CommandOutput{ExitCode: 2}, nil
		}
	})
	p := NewWindowsScheduledTaskAutostart(wsTestUser, fake)
	p.AllowSystemChanges = true
	p.SessionID = "interactive"
	spec := wsTestSpec()

	if err := p.Enable(ctx, spec); err != nil {
		t.Fatalf("first Enable: %v", err)
	}
	if err := p.Enable(ctx, spec); err != nil {
		t.Fatalf("second Enable (Change path): %v", err)
	}
	calls := fake.Calls()
	if len(calls) != 4 {
		t.Fatalf("after two enables calls = %#v", calls)
	}
	if !hasArg(calls[0].Args, "/Query") || !hasArg(calls[1].Args, "/Create") ||
		!hasArg(calls[2].Args, "/Query") || !hasArg(calls[3].Args, "/Change") {
		t.Fatalf("enable sequence unexpected: %#v", calls)
	}
	if hasArg(calls[1].Args, "/RL") && !hasArgPair(calls[1].Args, "/RL", "LIMITED") {
		t.Fatalf("create run level not LIMITED: %#v", calls[1].Args)
	}

	entry, ok, err := p.Status(ctx, wsTestUser)
	if err != nil || !ok {
		t.Fatalf("Status = %+v ok=%v err=%v", entry, ok, err)
	}
	if entry.ExecutablePath != wsTestExe || entry.User != wsTestUser || entry.Mechanism != MechanismScheduledTask {
		t.Fatalf("Status entry = %+v", entry)
	}

	if err := p.Disable(ctx, wsTestUser); err != nil {
		t.Fatalf("Disable: %v", err)
	}
	if !disabled {
		t.Fatal("Disable did not issue /DISABLE change")
	}
	if err := p.Disable(ctx, wsTestUser); err != nil {
		t.Fatalf("second Disable idempotent: %v", err)
	}

	if err := p.Remove(ctx, wsTestUser); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if exists {
		t.Fatal("Remove did not delete task")
	}
	before := len(fake.Calls())
	if err := p.Remove(ctx, wsTestUser); err != nil {
		t.Fatalf("second Remove idempotent: %v", err)
	}
	afterCalls := fake.Calls()
	if len(afterCalls) != before+1 || !hasArg(afterCalls[len(afterCalls)-1].Args, "/Query") {
		t.Fatalf("remove-on-absent should only issue read-only query: %#v", afterCalls[before:])
	}
	_, ok, err = p.Status(ctx, wsTestUser)
	if err != nil || ok {
		t.Fatalf("Status after Remove ok=%v err=%v", ok, err)
	}
	if got := strings.Count(flattenCalls(fake.Calls()), "/Delete"); got != 1 {
		t.Fatalf("expected exactly one /Delete, got %d calls=%s", got, flattenCalls(fake.Calls()))
	}
	for _, token := range []string{"/Query", "/Create", "/Change", "/DISABLE", "/Delete"} {
		if !strings.Contains(flattenCalls(fake.Calls()), token) {
			t.Fatalf("expected command sequence to include %s: %s", token, flattenCalls(fake.Calls()))
		}
	}
}

func flattenCalls(calls []CommandCall) string {
	parts := make([]string, 0, len(calls))
	for _, c := range calls {
		parts = append(parts, c.Name+" "+strings.Join(c.Args, " "))
	}
	return strings.Join(parts, " | ")
}

func TestWindowsScheduledTaskAutostartDefaultGateRejectsSystemChanges(t *testing.T) {
	ctx := context.Background()
	fake := NewFakeCommandRunner()
	p := NewWindowsScheduledTaskAutostart(wsTestUser, fake)
	if p.AllowSystemChanges {
		t.Fatal("constructor must default AllowSystemChanges=false")
	}
	mutations := map[string]func() error{
		"register":   func() error { return p.Register(ctx, wsTestSpec()) },
		"enable":     func() error { return p.Enable(ctx, wsTestSpec()) },
		"disable":    func() error { return p.Disable(ctx, wsTestUser) },
		"remove":     func() error { return p.Remove(ctx, wsTestUser) },
		"unregister": func() error { return p.Unregister(ctx, wsTestUser) },
	}
	for name, fn := range mutations {
		err := fn()
		if !errors.Is(err, ErrApplyRequiresInstaller) || AutostartCodeOf(err) != AutostartCodeRequiresInstaller {
			t.Fatalf("%s err=%v code=%q", name, err, AutostartCodeOf(err))
		}
		assertSanitizedError(t, err, wsTestUser, wsTestExe, wsTestConfig)
	}
	if fake.CallCount() != 0 {
		t.Fatalf("default gate called runner %d times: %#v", fake.CallCount(), fake.Calls())
	}

	// Status 只读允许在 gate=false 下调用 fake runner，但不得产生任何变更命令。
	fake.SetHandler(func(ctx context.Context, name string, args []string) (CommandOutput, error) {
		return CommandOutput{ExitCode: 1, Stderr: "ERROR: not found"}, nil
	})
	_, ok, err := p.Status(ctx, wsTestUser)
	if err != nil || ok {
		t.Fatalf("read-only Status ok=%v err=%v", ok, err)
	}
	if fake.CallCount() != 1 || !hasArg(fake.Calls()[0].Args, "/Query") {
		t.Fatalf("Status calls = %#v", fake.Calls())
	}

	// 无 runner 时显式开启 gate 仍 fail-closed。
	p2 := NewWindowsScheduledTaskAutostart(wsTestUser, nil)
	p2.AllowSystemChanges = true
	if err := p2.Enable(ctx, wsTestSpec()); AutostartCodeOf(err) != AutostartCodeRunnerUnavailable {
		t.Fatalf("nil runner err=%v code=%q", err, AutostartCodeOf(err))
	}

	// 真实 runner 零值/默认禁止执行（不创建进程）。
	var realRunner ExecCommandRunner
	if _, err := realRunner.Run(ctx, "schtasks", "/Create"); !errors.Is(err, ErrApplyRequiresInstaller) || AutostartCodeOf(err) != AutostartCodeRunnerForbidden {
		t.Fatalf("real runner zero gate err=%v code=%q", err, AutostartCodeOf(err))
	}
}

func TestWindowsScheduledTaskAutostartValidationFailClosed(t *testing.T) {
	ctx := context.Background()
	bs := string(rune(92))
	nl := string([]byte{10})
	base := wsTestSpec()
	with := func(mod func(*AutostartSpec)) AutostartSpec {
		s := base
		mod(&s)
		return s
	}
	badSpecs := []struct {
		name string
		spec AutostartSpec
		want error
	}{
		{"relative exe", with(func(s *AutostartSpec) { s.ExecutablePath = "relative/sandboxd.exe" }), ErrInvalidAutostartSpec},
		{"relative config", with(func(s *AutostartSpec) { s.ConfigPath = "relative/config.json" }), ErrInvalidAutostartSpec},
		{"missing config", with(func(s *AutostartSpec) { s.ConfigPath = "" }), ErrInvalidAutostartSpec},
		{"wildcard exe", with(func(s *AutostartSpec) { s.ExecutablePath = "C:/Program Files/*/sandboxd.exe" }), ErrInvalidAutostartSpec},
		{"wildcard config", with(func(s *AutostartSpec) { s.ConfigPath = "C:/ProgramData/Pieqi/*.json" }), ErrInvalidAutostartSpec},
		{"newline config", with(func(s *AutostartSpec) { s.ConfigPath = wsTestConfig + nl + "/TN evil" }), ErrInvalidAutostartSpec},
		{"newline exe", with(func(s *AutostartSpec) { s.ExecutablePath = wsTestExe + nl }), ErrInvalidAutostartSpec},
		{"quote injection config", with(func(s *AutostartSpec) { s.ConfigPath = wsTestConfig + string([]byte{34}) + " /RL HIGHEST" }), ErrInvalidAutostartSpec},
		{"metachar config", with(func(s *AutostartSpec) { s.ConfigPath = "C:/ProgramData/Pieqi/config&calc.json" }), ErrInvalidAutostartSpec},
		{"parent traversal", with(func(s *AutostartSpec) { s.ConfigPath = "C:/ProgramData/Pieqi/../config.json" }), ErrInvalidAutostartSpec},
		{"extra args", with(func(s *AutostartSpec) { s.Args = []string{"--background"} }), ErrInvalidAutostartSpec},
		{"run key mechanism", with(func(s *AutostartSpec) { s.Mechanism = MechanismRunKey }), ErrInvalidAutostartSpec},
		{"startup mechanism", with(func(s *AutostartSpec) { s.Mechanism = MechanismStartupFolder }), ErrInvalidAutostartSpec},
		{"non current user", with(func(s *AutostartSpec) { s.User = "other" }), ErrNonCurrentUser},
		{"system account", with(func(s *AutostartSpec) { s.User = "SYSTEM" }), ErrSystemIdentityForbidden},
		{"local system account", with(func(s *AutostartSpec) { s.User = "LocalSystem" }), ErrSystemIdentityForbidden},
		{"nt authority system", with(func(s *AutostartSpec) { s.User = "NT AUTHORITY" + bs + "SYSTEM" }), ErrSystemIdentityForbidden},
		{"nt service", with(func(s *AutostartSpec) { s.User = "NT SERVICE" + bs + "svc" }), ErrSystemIdentityForbidden},
		{"system sid", with(func(s *AutostartSpec) { s.User = "S-1-5-18" }), ErrSystemIdentityForbidden},
		{"machine account", with(func(s *AutostartSpec) { s.User = "HOST$" }), ErrSystemIdentityForbidden},
		{"everyone", with(func(s *AutostartSpec) { s.User = "Everyone" }), ErrSystemIdentityForbidden},
		{"users", with(func(s *AutostartSpec) { s.User = "Users" }), ErrSystemIdentityForbidden},
		{"authenticated users", with(func(s *AutostartSpec) { s.User = "Authenticated Users" }), ErrSystemIdentityForbidden},
		{"wildcard user", with(func(s *AutostartSpec) { s.User = "tester*" }), ErrInvalidIdentity},
		{"newline user", with(func(s *AutostartSpec) { s.User = "tester" + nl }), ErrInvalidIdentity},
		{"admin group", with(func(s *AutostartSpec) { s.User = "BUILTIN" + bs + "Administrators" }), ErrSystemIdentityForbidden},
		{"interactive principal", with(func(s *AutostartSpec) { s.User = "INTERACTIVE" }), ErrSystemIdentityForbidden},
	}
	for _, tc := range badSpecs {
		t.Run(tc.name, func(t *testing.T) {
			fake := NewFakeCommandRunner()
			p := NewWindowsScheduledTaskAutostart(wsTestUser, fake)
			p.AllowSystemChanges = true
			err := p.Enable(ctx, tc.spec)
			if err == nil {
				t.Fatal("expected error")
			}
			if AutostartCodeOf(err) != AutostartCodeInvalidSpec {
				t.Fatalf("code=%q err=%v", AutostartCodeOf(err), err)
			}
			if tc.want != nil && !errors.Is(err, tc.want) {
				t.Fatalf("errors.Is(%v, %v)=false", err, tc.want)
			}
			if fake.CallCount() != 0 {
				t.Fatalf("invalid spec called runner: %#v", fake.Calls())
			}
			assertSanitizedError(t, err, wsTestUser, "C:/", "config.json", nl, "relative")
		})
	}

	// 非法 session / 当前用户 / 任务名，直接构造也应 fail-closed。
	p := NewWindowsScheduledTaskAutostart(wsTestUser, NewFakeCommandRunner())
	p.AllowSystemChanges = true
	p.SessionID = "interactive*"
	if err := p.Enable(ctx, base); err == nil || AutostartCodeOf(err) != AutostartCodeInvalidSpec {
		t.Fatalf("bad session err=%v code=%q", err, AutostartCodeOf(err))
	}
	p3 := NewWindowsScheduledTaskAutostart("NT AUTHORITY"+bs+"SYSTEM", NewFakeCommandRunner())
	p3.AllowSystemChanges = true
	if err := p3.Enable(ctx, with(func(s *AutostartSpec) { s.User = p3.CurrentUser })); !errors.Is(err, ErrSystemIdentityForbidden) {
		t.Fatalf("system current user err=%v", err)
	}
	if _, err := BuildWindowsScheduledTaskDefinition(base, "", ""); err == nil {
		t.Fatal("empty current user should fail")
	}
}

func TestWindowsScheduledTaskAutostartErrorsTimeoutCancelSanitized(t *testing.T) {
	ctx := context.Background()
	secret := wsTestUser + " " + wsTestConfig + " password=hunter2"
	spec := wsTestSpec()

	// 查询失败（非 not-found）→ 结构化 query_failed 且不泄露 stderr。
	fake := NewFakeCommandRunner()
	fake.SetHandler(func(ctx context.Context, name string, args []string) (CommandOutput, error) {
		return CommandOutput{ExitCode: 5, Stderr: secret}, nil
	})
	p := NewWindowsScheduledTaskAutostart(wsTestUser, fake)
	p.AllowSystemChanges = true
	err := p.Enable(ctx, spec)
	if err == nil || AutostartCodeOf(err) != AutostartCodeQueryFailed {
		t.Fatalf("query failure err=%v code=%q", err, AutostartCodeOf(err))
	}
	assertSanitizedError(t, err, wsTestUser, wsTestConfig, "hunter2", "password", secret)

	// Create 非零退出 → command_failed，仅含退出码，不回显 stderr/参数。
	fake2 := NewFakeCommandRunner()
	fake2.SetHandler(func(ctx context.Context, name string, args []string) (CommandOutput, error) {
		if hasArg(args, "/Query") {
			return CommandOutput{ExitCode: 1, Stderr: "not found"}, nil
		}
		return CommandOutput{ExitCode: 7, Stderr: secret}, nil
	})
	p2 := NewWindowsScheduledTaskAutostart(wsTestUser, fake2)
	p2.AllowSystemChanges = true
	err = p2.Enable(ctx, spec)
	if err == nil || AutostartCodeOf(err) != AutostartCodeCommandFailed || !strings.Contains(err.Error(), "code 7") {
		t.Fatalf("create failure err=%v code=%q", err, AutostartCodeOf(err))
	}
	assertSanitizedError(t, err, wsTestUser, wsTestConfig, "hunter2", "password", secret)

	// 命令调用错误（handler 返回 error）→ 脱敏 generic。
	fake3 := NewFakeCommandRunner()
	fake3.SetHandler(func(ctx context.Context, name string, args []string) (CommandOutput, error) {
		return CommandOutput{}, errors.New(secret)
	})
	p3 := NewWindowsScheduledTaskAutostart(wsTestUser, fake3)
	p3.AllowSystemChanges = true
	err = p3.Enable(ctx, spec)
	if err == nil || AutostartCodeOf(err) != AutostartCodeQueryFailed {
		t.Fatalf("invocation failure err=%v code=%q", err, AutostartCodeOf(err))
	}
	assertSanitizedError(t, err, wsTestUser, wsTestConfig, "hunter2", "password", secret)

	// 超时 → autostart_timeout，不泄漏且不挂起。
	blocking := NewFakeCommandRunner()
	blocking.SetHandler(func(ctx context.Context, name string, args []string) (CommandOutput, error) {
		<-ctx.Done()
		return CommandOutput{}, ctx.Err()
	})
	pTimeout := NewWindowsScheduledTaskAutostart(wsTestUser, blocking)
	pTimeout.AllowSystemChanges = true
	pTimeout.CommandTimeout = 20 * time.Millisecond
	start := time.Now()
	err = pTimeout.Enable(ctx, spec)
	if err == nil || AutostartCodeOf(err) != AutostartCodeTimeout || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("timeout err=%v code=%q", err, AutostartCodeOf(err))
	}
	if time.Since(start) > 3*time.Second {
		t.Fatalf("timeout took too long: %s", time.Since(start))
	}
	if blocking.CallCount() != 1 {
		t.Fatalf("timeout calls=%d", blocking.CallCount())
	}

	// 父 context 取消 → autostart_canceled。
	cancelFake := NewFakeCommandRunner()
	cancelFake.SetHandler(func(ctx context.Context, name string, args []string) (CommandOutput, error) {
		<-ctx.Done()
		return CommandOutput{}, ctx.Err()
	})
	pCancel := NewWindowsScheduledTaskAutostart(wsTestUser, cancelFake)
	pCancel.AllowSystemChanges = true
	pCancel.CommandTimeout = time.Second
	cctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(10 * time.Millisecond)
		cancel()
	}()
	err = pCancel.Enable(cctx, spec)
	if err == nil || AutostartCodeOf(err) != AutostartCodeCanceled || !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel err=%v code=%q", err, AutostartCodeOf(err))
	}

	// 预取消 context → 不调用 runner。
	preFake := NewFakeCommandRunner()
	pPre := NewWindowsScheduledTaskAutostart(wsTestUser, preFake)
	pPre.AllowSystemChanges = true
	preCtx, preCancel := context.WithCancel(context.Background())
	preCancel()
	if err := pPre.Enable(preCtx, spec); AutostartCodeOf(err) != AutostartCodeCanceled || preFake.CallCount() != 0 {
		t.Fatalf("pre-cancel err=%v calls=%d", err, preFake.CallCount())
	}

	// Status XML 解析失败 / 查询非零退出均结构化脱敏。
	badXML := NewFakeCommandRunner()
	badXML.SetHandler(func(ctx context.Context, name string, args []string) (CommandOutput, error) {
		return CommandOutput{ExitCode: 0, Stdout: "not xml " + secret}, nil
	})
	pBadXML := NewWindowsScheduledTaskAutostart(wsTestUser, badXML)
	if _, _, err := pBadXML.Status(ctx, wsTestUser); err == nil || AutostartCodeOf(err) != AutostartCodeStatusParseFailed {
		t.Fatalf("bad xml err=%v code=%q", err, AutostartCodeOf(err))
	} else {
		assertSanitizedError(t, err, "not xml", secret)
	}
	statusErr := NewFakeCommandRunner()
	statusErr.SetHandler(func(ctx context.Context, name string, args []string) (CommandOutput, error) {
		return CommandOutput{ExitCode: 9, Stderr: secret}, nil
	})
	pStatusErr := NewWindowsScheduledTaskAutostart(wsTestUser, statusErr)
	if _, _, err := pStatusErr.Status(ctx, wsTestUser); err == nil || AutostartCodeOf(err) != AutostartCodeQueryFailed {
		t.Fatalf("status query err=%v code=%q", err, AutostartCodeOf(err))
	} else {
		assertSanitizedError(t, err, secret)
	}
}

func TestWindowsScheduledTaskXMLDefinitionAndBatterySettings(t *testing.T) {
	def, err := BuildWindowsScheduledTaskDefinition(wsTestSpec(), wsTestUser, "interactive")
	if err != nil {
		t.Fatalf("definition: %v", err)
	}
	xmlOut, err := BuildWindowsScheduledTaskXML(def)
	if err != nil {
		t.Fatalf("BuildWindowsScheduledTaskXML: %v", err)
	}
	for _, want := range []string{
		"<LogonTrigger>",
		"<UserId>" + wsTestUser + "</UserId>",
		"<LogonType>InteractiveToken</LogonType>",
		"<RunLevel>LeastPrivilege</RunLevel>",
		"<Delay>PT30S</Delay>",
		"<DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>",
		"<StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>",
		"<StartWhenAvailable>true</StartWhenAvailable>",
		"<Command>" + wsTestExe + "</Command>",
		"run --config",
		wsTestConfig,
	} {
		if !strings.Contains(xmlOut, want) {
			t.Fatalf("XML missing %q:\n%s", want, xmlOut)
		}
	}
	lower := strings.ToLower(xmlOut)
	for _, forbidden := range []string{"highestavailable", "<password", "logontype>password", "localsystem", "runlevel>highest", "credential"} {
		if strings.Contains(lower, forbidden) {
			t.Fatalf("XML contains forbidden %q:\n%s", forbidden, xmlOut)
		}
	}
	statusEntry, err := parseWindowsTaskStatusXML(xmlOut)
	if err != nil {
		t.Fatalf("parse generated XML: %v", err)
	}
	if statusEntry.ExecutablePath != wsTestExe || statusEntry.User != wsTestUser {
		t.Fatalf("parsed generated XML entry = %+v", statusEntry)
	}

	// DelayedStart=false 不生成 Delay；电池开关由定义字段映射。
	noDelaySpec := wsTestSpec()
	noDelaySpec.DelayedStart = false
	defNoDelay, err := BuildWindowsScheduledTaskDefinition(noDelaySpec, wsTestUser, "interactive")
	if err != nil {
		t.Fatalf("definition no delay: %v", err)
	}
	xmlNoDelay, err := BuildWindowsScheduledTaskXML(defNoDelay)
	if err != nil {
		t.Fatalf("xml no delay: %v", err)
	}
	if strings.Contains(xmlNoDelay, "<Delay>") {
		t.Fatalf("unexpected Delay in XML: %s", xmlNoDelay)
	}
	defNoDelay.AllowStartIfOnBatteries = false
	defNoDelay.DontStopIfGoingOnBatteries = false
	defNoDelay.StartWhenAvailable = false
	xmlOff, err := BuildWindowsScheduledTaskXML(defNoDelay)
	if err != nil {
		t.Fatalf("xml settings off: %v", err)
	}
	for _, want := range []string{
		"<DisallowStartIfOnBatteries>true</DisallowStartIfOnBatteries>",
		"<StopIfGoingOnBatteries>true</StopIfGoingOnBatteries>",
		"<StartWhenAvailable>false</StartWhenAvailable>",
	} {
		if !strings.Contains(xmlOff, want) {
			t.Fatalf("XML settings off missing %q:\n%s", want, xmlOff)
		}
	}

	// XML 注册参数只描述路径，不写文件；校验路径安全。
	args, err := def.CreateXMLArgs("C:/ProgramData/Pieqi/task.xml")
	if err != nil {
		t.Fatalf("CreateXMLArgs: %v", err)
	}
	if !hasArg(args, "/Create") || !hasArgPair(args, "/TN", def.TaskName) || !hasArgPair(args, "/XML", "C:/ProgramData/Pieqi/task.xml") || !hasArg(args, "/F") {
		t.Fatalf("CreateXMLArgs = %#v", args)
	}
	if hasArg(args, "/RP") || hasArg(args, "/RU") {
		t.Fatalf("CreateXMLArgs should not contain password/user switches: %#v", args)
	}
	for _, badPath := range []string{"", "relative/task.xml", "C:/ProgramData/Pieqi/*.xml", "C:/ProgramData/Pieqi/task.xml" + string([]byte{10})} {
		if _, err := def.CreateXMLArgs(badPath); err == nil {
			t.Fatalf("CreateXMLArgs(%q) should fail", badPath)
		}
	}
}

func TestStartupFolderFallbackPlanOnlyNotDefaultNoRunKey(t *testing.T) {
	if RecommendedAutostartMechanism != MechanismScheduledTask {
		t.Fatalf("recommended mechanism = %s", RecommendedAutostartMechanism)
	}
	if FallbackAutostartMechanism != MechanismStartupFolder {
		t.Fatalf("fallback mechanism = %s", FallbackAutostartMechanism)
	}
	spec := AutostartSpec{
		User:           wsTestUser,
		Mechanism:      MechanismStartupFolder,
		ExecutablePath: wsTestExe,
		ConfigPath:     wsTestConfig,
		DelayedStart:   true,
	}
	appData := "C:/Users/tester/AppData/Roaming"
	plan, err := PlanStartupFolderFallback(spec, wsTestUser, appData, "interactive")
	if err != nil {
		t.Fatalf("PlanStartupFolderFallback: %v", err)
	}
	if plan.Mechanism != MechanismStartupFolder || plan.User != wsTestUser || plan.IsDefault || plan.FallbackFor != MechanismScheduledTask || !plan.RequiresMaterialization {
		t.Fatalf("unexpected fallback plan: %+v", plan)
	}
	if plan.TargetPath != wsTestExe || plan.ActionArguments != `run --config "`+wsTestConfig+`"` {
		t.Fatalf("fallback action = %q / %q", plan.TargetPath, plan.ActionArguments)
	}
	if !strings.Contains(plan.CommandLine, `"`+wsTestExe+`" run --config "`+wsTestConfig+`"`) {
		t.Fatalf("fallback command line = %q", plan.CommandLine)
	}
	if !strings.Contains(plan.StartupDir, "Microsoft") || !strings.HasSuffix(plan.StartupDir, "Startup") || !strings.HasSuffix(plan.ShortcutPath, ".lnk") {
		t.Fatalf("fallback paths = %q / %q", plan.StartupDir, plan.ShortcutPath)
	}
	if !strings.HasPrefix(plan.ShortcutName, "PieqiSandboxd-") {
		t.Fatalf("shortcut name = %q", plan.ShortcutName)
	}
	blob := strings.ToLower(plan.StartupDir + " " + plan.ShortcutPath + " " + strings.Join(plan.Notes, " "))
	for _, forbidden := range []string{"currentversion", "hkcu", "hkey_", "/run/", "localsystem"} {
		if strings.Contains(blob, forbidden) {
			t.Fatalf("fallback plan contains forbidden %q: %q", forbidden, blob)
		}
	}

	// 空 mechanism 默认按显式 startup_folder 回退，但不改变全局默认推荐。
	emptyMech := spec
	emptyMech.Mechanism = ""
	if _, err := PlanStartupFolderFallback(emptyMech, wsTestUser, appData, ""); err != nil {
		t.Fatalf("empty mechanism fallback: %v", err)
	}

	// 计划不创建任何文件/目录。
	tmp := t.TempDir()
	noWriteAppData := filepath.Join(tmp, "AppData", "Roaming")
	if _, err := PlanStartupFolderFallback(spec, wsTestUser, noWriteAppData, "interactive"); err != nil {
		t.Fatalf("temp appData fallback: %v", err)
	}
	entries, err := os.ReadDir(tmp)
	if err != nil || len(entries) != 0 {
		t.Fatalf("fallback plan wrote files under temp dir: entries=%v err=%v", entries, err)
	}

	// RunKey 机制明确拒绝（禁止生成注册表 Run 默认路径）；非法路径/主体 fail-closed。
	bad := []struct {
		name string
		spec AutostartSpec
		app  string
		cur  string
		sess string
	}{
		{"run key", AutostartSpec{User: wsTestUser, Mechanism: MechanismRunKey, ExecutablePath: wsTestExe, ConfigPath: wsTestConfig}, appData, wsTestUser, ""},
		{"scheduled mechanism", wsTestSpec(), appData, wsTestUser, ""},
		{"relative appdata", spec, "Users/tester/AppData/Roaming", wsTestUser, ""},
		{"wildcard appdata", spec, "C:/Users/*/AppData/Roaming", wsTestUser, ""},
		{"newline appdata", spec, appData + string([]byte{10}), wsTestUser, ""},
		{"missing config", AutostartSpec{User: wsTestUser, Mechanism: MechanismStartupFolder, ExecutablePath: wsTestExe}, appData, wsTestUser, ""},
		{"extra args", AutostartSpec{User: wsTestUser, Mechanism: MechanismStartupFolder, ExecutablePath: wsTestExe, ConfigPath: wsTestConfig, Args: []string{"--background"}}, appData, wsTestUser, ""},
		{"system user", AutostartSpec{User: "SYSTEM", Mechanism: MechanismStartupFolder, ExecutablePath: wsTestExe, ConfigPath: wsTestConfig}, appData, wsTestUser, ""},
		{"non current", spec, appData, "other", ""},
		{"bad session", spec, appData, wsTestUser, "bad/session"},
	}
	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			err := func() error {
				_, err := PlanStartupFolderFallback(tc.spec, tc.cur, tc.app, tc.sess)
				return err
			}()
			if err == nil {
				t.Fatal("expected error")
			}
			if AutostartCodeOf(err) != AutostartCodeInvalidSpec {
				t.Fatalf("code=%q err=%v", AutostartCodeOf(err), err)
			}
			assertSanitizedError(t, err, wsTestExe, wsTestConfig, "C:/Users", "SYSTEM")
		})
	}
}

func newTaskStateFakeRunner() (*FakeCommandRunner, *bool, *bool) {
	fake := NewFakeCommandRunner()
	exists := false
	disabled := false
	fake.SetHandler(func(ctx context.Context, name string, args []string) (CommandOutput, error) {
		if name != "schtasks" || len(args) == 0 {
			return CommandOutput{ExitCode: 2}, nil
		}
		switch args[0] {
		case "/Query":
			if !exists {
				return CommandOutput{ExitCode: 1, Stderr: "not found"}, nil
			}
			return CommandOutput{ExitCode: 0, Stdout: wsTaskXMLFor(wsTestExe, wsTestConfig)}, nil
		case "/Create":
			exists = true
			return CommandOutput{ExitCode: 0}, nil
		case "/Change":
			if hasArg(args, "/DISABLE") {
				disabled = true
			} else {
				exists = true
			}
			return CommandOutput{ExitCode: 0}, nil
		case "/Delete":
			exists = false
			return CommandOutput{ExitCode: 0}, nil
		default:
			return CommandOutput{ExitCode: 2}, nil
		}
	})
	return fake, &exists, &disabled
}

func TestWindowsScheduledTaskAdapterWithLifecycleManager(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	fake, _, _ := newTaskStateFakeRunner()
	adapter := NewWindowsScheduledTaskAutostart(wsTestUser, fake)
	adapter.SessionID = "interactive"
	adapter.AllowSystemChanges = true
	probe := &FakeProbe{User: wsTestUser, PID: 100, Alive: map[int]bool{100: true}}
	m, err := NewManager(Options{
		RootDir:        root,
		Probe:          probe,
		Process:        NewFakeProcessController(),
		Autostart:      adapter,
		Now:            testNowFunc,
		ExecutablePath: wsTestExe,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer m.Close()

	if err := m.Install(); err != nil {
		t.Fatalf("Install: %v", err)
	}
	if err := m.EnableAutostart(ctx, wsTestSpec()); !errors.Is(err, ErrConsentRequired) {
		t.Fatalf("EnableAutostart without consent err=%v", err)
	}
	if fake.CallCount() != 0 {
		t.Fatalf("consent gate must not call adapter runner: %#v", fake.Calls())
	}
	if err := m.GrantConsent(ConsentVersion, testNow); err != nil {
		t.Fatalf("GrantConsent: %v", err)
	}
	if err := m.EnableAutostart(ctx, wsTestSpec()); err != nil {
		t.Fatalf("EnableAutostart after consent: %v", err)
	}
	st := m.State()
	if !st.AutostartRegistered || st.AutostartConfigPath != wsTestConfig || st.AutostartExecutable != wsTestExe {
		t.Fatalf("autostart state not persisted: %+v", st)
	}
	calls := fake.Calls()
	if len(calls) != 2 || !hasArg(calls[0].Args, "/Query") || !hasArg(calls[1].Args, "/Create") {
		t.Fatalf("enable sequence = %#v", calls)
	}

	// Repair 幂等重注册：已存在任务走 Change，不清 consent/状态。
	if err := m.Repair(ctx); err != nil {
		t.Fatalf("Repair: %v", err)
	}
	calls = fake.Calls()
	if len(calls) != 4 || !hasArg(calls[2].Args, "/Query") || !hasArg(calls[3].Args, "/Change") {
		t.Fatalf("repair reconcile sequence = %#v", calls)
	}
	if st := m.State(); !st.AutostartRegistered || st.State != StateInstalled {
		t.Fatalf("state after repair = %+v", st)
	}

	// 升级完成后的自启重注册同样走 Change；不启动真实进程。
	target := VersionInfo{Version: "0.2.0", ContractVersion: version.ContractVersion()}
	if err := m.Upgrade(ctx, target, 50*time.Millisecond); err != nil {
		t.Fatalf("Upgrade: %v", err)
	}
	calls = fake.Calls()
	if len(calls) != 6 || !hasArg(calls[4].Args, "/Query") || !hasArg(calls[5].Args, "/Change") {
		t.Fatalf("upgrade reconcile sequence = %#v", calls)
	}
	if st := m.State(); st.InstalledVersion != "0.2.0" || !st.AutostartRegistered {
		t.Fatalf("state after upgrade = %+v", st)
	}

	// 撤回同意自动注销（Delete）并清 persisted config path；未同意不能重注册。
	if err := m.RevokeConsent(ctx, 50*time.Millisecond); err != nil {
		t.Fatalf("RevokeConsent: %v", err)
	}
	calls = fake.Calls()
	if len(calls) != 8 || !hasArg(calls[6].Args, "/Query") || !hasArg(calls[7].Args, "/Delete") {
		t.Fatalf("revoke sequence = %#v", calls)
	}
	st = m.State()
	if st.State != StateConsentRequired || st.Consent != nil || st.AutostartRegistered || st.AutostartConfigPath != "" {
		t.Fatalf("state after revoke = %+v", st)
	}
	if err := m.EnableAutostart(ctx, wsTestSpec()); !errors.Is(err, ErrConsentRequired) {
		t.Fatalf("EnableAutostart after revoke err=%v", err)
	}
	if fake.CallCount() != 8 {
		t.Fatalf("revoked consent called runner: %#v", fake.Calls()[8:])
	}

	// 重新同意后可再注册；卸载自动注销（Delete）并清理状态。
	if err := m.GrantConsent(ConsentVersion, testNow); err != nil {
		t.Fatalf("re-GrantConsent: %v", err)
	}
	if err := m.EnableAutostart(ctx, wsTestSpec()); err != nil {
		t.Fatalf("re-EnableAutostart: %v", err)
	}
	if err := m.Uninstall(ctx, 50*time.Millisecond); err != nil {
		t.Fatalf("Uninstall: %v", err)
	}
	calls = fake.Calls()
	if len(calls) != 12 || !hasArg(calls[10].Args, "/Query") || !hasArg(calls[11].Args, "/Delete") {
		t.Fatalf("uninstall sequence = %#v", calls)
	}
	if st := m.State(); st.State != StateNotInstalled || st.AutostartRegistered {
		t.Fatalf("state after uninstall = %+v", st)
	}
}

func TestWindowsScheduledTaskAdapterManagerGateDefaultDenied(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	fake := NewFakeCommandRunner()
	adapter := NewWindowsScheduledTaskAutostart(wsTestUser, fake)
	probe := &FakeProbe{User: wsTestUser, PID: 100, Alive: map[int]bool{100: true}}
	m, err := NewManager(Options{
		RootDir:        root,
		Probe:          probe,
		Process:        NewFakeProcessController(),
		Autostart:      adapter,
		Now:            testNowFunc,
		ExecutablePath: wsTestExe,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer m.Close()
	if err := m.Install(); err != nil {
		t.Fatalf("Install: %v", err)
	}
	if err := m.GrantConsent(ConsentVersion, testNow); err != nil {
		t.Fatalf("GrantConsent: %v", err)
	}
	if err := m.EnableAutostart(ctx, wsTestSpec()); !errors.Is(err, ErrApplyRequiresInstaller) {
		t.Fatalf("default adapter gate err=%v", err)
	}
	if fake.CallCount() != 0 {
		t.Fatalf("default gate called runner: %#v", fake.Calls())
	}
	st := m.State()
	if st.State != StateInstalled || st.AutostartRegistered {
		t.Fatalf("state mutated under denied gate: %+v", st)
	}
}

func TestWindowsScheduledTaskAdapterSourceAuditNoDefaultSystemMutation(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("Glob: %v files=%v", err, files)
	}
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("ReadFile(%s): %v", f, err)
		}
		base := filepath.Base(f)
		src := string(data)
		lower := strings.ToLower(src)
		if strings.HasSuffix(base, "_test.go") {
			for _, forbidden := range []string{"os/" + "exec", "exec." + "command", "allowrealcommands" + ": true"} {
				if strings.Contains(lower, forbidden) {
					t.Fatalf("test source %s contains forbidden token %q", base, forbidden)
				}
			}
			continue
		}
		if strings.Contains(lower, "os/"+"exec") && base != "autostart_runner_exec.go" {
			t.Fatalf("non-test source %s imports os command exec outside gated real runner", base)
		}
		if base == "autostart_runner_exec.go" {
			if !strings.Contains(src, "AllowRealCommands") || !strings.Contains(src, "exec."+"CommandContext") {
				t.Fatal("real runner must define explicit AllowRealCommands gate around exec command context")
			}
			if strings.Index(src, "AllowRealCommands") > strings.Index(src, "exec."+"CommandContext") {
				t.Fatal("real runner gate must appear before exec command context")
			}
		}
		if base == "autostart_adapter.go" {
			for _, forbidden := range []string{
				"os/" + "exec",
				"os.writefile",
				"os.mkdirall",
				"os.create",
				"os.remove",
				"hkcu",
				"hkey_",
				"currentversion",
				"reg add",
				"reg.exe",
				"createservice",
				"sc.exe",
				"golang.org/x/sys",
				"func init(",
				"allowsystemchanges: true",
				"execcommandrunner",
			} {
				if strings.Contains(lower, forbidden) {
					t.Fatalf("adapter source %s contains forbidden token %q", base, forbidden)
				}
			}
		}
		if (base == "autostart_adapter.go" || base == "autostart_runner_exec.go") && strings.Contains(lower, "func init(") {
			t.Fatalf("%s must not register package init side effects", base)
		}
	}
	// 默认构造器不得启用系统修改或绑定真实 runner。
	adapter := NewWindowsScheduledTaskAutostart(wsTestUser, nil)
	if adapter.AllowSystemChanges || adapter.Runner != nil || adapter.Mechanism() != MechanismScheduledTask {
		t.Fatalf("default adapter not fail-closed: %+v", adapter)
	}
}
