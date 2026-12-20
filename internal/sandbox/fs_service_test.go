package sandbox

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func fsTestPlan(work string) LeasePlan {
	return LeasePlan{Revision: 1, Grants: []LeaseGrant{
		{LeaseID: "lease-write", TaskID: "t1", Attempt: 1, Principal: "attempt:t1:1",
			Resource: Resource{Kind: "path", Value: work}, Operation: OperationWrite, PolicyVersion: "v5"},
		{LeaseID: "lease-delete", TaskID: "t1", Attempt: 1, Principal: "attempt:t1:1",
			Resource: Resource{Kind: "path", Value: work}, Operation: OperationDelete, PolicyVersion: "v5"},
		{LeaseID: "lease-move", TaskID: "t1", Attempt: 1, Principal: "attempt:t1:1",
			Resource: Resource{Kind: "path", Value: work}, Operation: OperationMove, PolicyVersion: "v5"},
	}}
}

func TestFilesystemService_RequestValidation(t *testing.T) {
	base := t.TempDir()
	work := filepath.Join(base, "work")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	plan := fsTestPlan(work)
	svc := NewFilesystemService()
	ctx := context.Background()
	target := filepath.Join(work, "a.txt")

	t.Run("lease not found", func(t *testing.T) {
		req := ValidateWriteRequest{Plan: plan, LeaseID: "missing", Operation: OperationWrite, RequestedPath: target}
		_, rej := svc.ValidateWrite(ctx, req)
		if rej == nil || rej.Code != FsCodeLeaseNotFound {
			t.Fatalf("rej=%+v, want %s", rej, FsCodeLeaseNotFound)
		}
	})
	t.Run("operation mismatch", func(t *testing.T) {
		req := ValidateWriteRequest{Plan: plan, LeaseID: "lease-write", Operation: OperationDelete, RequestedPath: target}
		_, rej := svc.ValidateWrite(ctx, req)
		if rej == nil || rej.Code != FsCodeOperationNotAllowed {
			t.Fatalf("rej=%+v, want %s", rej, FsCodeOperationNotAllowed)
		}
	})
	t.Run("identity fields mismatch", func(t *testing.T) {
		req := ValidateWriteRequest{Plan: plan, LeaseID: "lease-write", Operation: OperationWrite,
			RequestedPath: target, TaskID: "other"}
		_, rej := svc.ValidateWrite(ctx, req)
		if rej == nil || rej.Code != FsCodeOutOfLease {
			t.Fatalf("rej=%+v, want %s", rej, FsCodeOutOfLease)
		}
	})
	t.Run("outside lease", func(t *testing.T) {
		req := ValidateWriteRequest{Plan: plan, LeaseID: "lease-write", Operation: OperationWrite,
			RequestedPath: filepath.Join(base, "outside.txt")}
		_, rej := svc.ValidateWrite(ctx, req)
		if rej == nil || rej.Code != FsCodeOutOfLease {
			t.Fatalf("rej=%+v, want %s", rej, FsCodeOutOfLease)
		}
	})
	t.Run("path traversal", func(t *testing.T) {
		req := ValidateWriteRequest{Plan: plan, LeaseID: "lease-write", Operation: OperationWrite,
			RequestedPath: "../escape.txt", BaseDir: work}
		_, rej := svc.ValidateWrite(ctx, req)
		if rej == nil || rej.Code != ReasonPathTraversal {
			t.Fatalf("rej=%+v, want %s", rej, ReasonPathTraversal)
		}
	})
	t.Run("git pointer denied", func(t *testing.T) {
		req := ValidateWriteRequest{Plan: plan, LeaseID: "lease-write", Operation: OperationWrite,
			RequestedPath: filepath.Join(work, ".git")}
		_, rej := svc.ValidateWrite(ctx, req)
		if rej == nil || rej.Code != ReasonForbiddenGitPointer {
			t.Fatalf("rej=%+v, want %s", rej, ReasonForbiddenGitPointer)
		}
	})
	t.Run("forbidden set", func(t *testing.T) {
		set := NewForbiddenSet(ForbiddenEntry{Path: filepath.Join(work, "secret")})
		req := ValidateWriteRequest{Plan: plan, LeaseID: "lease-write", Operation: OperationWrite,
			RequestedPath: filepath.Join(work, "secret", "x.txt"), Forbidden: set}
		_, rej := svc.ValidateWrite(ctx, req)
		if rej == nil || rej.Code != ReasonForbiddenPath {
			t.Fatalf("rej=%+v, want %s", rej, ReasonForbiddenPath)
		}
	})
	t.Run("writefile requires write op", func(t *testing.T) {
		req := ValidateWriteRequest{Plan: plan, LeaseID: "lease-delete", Operation: OperationDelete, RequestedPath: target}
		rej := svc.WriteFile(ctx, req, []byte("x"))
		if rej == nil || rej.Code != FsCodeOperationNotAllowed {
			t.Fatalf("rej=%+v, want %s", rej, FsCodeOperationNotAllowed)
		}
	})
}

func TestFilesystemService_HandleIdentityState(t *testing.T) {
	base := t.TempDir()
	canon := filepath.Join(base, "a.txt")
	expected := ResolveResult{
		CanonicalPath: canon,
		FileIdentity:  FileIdentity{VolumeSerial: 7, FileID: 9, Valid: true},
	}
	req := ValidateWriteRequest{LeaseID: "l1", Operation: OperationWrite, RequestedPath: canon}
	if rej := checkHandleState(expected, expected.FileIdentity, canon, false, req, "l1"); rej != nil {
		t.Fatalf("matching handle state rejected: %+v", rej)
	}
	volumeMismatch := FileIdentity{VolumeSerial: 8, FileID: 9, Valid: true}
	if rej := checkHandleState(expected, volumeMismatch, canon, false, req, "l1"); rej == nil || rej.Code != FsCodeIdentityMismatch {
		t.Fatalf("volume mismatch rej=%+v, want %s", rej, FsCodeIdentityMismatch)
	}
	fileMismatch := FileIdentity{VolumeSerial: 7, FileID: 10, Valid: true}
	if rej := checkHandleState(expected, fileMismatch, canon, false, req, "l1"); rej == nil || rej.Code != FsCodeIdentityMismatch {
		t.Fatalf("file id mismatch rej=%+v, want %s", rej, FsCodeIdentityMismatch)
	}
	if rej := checkHandleState(expected, expected.FileIdentity, filepath.Join(base, "b.txt"), false, req, "l1"); rej == nil || rej.Code != FsCodeIdentityMismatch {
		t.Fatalf("final path mismatch rej=%+v, want %s", rej, FsCodeIdentityMismatch)
	}
	if rej := checkHandleState(expected, expected.FileIdentity, canon, true, req, "l1"); rej == nil || rej.Code != FsCodeReparseNotFollowed {
		t.Fatalf("reparse handle rej=%+v, want %s", rej, FsCodeReparseNotFollowed)
	}
	if rej := checkHandleState(expected, FileIdentity{}, canon, false, req, "l1"); rej == nil || rej.Code != FsCodeIdentityMismatch {
		t.Fatalf("invalid identity rej=%+v, want %s", rej, FsCodeIdentityMismatch)
	}
}
