//go:build windows

package sandbox

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestTaskFilesystem_WindowsRealServiceWriteEnsureDirDelete(t *testing.T) {
	ctx := context.Background()
	base := t.TempDir()
	work := filepath.Join(base, "work")
	outside := filepath.Join(base, "outside")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	tf := NewTaskFilesystem(TaskFilesystemOptions{
		Service: NewFilesystemService(), Plan: taskFSPlan(work), TaskID: "t1", Attempt: 1,
	})
	target := filepath.Join(work, "sub", "deep", "a.txt")
	canon, err := tf.WriteFile(ctx, target, []byte("first"))
	if err != nil {
		t.Fatalf("WriteFile nested: %v", err)
	}
	if !sameResolvedPath(canon, target) {
		t.Fatalf("canonical=%q want %q", canon, target)
	}
	if got, err := os.ReadFile(target); err != nil || string(got) != "first" {
		t.Fatalf("content=%q err=%v", got, err)
	}
	// 覆盖已存在文件仍走 ValidateWrite + 同句柄写。
	if _, err := tf.WriteFile(ctx, target, []byte("second")); err != nil {
		t.Fatalf("WriteFile overwrite: %v", err)
	}
	if got, _ := os.ReadFile(target); string(got) != "second" {
		t.Fatalf("content=%q want second", got)
	}
	// EnsureDir 幂等，且对已存在文件路径拒绝。
	if err := tf.EnsureDir(ctx, filepath.Join(work, "sub", "deep")); err != nil {
		t.Fatalf("EnsureDir existing: %v", err)
	}
	if err := tf.EnsureDir(ctx, target); err == nil {
		t.Fatal("EnsureDir on existing file must be rejected")
	}
	// 租约外目标拒绝且不落盘。
	outsideFile := filepath.Join(outside, "keep.txt")
	if err := os.WriteFile(outsideFile, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := tf.WriteFile(ctx, outsideFile, []byte("hacked")); !IsFsRejectionCode(err, FsCodeOutOfLease) {
		t.Fatalf("outside write err=%v, want %s", err, FsCodeOutOfLease)
	}
	if got, _ := os.ReadFile(outsideFile); string(got) != "keep" {
		t.Fatalf("outside file modified: %q", got)
	}
	// Delete 经服务。
	if err := tf.Delete(ctx, target); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("deleted target still exists: %v", err)
	}
	// 删除不存在目标返回结构化 not_found。
	if err := tf.Delete(ctx, target); !IsFsRejectionCode(err, FsCodeNotFound) {
		t.Fatalf("delete missing err=%v, want %s", err, FsCodeNotFound)
	}
}

func TestTaskFilesystem_WindowsRealServiceDeleteTree(t *testing.T) {
	ctx := context.Background()
	base := t.TempDir()
	work := filepath.Join(base, "work")
	outside := filepath.Join(base, "outside")
	tree := filepath.Join(work, "tree")
	if err := os.MkdirAll(filepath.Join(tree, "sub", "deep"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tree, "a.txt"), []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tree, "sub", "deep", "b.txt"), []byte("b"), 0o644); err != nil {
		t.Fatal(err)
	}
	outsideFile := filepath.Join(outside, "keep.txt")
	if err := os.WriteFile(outsideFile, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	// taskFSPlan only grants work; outside must remain untouched.
	tf := NewTaskFilesystem(TaskFilesystemOptions{
		Service: NewFilesystemService(), Plan: taskFSPlan(work), TaskID: "t1", Attempt: 1,
	})
	if err := tf.DeleteTree(ctx, tree); err != nil {
		t.Fatalf("DeleteTree: %v", err)
	}
	if _, err := os.Stat(tree); !os.IsNotExist(err) {
		t.Fatalf("tree still exists after DeleteTree: %v", err)
	}
	if _, err := os.Stat(filepath.Join(work, "sub")); !os.IsNotExist(err) {
		t.Fatalf("sub still exists: %v", err)
	}
	if _, err := os.Stat(outsideFile); err != nil {
		t.Fatalf("outside file removed: %v", err)
	}
}

func TestFilesystemService_PutFileAndEnsureDirRequestValidation(t *testing.T) {
	base, work, _, plan, svc := setupFSWindows(t)
	ctx := context.Background()
	req := ValidateWriteRequest{Plan: plan, LeaseID: "lease-delete", Operation: OperationDelete,
		RequestedPath: filepath.Join(work, "a.txt")}
	if _, rej := svc.PutFile(ctx, req, []byte("x")); rej == nil || rej.Code != FsCodeOperationNotAllowed {
		t.Fatalf("PutFile with delete lease rej=%+v, want %s", rej, FsCodeOperationNotAllowed)
	}
	if rej := svc.EnsureDir(ctx, req); rej == nil || rej.Code != FsCodeOperationNotAllowed {
		t.Fatalf("EnsureDir with delete lease rej=%+v, want %s", rej, FsCodeOperationNotAllowed)
	}
	// 空/越界路径拒绝。
	bad := ValidateWriteRequest{Plan: plan, LeaseID: "lease-write", Operation: OperationWrite,
		RequestedPath: filepath.Join(base, "outside-dir")}
	if rej := svc.EnsureDir(ctx, bad); rej == nil || rej.Code != FsCodeOutOfLease {
		t.Fatalf("EnsureDir outside lease rej=%+v, want %s", rej, FsCodeOutOfLease)
	}
}
