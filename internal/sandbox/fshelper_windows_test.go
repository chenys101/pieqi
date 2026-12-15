//go:build windows

package sandbox

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/windows"
)

// TestRestrictedAttemptToken_CreateAndClose Windows 下最小验证 CreateRestrictedToken。
// 当前权限不足（如受限办公环境拒绝）时 skip 并写明原因，不触碰系统账户/权限。
func TestRestrictedAttemptToken_CreateAndClose(t *testing.T) {
	tok, err := NewRestrictedAttemptToken("task-1", 1)
	if err != nil {
		if errors.Is(err, syscall.ERROR_ACCESS_DENIED) || errors.Is(err, windows.ERROR_PRIVILEGE_NOT_HELD) ||
			strings.Contains(strings.ToLower(err.Error()), "access is denied") ||
			strings.Contains(strings.ToLower(err.Error()), "privilege") {
			t.Skipf("insufficient privilege for CreateRestrictedToken (skipped, no machine changes): %v", err)
		}
		t.Fatalf("NewRestrictedAttemptToken: %v", err)
	}
	if !tok.Valid() {
		t.Fatal("new restricted token must be valid")
	}
	if tok.TaskID() != "task-1" || tok.Attempt() != 1 || tok.Principal() != "attempt:task-1:1" {
		t.Fatalf("token identity wrong: task=%q attempt=%d principal=%q",
			tok.TaskID(), tok.Attempt(), tok.Principal())
	}
	// 非法身份构造应拒绝。
	if _, err := NewRestrictedAttemptToken("", 1); err == nil {
		t.Fatal("empty task id must be rejected")
	}
	if err := tok.Close(); err != nil {
		t.Fatalf("close token: %v", err)
	}
	if tok.Valid() {
		t.Fatal("closed token must be invalid")
	}
	if err := tok.Close(); err != nil {
		t.Fatalf("double close token: %v", err)
	}
}

