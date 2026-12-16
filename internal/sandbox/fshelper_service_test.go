package sandbox

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestFsHelperService_RealProcessAllOpsAndFailClosed(t *testing.T) {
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
	outsideFile := filepath.Join(outside, "keep.txt")
	if err := os.WriteFile(outsideFile, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	plan := testFsHelperPlan(work)
	ctx := context.Background()
	tf, err := StartFsHelperTaskFilesystem(ctx, FsHelperTaskFilesystemOptions{
		TaskFilesystemOptions: TaskFilesystemOptions{Plan: plan, TaskID: "t1", Attempt: 1},
		Exe:                   os.Args[0],
		Args:                  []string{"-test.run=^TestFsHelperChildServer$", "--", "child-server"},
		HostEnv:               append([]string(nil), os.Environ()...),
		CallTimeout:           15 * time.Second,
	})
	if err != nil {
		t.Fatalf("start helper-backed TaskFilesystem: %v", err)
	}
	defer func() { _ = tf.Close() }()
	if !tf.IsFsHelperBacked() {
		t.Fatal("TaskFilesystem from StartFsHelperTaskFilesystem must be fs-helper-backed")
	}
	if tf.HelperPID() <= 0 {
		t.Fatalf("helper pid=%d, want >0", tf.HelperPID())
	}

	// WriteFile：EnsureDir 建多级父目录 + PutFile 新建文件，均在 helper 子进程内完成。
	target := filepath.Join(work, "sub", "deep", "a.txt")
	if _, err := tf.WriteFile(ctx, target, []byte("v1")); err != nil {
		t.Fatalf("WriteFile create: %v", err)
	}
	if b, _ := os.ReadFile(target); string(b) != "v1" {
		t.Fatalf("content=%q want v1", string(b))
	}
	// 已存在文件覆盖写。
	if _, err := tf.WriteFile(ctx, target, []byte("v2")); err != nil {
		t.Fatalf("WriteFile overwrite: %v", err)
	}
	if b, _ := os.ReadFile(target); string(b) != "v2" {
		t.Fatalf("content=%q want v2", string(b))
	}
	// ValidateDelete 走 validate_write 窄请求。
	if err := tf.ValidateDelete(ctx, target); err != nil {
		t.Fatalf("ValidateDelete: %v", err)
	}
	// Rename 带目标路径并校验源/目标父目录句柄。
	moved := filepath.Join(work, "moved.txt")
	if err := tf.Rename(ctx, target, moved); err != nil {
		t.Fatalf("Rename: %v", err)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("rename source still exists: %v", err)
	}
	if b, _ := os.ReadFile(moved); string(b) != "v2" {
		t.Fatalf("moved content=%q want v2", string(b))
	}
	// Delete 走 delete 窄请求。
	if err := tf.Delete(ctx, moved); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := os.Stat(moved); !os.IsNotExist(err) {
		t.Fatalf("delete target still exists: %v", err)
	}
	// DeleteTree 逐项经 helper 删除目录树与根目录。
	tree := filepath.Join(work, "tree")
	if err := os.MkdirAll(filepath.Join(tree, "nested"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tree, "nested", "f.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tree, "g.txt"), []byte("y"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := tf.DeleteTree(ctx, tree); err != nil {
		t.Fatalf("DeleteTree: %v", err)
	}
	if _, err := os.Stat(tree); !os.IsNotExist(err) {
		t.Fatalf("tree still exists: %v", err)
	}
	// 租约内 .git 指针/元数据仍被 helper 服务拒绝（禁止路径不落盘）。
	gitCfg := filepath.Join(work, ".git", "config")
	if _, err := tf.WriteFile(ctx, gitCfg, []byte("evil")); !IsFsRejectionCode(err, ReasonForbiddenGitPointer) {
		t.Fatalf(".git write err=%v, want %s", err, ReasonForbiddenGitPointer)
	}
	if _, err := os.Stat(gitCfg); !os.IsNotExist(err) {
		t.Fatalf(".git/config created despite rejection: %v", err)
	}

	// 直接经 FsHelperService 验证租约外拒绝（跨进程 helper 数值校验）且不落盘。
	svc, err := StartFsHelperService(ctx, os.Args[0], []string{"-test.run=^TestFsHelperChildServer$", "--", "child-server"},
		FsHelperProcessOptions{HostEnv: append([]string(nil), os.Environ()...)}, 15*time.Second)
	if err != nil {
		t.Fatalf("start FsHelperService: %v", err)
	}
	defer func() { _ = svc.Close() }()
	req := ValidateWriteRequest{
		Plan: plan, LeaseID: "lease-write", Operation: OperationWrite,
		RequestedPath: outsideFile, TaskID: "t1", Attempt: 1, Principal: AttemptPrincipal("t1", 1),
	}
	if _, rej := svc.ValidateWrite(ctx, req); rej == nil || rej.Code != FsCodeOutOfLease {
		t.Fatalf("outside ValidateWrite rej=%+v, want %s", rej, FsCodeOutOfLease)
	}
	if err := svc.WriteFile(ctx, req, []byte("hacked")); !IsFsRejectionCode(err, FsCodeOutOfLease) {
		t.Fatalf("outside WriteFile err=%v, want %s", err, FsCodeOutOfLease)
	}
	if b, _ := os.ReadFile(outsideFile); string(b) != "keep" {
		t.Fatalf("outside file modified: %q", string(b))
	}
	// 租约外 EnsureDir/PutFile 同样拒绝。
	if _, rej := svc.PutFile(ctx, req, []byte("x")); rej == nil || rej.Code != FsCodeOutOfLease {
		t.Fatalf("outside PutFile rej=%+v, want %s", rej, FsCodeOutOfLease)
	}
}

func scriptedHelperReq(t *testing.T, work string) (ValidateWriteRequest, LeasePlan) {
	t.Helper()
	plan := testFsHelperPlan(work)
	return ValidateWriteRequest{
		Plan: plan, LeaseID: "lease-write", Operation: OperationWrite,
		RequestedPath: filepath.Join(work, "a.txt"), TaskID: "t1", Attempt: 1,
	}, plan
}

func TestFsHelperService_ProtocolErrorAndTimeoutFailClosed(t *testing.T) {
	ctx := context.Background()
	work := t.TempDir()
	req, _ := scriptedHelperReq(t, work)

	// 协议错误：helper 返回非法 JSON 帧 → protocol_error；后续调用保持 fail-closed。
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	go func() {
		_, _ = ReadFsHelperRequest(inR)
		_ = WriteFsHelperFrame(outW, []byte("not-json"))
		_ = outW.Close()
	}()
	svc := NewFsHelperService(NewFsHelperStreamClient(outR, inW), 0)
	if _, rej := svc.ValidateWrite(ctx, req); rej == nil || rej.Code != FsHelperCodeProtocolError {
		t.Fatalf("protocol error rej=%+v, want %s", rej, FsHelperCodeProtocolError)
	}
	if _, rej := svc.ValidateWrite(ctx, req); rej == nil || rej.Code != FsHelperCodeProtocolError {
		t.Fatalf("after protocol error rej=%+v, want persistent %s", rej, FsHelperCodeProtocolError)
	}
	_ = inW.Close()
	_ = inR.Close()
	_ = outR.Close()
	_ = outW.Close()
	_ = svc.Close()

	// 超时：helper 读走请求但不响应 → callTimeout 触发 abort 并 fail-closed，不挂死。
	inR2, inW2 := io.Pipe()
	outR2, outW2 := io.Pipe()
	release := make(chan struct{})
	go func() {
		_, _ = ReadFsHelperRequest(inR2)
		<-release
		_ = outW2.Close()
	}()
	svc2 := NewFsHelperService(NewFsHelperStreamClient(outR2, inW2), 120*time.Millisecond)
	start := time.Now()
	_, rej := svc2.ValidateWrite(ctx, req)
	if rej == nil || rej.Code != FsCodeHelperUnavailable {
		t.Fatalf("timeout rej=%+v, want %s", rej, FsCodeHelperUnavailable)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("timeout took too long: %v", elapsed)
	}
	if _, rej := svc2.ValidateWrite(ctx, req); rej == nil || rej.Code != FsCodeHelperUnavailable {
		t.Fatalf("after timeout rej=%+v, want persistent %s", rej, FsCodeHelperUnavailable)
	}
	close(release)
	_ = inW2.Close()
	_ = inR2.Close()
	_ = outR2.Close()
	_ = outW2.Close()
	_ = svc2.Close()
}

func TestFsHelperService_CrashAndMissingFailClosed(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows same-handle FilesystemService implementation required")
	}
	ctx := context.Background()
	base := t.TempDir()
	work := filepath.Join(base, "work")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	plan := testFsHelperPlan(work)
	req := ValidateWriteRequest{
		Plan: plan, LeaseID: "lease-write", Operation: OperationWrite,
		RequestedPath: filepath.Join(work, "a.txt"), TaskID: "t1", Attempt: 1,
	}
	if err := os.WriteFile(req.RequestedPath, []byte("orig"), 0o644); err != nil {
		t.Fatal(err)
	}

	// helper 缺失：启动失败。
	if _, err := StartFsHelperService(ctx, filepath.Join(base, "no-such-helper.exe"), nil, FsHelperProcessOptions{}, time.Second); err == nil {
		t.Fatal("missing helper exe must fail")
	}
	// 服务缺失/客户端为 nil：fail-closed。
	if _, rej := NewFsHelperService(nil, 0).ValidateWrite(ctx, req); rej == nil || rej.Code != FsCodeHelperUnavailable {
		t.Fatalf("nil client rej=%+v, want %s", rej, FsCodeHelperUnavailable)
	}

	// helper 崩溃：请求失败 fail-closed，不回落同进程/裸写；后续调用保持不可用。
	svc, err := StartFsHelperService(ctx, os.Args[0], []string{"-test.run=^TestFsHelperChildServer$", "--", "child-server"},
		FsHelperProcessOptions{HostEnv: append([]string(nil), os.Environ()...)}, 10*time.Second)
	if err != nil {
		t.Fatalf("start helper: %v", err)
	}
	defer func() { _ = svc.Close() }()
	if _, rej := svc.ValidateWrite(ctx, req); rej != nil {
		t.Fatalf("initial validate failed: %+v", rej)
	}
	proc, err := os.FindProcess(svc.PID())
	if err != nil {
		t.Fatalf("find helper pid %d: %v", svc.PID(), err)
	}
	if err := proc.Kill(); err != nil {
		t.Fatalf("kill helper: %v", err)
	}
	time.Sleep(100 * time.Millisecond)
	if err := svc.WriteFile(ctx, req, []byte("hacked")); !IsFsRejectionCode(err, FsCodeHelperUnavailable) {
		t.Fatalf("after crash err=%v, want %s", err, FsCodeHelperUnavailable)
	}
	if b, _ := os.ReadFile(req.RequestedPath); string(b) != "orig" {
		t.Fatalf("crashed helper modified file via fallback: %q", string(b))
	}
	if err := svc.Delete(ctx, ValidateWriteRequest{Plan: plan, LeaseID: "lease-delete", Operation: OperationDelete,
		RequestedPath: req.RequestedPath, TaskID: "t1", Attempt: 1}); !IsFsRejectionCode(err, FsCodeHelperUnavailable) {
		t.Fatalf("subsequent call err=%v, want persistent %s", err, FsCodeHelperUnavailable)
	}

	// 同进程 FilesystemService 不得被标为 helper-backed。
	same := NewTaskFilesystem(TaskFilesystemOptions{Service: NewFilesystemService(), Plan: plan, TaskID: "t1", Attempt: 1})
	if same.IsFsHelperBacked() {
		t.Fatal("same-process FilesystemService must not be fs-helper-backed")
	}
}
