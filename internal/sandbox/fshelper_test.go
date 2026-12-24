package sandbox

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func testFsHelperPlan(work string) LeasePlan {
	return LeasePlan{Revision: 1, Grants: []LeaseGrant{
		{LeaseID: "lease-write", TaskID: "t1", Attempt: 1, Principal: AttemptPrincipal("t1", 1),
			Resource: Resource{Kind: "path", Value: work}, Operation: OperationWrite, PolicyVersion: "v5"},
		{LeaseID: "lease-delete", TaskID: "t1", Attempt: 1, Principal: AttemptPrincipal("t1", 1),
			Resource: Resource{Kind: "path", Value: work}, Operation: OperationDelete, PolicyVersion: "v5"},
		{LeaseID: "lease-move", TaskID: "t1", Attempt: 1, Principal: AttemptPrincipal("t1", 1),
			Resource: Resource{Kind: "path", Value: work}, Operation: OperationMove, PolicyVersion: "v5"},
	}}
}

func TestFsHelperProtocol_FrameRoundTripAndRejections(t *testing.T) {
	req := FsHelperRequest{
		ID: "r1", Op: FsHelperOpWriteFile,
		Plan:          testFsHelperPlan(filepath.Join(t.TempDir(), "work")),
		LeaseID:       "lease-write",
		Operation:     OperationWrite,
		RequestedPath: filepath.Join(t.TempDir(), "a.txt"),
		Content:       []byte("hello"),
		TaskID:        "t1", Attempt: 1,
	}
	var buf bytes.Buffer
	if err := WriteFsHelperRequest(&buf, req); err != nil {
		t.Fatalf("write request: %v", err)
	}
	got, err := ReadFsHelperRequest(&buf)
	if err != nil {
		t.Fatalf("read request: %v", err)
	}
	if got.ID != req.ID || got.Op != req.Op || got.LeaseID != req.LeaseID ||
		got.Operation != req.Operation || got.RequestedPath != req.RequestedPath ||
		string(got.Content) != "hello" || got.Plan.Revision != 1 || len(got.Plan.Grants) != 3 {
		t.Fatalf("roundtrip request mismatch: %+v", got)
	}

	resp := FsHelperResponse{
		ID: "r1", ProtocolVersion: FsHelperProtocolVersion, OK: false, Op: FsHelperOpWriteFile,
		Rejection: &FsRejection{Code: FsCodeOutOfLease, Detail: "outside", LeaseID: "lease-write"},
	}
	buf.Reset()
	if err := WriteFsHelperResponse(&buf, resp); err != nil {
		t.Fatalf("write response: %v", err)
	}
	gotResp, err := ReadFsHelperResponse(&buf)
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	if gotResp.OK || gotResp.Rejection == nil || gotResp.Rejection.Code != FsCodeOutOfLease ||
		gotResp.ProtocolVersion != FsHelperProtocolVersion {
		t.Fatalf("roundtrip response mismatch: %+v", gotResp)
	}

	// 空帧 / 超限帧 / 截断帧 → protocol error。
	for name, raw := range map[string][]byte{
		"empty":       {0, 0, 0, 0},
		"oversize":    {0x7f, 0xff, 0xff, 0xff},
		"truncated":   {0, 0, 0, 10, '{'},
		"junk header": nil,
	} {
		if raw == nil {
			continue
		}
		_, err := ReadFsHelperFrame(bytes.NewReader(raw))
		if err == nil {
			t.Errorf("%s frame must be rejected", name)
			continue
		}
		if name != "truncated" && !strings.Contains(err.Error(), FsHelperCodeProtocolError) {
			t.Errorf("%s err=%v, want protocol_error", name, err)
		}
	}

	// 严格解码：未知字段（acl/principal/path）与尾随数据拒绝。
	for name, payload := range map[string]string{
		"unknown principal": `{"op":"validate_write","principal":"host:admin"}`,
		"unknown acl":       `{"op":"write_file","acl":["allow"]}`,
		"arbitrary path":    `{"op":"write_file","path":"C:/tmp/x"}`,
		"trailing":          `{"op":"validate_write"}{"x":1}`,
		"not json":          `not-json`,
	} {
		_, err := DecodeFsHelperRequest([]byte(payload))
		if err == nil {
			t.Errorf("%s must be rejected", name)
			continue
		}
		var pe *FsHelperProtocolError
		if !errors.As(err, &pe) || pe.Code != FsHelperCodeProtocolError {
			t.Errorf("%s err=%v, want FsHelperProtocolError protocol_error", name, err)
		}
	}
}