// TestFsHelperServer_WindowsNarrowOpsAndHandleCleanup 走独立子进程端到端验证窄接口操作与越界拒绝。
func TestFsHelperServer_WindowsNarrowOpsAndHandleCleanup(t *testing.T) {
	base := t.TempDir()
	work := filepath.Join(base, "work")
	outside := filepath.Join(base, "outside")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	plan := testFsHelperPlan(work)
	src := filepath.Join(work, "a.txt")
	dst := filepath.Join(work, "b.txt")
	created := filepath.Join(work, "created.txt")
	outsideFile := filepath.Join(outside, "o.txt")
	if err := os.WriteFile(src, []byte("orig"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outsideFile, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}

	dump := filepath.Join(base, "env.txt")
	args := []string{"-test.run=^TestFsHelperChildServer$", "--", "child-server", dump}
	c, err := StartFsHelperProcess(context.Background(), os.Args[0], args, FsHelperProcessOptions{
		HostEnv: append([]string(nil), os.Environ()...),
	})
	if err != nil {
		t.Fatalf("start helper: %v", err)
	}
	defer func() { _ = c.Close() }()

	// validate_write（租约内）成功并清理句柄。
	resp, err := c.Call(context.Background(), FsHelperRequest{
		ID: "v1", Op: FsHelperOpValidateWrite, Plan: plan, LeaseID: "lease-write",
		Operation: OperationWrite, RequestedPath: src,
	})
	if err != nil || !resp.OK || resp.Result == nil || !sameResolvedPath(resp.Result.CanonicalPath, src) {
		t.Fatalf("validate_write resp=%+v err=%v", resp, err)
	}
	// write_file 租约内成功。
	resp, err = c.Call(context.Background(), FsHelperRequest{
		ID: "w1", Op: FsHelperOpWriteFile, Plan: plan, LeaseID: "lease-write",
		Operation: OperationWrite, RequestedPath: src, Content: []byte("updated"),
	})
	if err != nil || !resp.OK {
		t.Fatalf("write_file resp=%+v err=%v", resp, err)
	}
	if b, _ := os.ReadFile(src); string(b) != "updated" {
		t.Fatalf("src content=%q, want updated", string(b))
	}
	// 租约外写入拒绝（文件不变）。
	resp, err = c.Call(context.Background(), FsHelperRequest{
		ID: "o1", Op: FsHelperOpWriteFile, Plan: plan, LeaseID: "lease-write",
		Operation: OperationWrite, RequestedPath: outsideFile, Content: []byte("hacked"),
	})
	if err != nil || resp.OK || resp.Rejection == nil || resp.Rejection.Code != FsCodeOutOfLease {
		t.Fatalf("outside write resp=%+v err=%v, want out_of_lease", resp, err)
	}
	if b, _ := os.ReadFile(outsideFile); string(b) != "keep" {
		t.Fatalf("outside file modified: %q", string(b))
	}
	// create_file（带内容）。
	resp, err = c.Call(context.Background(), FsHelperRequest{
		ID: "c1", Op: FsHelperOpCreateFile, Plan: plan, LeaseID: "lease-write",
		Operation: OperationWrite, RequestedPath: created, Content: []byte("new-file"),
	})
	if err != nil || !resp.OK {
		t.Fatalf("create_file resp=%+v err=%v", resp, err)
	}
	if b, _ := os.ReadFile(created); string(b) != "new-file" {
		t.Fatalf("created content=%q, want new-file", string(b))
	}
	// rename（move 租约）。
	resp, err = c.Call(context.Background(), FsHelperRequest{
		ID: "r1", Op: FsHelperOpRename, Plan: plan, LeaseID: "lease-move",
		Operation: OperationMove, RequestedPath: created, DestinationPath: dst,
	})
	if err != nil || !resp.OK {
		t.Fatalf("rename resp=%+v err=%v", resp, err)
	}
	if _, err := os.Stat(created); !os.IsNotExist(err) {
		t.Fatalf("rename source still exists: %v", err)
	}
	if b, _ := os.ReadFile(dst); string(b) != "new-file" {
		t.Fatalf("rename dst content=%q", string(b))
	}
	// delete（delete 租约）。
	resp, err = c.Call(context.Background(), FsHelperRequest{
		ID: "d1", Op: FsHelperOpDelete, Plan: plan, LeaseID: "lease-delete",
		Operation: OperationDelete, RequestedPath: dst,
	})
	if err != nil || !resp.OK {
		t.Fatalf("delete resp=%+v err=%v", resp, err)
	}
	if _, err := os.Stat(dst); !os.IsNotExist(err) {
		t.Fatalf("delete target still exists: %v", err)
	}

	// 任意路径写 API / 任意 ACL/Principal 参数必须协议拒绝且不执行（直接走帧，不用 client 结构）。
	var badFrames bytes.Buffer
	_ = WriteFsHelperFrame(&badFrames, []byte(`{"id":"x1","op":"write_path","plan":{},"lease_id":"lease-write","operation":"write","requested_path":"`+escapeWinPath(outsideFile)+`","content":"aGFjaw=="}`))
	srv := NewFsHelperServer(NewFilesystemService())
	var badOut bytes.Buffer
	if err := srv.Serve(context.Background(), &badFrames, &badOut); err != nil {
		t.Fatalf("serve unknown op: %v", err)
	}
	badResp, err := ReadFsHelperResponse(&badOut)
	if err != nil || badResp.OK || badResp.Rejection == nil || badResp.Rejection.Code != FsCodeOperationNotAllowed {
		t.Fatalf("arbitrary path api resp=%+v err=%v", badResp, err)
	}
	if b, _ := os.ReadFile(outsideFile); string(b) != "keep" {
		t.Fatalf("outside file touched by arbitrary op: %q", string(b))
	}
}

func escapeWinPath(p string) string {
	return strings.ReplaceAll(p, `\`, `\\`)
}
