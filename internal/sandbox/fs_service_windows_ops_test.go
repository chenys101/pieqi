//go:build windows

package sandbox

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func fsBasePlan(root string) LeasePlan {
	grant := func(id string, op Operation) LeaseGrant {
		return LeaseGrant{LeaseID: id, TaskID: "t1", Attempt: 1, Principal: "attempt:t1:1",
			Resource: Resource{Kind: "path", Value: root}, Operation: op, PolicyVersion: "v5"}
	}
	return LeasePlan{Revision: 2, Grants: []LeaseGrant{
		grant("base-write", OperationWrite),
		grant("base-delete", OperationDelete),
		grant("base-move", OperationMove),
	}}
}

func TestFilesystemService_WindowsCreateParentHandle(t *testing.T) {
	base, work, outside, plan, svc := setupFSWindows(t)
	ctx := context.Background()
	target := filepath.Join(work, "new.txt")
	req := ValidateWriteRequest{Plan: plan, LeaseID: "lease-write", Operation: OperationWrite, RequestedPath: target}

	v, rej := svc.CreateFile(ctx, req)
	if rej != nil {
		t.Fatalf("CreateFile rejected valid path: %+v", rej)
	}
	if !v.Valid() || !v.Identity.Valid || !sameResolvedPath(v.CanonicalPath, target) {
		t.Fatalf("unexpected created result: %+v", v)
	}
	if err := v.Close(); err != nil {
		t.Fatalf("close created handle: %v", err)
	}
	if _, err := os.Stat(target); err != nil {
		t.Fatalf("created file missing: %v", err)
	}
	if _, rej2 := svc.CreateFile(ctx, req); rej2 == nil || rej2.Code != FsCodeAlreadyExists {
		t.Fatalf("duplicate create rej=%+v, want %s", rej2, FsCodeAlreadyExists)
	}

	missingParentReq := req
	missingParentReq.RequestedPath = filepath.Join(work, "missing", "new.txt")
	if _, rej3 := svc.CreateFile(ctx, missingParentReq); rej3 == nil || rej3.Code != FsCodeNotFound {
		t.Fatalf("missing parent rej=%+v, want %s", rej3, FsCodeNotFound)
	}

	fileAsParent := filepath.Join(work, "plain.txt")
	if err := os.WriteFile(fileAsParent, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	badParentReq := req
	badParentReq.RequestedPath = filepath.Join(fileAsParent, "child.txt")
	if _, rej4 := svc.CreateFile(ctx, badParentReq); rej4 == nil {
		t.Fatalf("file as parent must be rejected")
	}

	// 父目录是未跟随的 junction。
	link := filepath.Join(work, "linked")
	makeDirJunctionOrSkip(t, link, outside)
	basePlan := fsBasePlan(base)
	authReq := ValidateWriteRequest{Plan: basePlan, LeaseID: "base-write", Operation: OperationWrite,
		RequestedPath: filepath.Join(link, "evil.txt"), AuthorizedReparsePaths: []string{link}}
	if _, rej5 := svc.CreateFile(ctx, authReq); rej5 == nil || rej5.Code != FsCodeReparseNotFollowed {
		t.Fatalf("junction parent create rej=%+v, want %s", rej5, FsCodeReparseNotFollowed)
	}
	if _, err := os.Stat(filepath.Join(outside, "evil.txt")); !os.IsNotExist(err) {
		t.Fatalf("file created through junction: %v", err)
	}
}

func TestFilesystemService_WindowsDeleteParentHandle(t *testing.T) {
	base, work, outside, plan, svc := setupFSWindows(t)
	ctx := context.Background()
	target := filepath.Join(work, "del.txt")
	if err := os.WriteFile(target, []byte("bye"), 0o644); err != nil {
		t.Fatal(err)
	}
	req := ValidateWriteRequest{Plan: plan, LeaseID: "lease-delete", Operation: OperationDelete, RequestedPath: target}
	if rej := svc.Delete(ctx, req); rej != nil {
		t.Fatalf("Delete rejected valid target: %+v", rej)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("deleted file still present: %v", err)
	}

	outsideFile := filepath.Join(outside, "keep.txt")
	if err := os.WriteFile(outsideFile, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	reqOut := req
	reqOut.RequestedPath = outsideFile
	if rej := svc.Delete(ctx, reqOut); rej == nil || rej.Code != FsCodeOutOfLease {
		t.Fatalf("delete outside rej=%+v, want %s", rej, FsCodeOutOfLease)
	}
	if _, err := os.Stat(outsideFile); err != nil {
		t.Fatalf("outside file should remain: %v", err)
	}
	reqMissing := req
	reqMissing.RequestedPath = filepath.Join(work, "missing.txt")
	if rej := svc.Delete(ctx, reqMissing); rej == nil || rej.Code != FsCodeNotFound {
		t.Fatalf("delete missing rej=%+v, want %s", rej, FsCodeNotFound)
	}

	link := filepath.Join(work, "linked")
	makeDirJunctionOrSkip(t, link, outside)
	basePlan := fsBasePlan(base)
	authReq := ValidateWriteRequest{Plan: basePlan, LeaseID: "base-delete", Operation: OperationDelete,
		RequestedPath: filepath.Join(link, "keep.txt"), AuthorizedReparsePaths: []string{link}}
	if rej := svc.Delete(ctx, authReq); rej == nil || rej.Code != FsCodeReparseNotFollowed {
		t.Fatalf("junction parent delete rej=%+v, want %s", rej, FsCodeReparseNotFollowed)
	}
	if _, err := os.Stat(outsideFile); err != nil {
		t.Fatalf("outside victim deleted via junction: %v", err)
	}
}

func TestFilesystemService_WindowsRenameHandles(t *testing.T) {
	base, work, outside, plan, svc := setupFSWindows(t)
	ctx := context.Background()
	sub := filepath.Join(work, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(work, "a.txt")
	if err := os.WriteFile(src, []byte("move me"), 0o644); err != nil {
		t.Fatal(err)
	}
	req := ValidateWriteRequest{Plan: plan, LeaseID: "lease-move", Operation: OperationMove, RequestedPath: src}

	// 同目录重命名。
	dst1 := filepath.Join(work, "b.txt")
	if rej := svc.Rename(ctx, req, dst1); rej != nil {
		t.Fatalf("same-dir rename rejected: %+v", rej)
	}
	if _, err := os.Stat(src); !os.IsNotExist(err) {
		t.Fatalf("rename source still exists: %v", err)
	}
	if b, err := os.ReadFile(dst1); err != nil || string(b) != "move me" {
		t.Fatalf("renamed content=%q err=%v", string(b), err)
	}

	// 跨目录（仍在同一租约内）：同时校验源/目标父句柄。
	req2 := req
	req2.RequestedPath = dst1
	dst2 := filepath.Join(sub, "c.txt")
	if rej := svc.Rename(ctx, req2, dst2); rej != nil {
		t.Fatalf("cross-dir inside lease rename rejected: %+v", rej)
	}
	if _, err := os.Stat(dst1); !os.IsNotExist(err) {
		t.Fatalf("renamed source still exists: %v", err)
	}
	if b, err := os.ReadFile(dst2); err != nil || string(b) != "move me" {
		t.Fatalf("cross-dir renamed content=%q err=%v", string(b), err)
	}

	// 目标目录在租约外：拒绝。
	keep := filepath.Join(work, "d.txt")
	if err := os.WriteFile(keep, []byte("stay"), 0o644); err != nil {
		t.Fatal(err)
	}
	req3 := req
	req3.RequestedPath = keep
	escape := filepath.Join(outside, "escaped.txt")
	if rej := svc.Rename(ctx, req3, escape); rej == nil || rej.Code != FsCodeOutOfLease {
		t.Fatalf("rename outside lease rej=%+v, want %s", rej, FsCodeOutOfLease)
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatalf("source lost after rejected rename: %v", err)
	}
	if _, err := os.Stat(escape); !os.IsNotExist(err) {
		t.Fatalf("escaped destination created: %v", err)
	}

	// 目标已存在：拒绝。
	existing := filepath.Join(work, "existing.txt")
	if err := os.WriteFile(existing, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if rej := svc.Rename(ctx, req3, existing); rej == nil || rej.Code != FsCodeAlreadyExists {
		t.Fatalf("rename existing dest rej=%+v, want %s", rej, FsCodeAlreadyExists)
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatalf("source lost after destination-exists reject: %v", err)
	}

	// 源在租约外：拒绝。
	outsideSrc := filepath.Join(outside, "src.txt")
	if err := os.WriteFile(outsideSrc, []byte("outside"), 0o644); err != nil {
		t.Fatal(err)
	}
	req4 := req
	req4.RequestedPath = outsideSrc
	if rej := svc.Rename(ctx, req4, filepath.Join(work, "moved-in.txt")); rej == nil || rej.Code != FsCodeOutOfLease {
		t.Fatalf("rename outside source rej=%+v, want %s", rej, FsCodeOutOfLease)
	}
	if _, err := os.Stat(outsideSrc); err != nil {
		t.Fatalf("outside source lost: %v", err)
	}

	// 目标父目录是 junction：目标父句柄 reparse 校验拒绝。
	link := filepath.Join(work, "linked")
	makeDirJunctionOrSkip(t, link, outside)
	basePlan := fsBasePlan(base)
	baseSrc := filepath.Join(work, "rename-src.txt")
	if err := os.WriteFile(baseSrc, []byte("base"), 0o644); err != nil {
		t.Fatal(err)
	}
	authReq := ValidateWriteRequest{Plan: basePlan, LeaseID: "base-move", Operation: OperationMove,
		RequestedPath: baseSrc, AuthorizedReparsePaths: []string{link}}
	if rej := svc.Rename(ctx, authReq, filepath.Join(link, "via-link.txt")); rej == nil || rej.Code != FsCodeReparseNotFollowed {
		t.Fatalf("rename via junction dest rej=%+v, want %s", rej, FsCodeReparseNotFollowed)
	}
	if _, err := os.Stat(baseSrc); err != nil {
		t.Fatalf("source lost after junction reject: %v", err)
	}
	if _, err := os.Stat(filepath.Join(outside, "via-link.txt")); !os.IsNotExist(err) {
		t.Fatalf("destination appeared through junction: %v", err)
	}
}