func TestFsHelperServer_RejectsUnknownOpAndNonAbsolutePaths(t *testing.T) {
	base := t.TempDir()
	work := filepath.Join(base, "work")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	plan := testFsHelperPlan(work)
	target := filepath.Join(work, "a.txt")
	if err := os.WriteFile(target, []byte("orig"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 用内存流跑 Serve：未知 op / 相对路径 / 任意字段都结构化拒绝且不改文件。
	var in bytes.Buffer
	reqs := []FsHelperRequest{
		{ID: "op", Op: FsHelperOp("write"), Plan: plan, LeaseID: "lease-write", Operation: OperationWrite, RequestedPath: target},
		{ID: "rel", Op: FsHelperOpWriteFile, Plan: plan, LeaseID: "lease-write", Operation: OperationWrite, RequestedPath: "relative.txt"},
		{ID: "dst", Op: FsHelperOpWriteFile, Plan: plan, LeaseID: "lease-write", Operation: OperationWrite, RequestedPath: target, DestinationPath: target},
		{ID: "nolease", Op: FsHelperOpWriteFile, Plan: plan, LeaseID: "", Operation: OperationWrite, RequestedPath: target},
	}
	for _, r := range reqs {
		if err := WriteFsHelperRequest(&in, r); err != nil {
			t.Fatal(err)
		}
	}
	var out bytes.Buffer
	srv := NewFsHelperServer(NewFilesystemService())
	if err := srv.Serve(context.Background(), &in, &out); err != nil {
		t.Fatalf("serve: %v", err)
	}
	for i, wantCode := range []string{FsCodeOperationNotAllowed, FsCodeInvalidRequest, FsCodeInvalidRequest, FsCodeLeaseNotFound} {
		resp, err := ReadFsHelperResponse(&out)
		if err != nil {
			t.Fatalf("resp %d: %v", i, err)
		}
		if resp.OK || resp.Rejection == nil || resp.Rejection.Code != wantCode {
			t.Fatalf("resp %d = %+v, want rejection %s", i, resp, wantCode)
		}
	}
	if b, _ := os.ReadFile(target); string(b) != "orig" {
		t.Fatalf("target modified by rejected requests: %q", string(b))
	}

	// 未知字段帧：结构化 protocol_error 响应 + Serve fail-closed 返回 error。
	var bad bytes.Buffer
	payload := []byte(`{"id":"bad","op":"write_file","plan":{},"lease_id":"lease-write","operation":"write","requested_path":"` + strings.ReplaceAll(target, `\`, `\\`) + `","principal":"host:admin"}`)
	if err := WriteFsHelperFrame(&bad, payload); err != nil {
		t.Fatal(err)
	}
	var badOut bytes.Buffer
	err := srv.Serve(context.Background(), &bad, &badOut)
	if err == nil {
		t.Fatal("unknown-field request must fail closed")
	}
	resp, rerr := ReadFsHelperResponse(&badOut)
	if rerr != nil {
		t.Fatalf("read rejection response: %v", rerr)
	}
	if resp.OK || resp.Rejection == nil || resp.Rejection.Code != FsHelperCodeProtocolError {
		t.Fatalf("unknown-field resp=%+v, want protocol_error rejection", resp)
	}
	if b, _ := os.ReadFile(target); string(b) != "orig" {
		t.Fatalf("target modified by unknown-field request: %q", string(b))
	}
}

func TestFsHelperServer_WriteFileOutsideLeaseRejected(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows same-handle FilesystemService implementation required")
	}
	base := t.TempDir()
	work := filepath.Join(base, "work")
	outside := filepath.Join(base, "outside")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	outFile := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(outFile, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	plan := testFsHelperPlan(work)
	var in bytes.Buffer
	if err := WriteFsHelperRequest(&in, FsHelperRequest{
		ID: "outside", Op: FsHelperOpWriteFile, Plan: plan, LeaseID: "lease-write",
		Operation: OperationWrite, RequestedPath: outFile, Content: []byte("hacked"),
	}); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	srv := NewFsHelperServer(NewFilesystemService())
	if err := srv.Serve(context.Background(), &in, &out); err != nil {
		t.Fatalf("serve: %v", err)
	}
	resp, err := ReadFsHelperResponse(&out)
	if err != nil {
		t.Fatal(err)
	}
	if resp.OK || resp.Rejection == nil || resp.Rejection.Code != FsCodeOutOfLease {
		t.Fatalf("outside write resp=%+v, want out_of_lease", resp)
	}
	if b, _ := os.ReadFile(outFile); string(b) != "keep" {
		t.Fatalf("outside file modified: %q", string(b))
	}
}

func TestFsHelperEnv_ExplicitWhitelistNoHostSecrets(t *testing.T) {
	host := []string{
		`SystemRoot=C:\Windows`,
		`ComSpec=C:\Windows\System32\cmd.exe`,
		`PATH=C:\host\bin`,
		`HOME=C:\Users\x`,
		`PIEQI_HOME=C:\Users\x\.pieqi`,
		`PIEQI_HOOK_TOKEN=secret-hook`,
		`PIEQI_TUNNEL_CREDENTIAL=secret-tunnel`,
		`ANTHROPIC_API_KEY=secret-anthropic`,
		`HTTP_PROXY=http://127.0.0.1:7890`,
		`GITHUB_TOKEN=secret-gh`,
		`CUSTOM_SECRET=secret-custom`,
	}
	got := FsHelperEnv(host)
	joined := strings.Join(got, "\n")
	for _, forbidden := range []string{
		"PIEQI_", "secret-hook", "secret-tunnel", "secret-anthropic", "secret-gh",
		"secret-custom", "PATH=", "HOME=", "HTTP_PROXY=", "ANTHROPIC_API_KEY",
	} {
		if strings.Contains(joined, forbidden) {
			t.Errorf("helper env leaked %q: %v", forbidden, got)
		}
	}
	if !strings.Contains(joined, `SystemRoot=C:\Windows`) || !strings.Contains(joined, `ComSpec=C:\Windows\System32\cmd.exe`) {
		t.Errorf("helper env missing system allowlist entries: %v", got)
	}
	// 只保留白名单键。
	allowed := map[string]bool{"systemroot": true, "comspec": true, "pathext": true, "windir": true, "os": true, "systemdrive": true, "number_of_processors": true, "processor_architecture": true}
	for _, kv := range got {
		k := strings.ToLower(strings.SplitN(kv, "=", 2)[0])
		if !allowed[k] {
			t.Errorf("unexpected env key %q in helper env", k)
		}
	}
}

// TestFsHelperChildServer 是子进程探针：以最小 env 由测试二进制自身充当 helper 服务端。
// mode=child-server 运行 helper 帧服务；mode=env-dump 仅写出自身 env 后退出（基线对照用）。
func TestFsHelperChildServer(t *testing.T) {
	args := os.Args
	idx := -1
	for i, a := range args {
		if a == "--" {
			idx = i
			break
		}
	}
	if idx < 0 || idx+1 >= len(args) {
		t.Skip("fs-helper child probe")
	}
	mode := args[idx+1]
	if mode != "child-server" && mode != "env-dump" {
		t.Skip("fs-helper child probe")
	}
	if idx+2 < len(args) {
		dumpPath := args[idx+2]
		if err := os.WriteFile(dumpPath, []byte(strings.Join(os.Environ(), "\n")), 0o600); err != nil {
			os.Exit(3)
		}
	}
	if mode == "env-dump" {
		os.Exit(0)
	}
	srv := NewFsHelperServer(NewFilesystemService())
	if err := srv.Serve(context.Background(), os.Stdin, os.Stdout); err != nil {
		os.Exit(4)
	}
	os.Exit(0)
}

// harnessInjectedEnvKeys 探测执行环境（进程创建钩子/沙箱宿主）强制注入到每个子进程的环境键。
// 这类注入不受 FsHelperEnv 控制；先以显式空 env 启动对照子进程采集基线，测试只放行这些键，
// 其余非白名单键仍严格失败（干净机器上基线为空，断言与原先一致）。
func harnessInjectedEnvKeys(t *testing.T, base string) map[string]bool {
	t.Helper()
	dump := filepath.Join(base, "baseline-env.txt")
	cmd := exec.Command(os.Args[0], "-test.run=^TestFsHelperChildServer$", "--", "env-dump", dump)
	cmd.Env = []string{}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("baseline env child: %v\n%s", err, out)
	}
	keys := map[string]bool{}
	b, err := os.ReadFile(dump)
	if err != nil {
		return keys
	}
	for _, line := range strings.Split(string(b), "\n") {
		if line == "" || strings.HasPrefix(line, "=") {
			continue
		}
		key := strings.ToLower(strings.SplitN(line, "=", 2)[0])
		if key != "" {
			keys[key] = true
		}
	}
	return keys
}

func TestFsHelperProcess_EnvIsolationRoundTripAndCleanup(t *testing.T) {
	base := t.TempDir()
	dumpPath := filepath.Join(base, "child-env.txt")
	injectedKeys := harnessInjectedEnvKeys(t, base)
	hostEnv := append([]string(nil), os.Environ()...)
	hostEnv = append(hostEnv,
		"PIEQI_HOOK_TOKEN=secret-hook-token",
		"PIEQI_HOME="+filepath.Join(base, "fake-home"),
		"ANTHROPIC_API_KEY=secret-anthropic-key",
		"PIEQI_TUNNEL_CREDENTIAL=secret-tunnel-cred",
		"CUSTOM_SECRET=secret-custom-value",
	)
	args := []string{"-test.run=^TestFsHelperChildServer$", "--", "child-server", dumpPath}
	c, err := StartFsHelperProcess(context.Background(), os.Args[0], args, FsHelperProcessOptions{HostEnv: hostEnv})
	if err != nil {
		t.Fatalf("start helper: %v", err)
	}
	if c.PID() <= 0 {
		t.Fatalf("helper pid=%d, want >0", c.PID())
	}
	if runtime.GOOS == "windows" {
		if c.cmd == nil || c.cmd.SysProcAttr == nil || !c.cmd.SysProcAttr.HideWindow ||
			c.cmd.SysProcAttr.CreationFlags&0x08000000 == 0 {
			t.Fatalf("fs-helper cmd must set HideWindow + CREATE_NO_WINDOW: %+v", c.cmd)
		}
	}

	work := filepath.Join(base, "work")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(work, "a.txt")
	if err := os.WriteFile(target, []byte("orig"), 0o644); err != nil {
		t.Fatal(err)
	}
	req := FsHelperRequest{
		ID: "p1", Op: FsHelperOpWriteFile, Plan: testFsHelperPlan(work),
		LeaseID: "lease-write", Operation: OperationWrite, RequestedPath: target,
		Content: []byte("via-subprocess"),
	}
	resp, err := c.Call(context.Background(), req)
	if err != nil {
		_ = c.Close()
		t.Fatalf("call helper: %v", err)
	}
	if runtime.GOOS == "windows" {
		if !resp.OK {
			_ = c.Close()
			t.Fatalf("write via helper rejected: %+v", resp)
		}
		if b, _ := os.ReadFile(target); string(b) != "via-subprocess" {
			_ = c.Close()
			t.Fatalf("target content=%q, want via-subprocess", string(b))
		}
	} else if resp.OK || resp.Rejection == nil {
		_ = c.Close()
		t.Fatalf("non-Windows helper must reject with structured rejection: %+v", resp)
	}

	// 子进程实际 env 只含白名单系统键，无宿主秘密/PIEQI_*。
	dump, err := os.ReadFile(dumpPath)
	if err != nil {
		_ = c.Close()
		t.Fatalf("read child env dump: %v", err)
	}
	envDump := string(dump)
	for _, forbidden := range []string{
		"PIEQI_HOOK_TOKEN", "secret-hook-token", "PIEQI_HOME", "ANTHROPIC_API_KEY",
		"secret-anthropic-key", "PIEQI_TUNNEL_CREDENTIAL", "CUSTOM_SECRET", "HTTP_PROXY", "GITHUB_TOKEN",
	} {
		if strings.Contains(envDump, forbidden) {
			_ = c.Close()
			t.Fatalf("child env leaked %q:\n%s", forbidden, envDump)
		}
	}
	for _, line := range strings.Split(envDump, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		key := strings.ToLower(strings.SplitN(line, "=", 2)[0])
		key = strings.TrimLeft(key, "=")
		switch key {
		case "systemroot", "windir", "comspec", "pathext", "os", "systemdrive",
			"number_of_processors", "processor_architecture":
		default:
			if strings.HasPrefix(strings.ToUpper(line), "=") {
				continue // Windows 每盘符 CWD 隐藏变量
			}
			if injectedKeys[key] {
				continue // 执行环境强制注入（如 LSBOX_*），非 FsHelperEnv 透传
			}
			_ = c.Close()
			t.Fatalf("unexpected child env key %q in %q", key, line)
		}
	}

	// Close 清理：幂等、进程已回收、后续 Call 拒绝。
	if err := c.Close(); err != nil {
		t.Fatalf("close helper: %v", err)
	}
	if err := c.Close(); err != nil {
		t.Fatalf("second close: %v", err)
	}
	if c.cmd == nil || c.cmd.ProcessState == nil {
		t.Fatal("helper process not waited/reaped on Close")
	}
	if _, err := c.Call(context.Background(), req); err == nil {
		t.Fatal("call after close must fail")
	}
	// helper 返回的句柄应已关闭：目标文件可正常删除/重写。
	if runtime.GOOS == "windows" {
		if err := os.Remove(target); err != nil {
			t.Fatalf("remove after helper ops (handle leak?): %v", err)
		}
	}
}

func TestFsHelperProtocol_FixedSizeHeader(t *testing.T) {
	var buf bytes.Buffer
	if err := WriteFsHelperFrame(&buf, []byte(`{"ok":true}`)); err != nil {
		t.Fatal(err)
	}
	b := buf.Bytes()
	if len(b) < 4 || binary.BigEndian.Uint32(b[:4]) != uint32(len(b)-4) {
		t.Fatalf("bad frame header: %x", b)
	}
	payload, err := ReadFsHelperFrame(&buf)
	if err != nil || !json.Valid(payload) {
		t.Fatalf("payload=%q err=%v", payload, err)
	}
	// EOF 应返回 io.EOF（正常关闭）。
	if _, err := ReadFsHelperFrame(&buf); !errors.Is(err, io.EOF) {
		t.Fatalf("eof err=%v, want io.EOF", err)
	}
}
