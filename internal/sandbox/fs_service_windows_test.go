//go:build windows

package sandbox

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func setupFSWindows(t *testing.T) (base, work, outside string, plan LeasePlan, svc FilesystemService) {
	t.Helper()
	base = t.TempDir()
	work = filepath.Join(base, "work")
	outside = filepath.Join(base, "outside")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	return base, work, outside, fsTestPlan(work), NewFilesystemService()
}

func TestFilesystemService_WindowsValidateWriteAndWriteFile(t *testing.T) {
	_, work, outside, plan, svc := setupFSWindows(t)
	ctx := context.Background()
	file := filepath.Join(work, "a.txt")
	if err := os.WriteFile(file, []byte("orig"), 0o644); err != nil {
		t.Fatal(err)
	}
	req := ValidateWriteRequest{Plan: plan, LeaseID: "lease-write", Operation: OperationWrite, RequestedPath: file}
	v, rej := svc.ValidateWrite(ctx, req)
	if rej != nil {
		t.Fatalf("ValidateWrite rejected valid target: %+v", rej)
	}
	if !v.Valid() || !v.Identity.Valid || !sameResolvedPath(v.CanonicalPath, file) || v.IsReparse {
		t.Fatalf("unexpected validated write: %+v", v)
	}
	if err := v.Close(); err != nil {
		t.Fatalf("close validated handle: %v", err)
	}
	if v.Valid() {
		t.Fatalf("handle still valid after close")
	}
	if err := v.Close(); err != nil {
		t.Fatalf("double close should be idempotent: %v", err)
	}

	if err := os.WriteFile(file, []byte("orig"), 0o644); err != nil {
		t.Fatal(err)
	}
	if rej := svc.WriteFile(ctx, req, []byte("updated-via-handle")); rej != nil {
		t.Fatalf("WriteFile rejected: %+v", rej)
	}
	got, err := os.ReadFile(file)
	if err != nil || string(got) != "updated-via-handle" {
		t.Fatalf("file content=%q err=%v, want updated-via-handle", string(got), err)
	}

	outsideFile := filepath.Join(outside, "o.txt")
	if err := os.WriteFile(outsideFile, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	reqOut := req
	reqOut.RequestedPath = outsideFile
	rejOut := svc.WriteFile(ctx, reqOut, []byte("hacked"))
	if rejOut == nil || rejOut.Code != FsCodeOutOfLease {
		t.Fatalf("outside write rej=%+v, want %s", rejOut, FsCodeOutOfLease)
	}
	if b, _ := os.ReadFile(outsideFile); string(b) != "keep" {
		t.Fatalf("outside file modified: %q", string(b))
	}
}

func TestFilesystemService_WindowsReparseNotFollowed(t *testing.T) {
	base, work, outside, plan, svc := setupFSWindows(t)
	ctx := context.Background()
	victim := filepath.Join(outside, "victim.txt")
	if err := os.WriteFile(victim, []byte("untouched"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(work, "linked")
	makeDirJunctionOrSkip(t, link, outside)

	// 未授权祖先 reparse 直接拒。
	reqWork := ValidateWriteRequest{Plan: plan, LeaseID: "lease-write", Operation: OperationWrite,
		RequestedPath: filepath.Join(link, "victim.txt")}
	if rej := svc.WriteFile(ctx, reqWork, []byte("x")); rej == nil || rej.Code != ReasonUnauthorizedReparse {
		t.Fatalf("unauthorized junction rej=%+v, want %s", rej, ReasonUnauthorizedReparse)
	}
	// 授权 junction 但真实目标在租约外：包含关系按真实目标拒。
	reqWork.AuthorizedReparsePaths = []string{link}
	if rej := svc.WriteFile(ctx, reqWork, []byte("x")); rej == nil || rej.Code != FsCodeOutOfLease {
		t.Fatalf("junction outside lease rej=%+v, want %s", rej, FsCodeOutOfLease)
	}
	if b, _ := os.ReadFile(victim); string(b) != "untouched" {
		t.Fatalf("victim modified: %q", string(b))
	}

	// 目标本身是 reparse point：覆盖父目录的租约 + 显式授权链接，句柄仍不跟随 reparse。
	planBase := LeasePlan{Revision: 2, Grants: []LeaseGrant{{
		LeaseID: "lease-base", TaskID: "t1", Attempt: 1, Principal: "attempt:t1:1",
		Resource: Resource{Kind: "path", Value: base}, Operation: OperationWrite, PolicyVersion: "v5",
	}}}
	reqLink := ValidateWriteRequest{Plan: planBase, LeaseID: "lease-base", Operation: OperationWrite,
		RequestedPath: link, AuthorizedReparsePaths: []string{link}}
	_, rej := svc.ValidateWrite(ctx, reqLink)
	if rej == nil || rej.Code != FsCodeReparseNotFollowed {
		t.Fatalf("reparse target rej=%+v, want %s", rej, FsCodeReparseNotFollowed)
	}

	// 写入目标若为 junction 本身同样拒绝。
	reqWriteLink := ValidateWriteRequest{Plan: planBase, LeaseID: "lease-base", Operation: OperationWrite,
		RequestedPath: link, AuthorizedReparsePaths: []string{link}}
	if rej := svc.WriteFile(ctx, reqWriteLink, []byte("x")); rej == nil || rej.Code != FsCodeReparseNotFollowed {
		t.Fatalf("WriteFile on reparse rej=%+v, want %s", rej, FsCodeReparseNotFollowed)
	}
}
