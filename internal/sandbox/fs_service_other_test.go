//go:build !windows

package sandbox

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestFilesystemService_UnsupportedPlatform(t *testing.T) {
	base := t.TempDir()
	file := filepath.Join(base, "a.txt")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	plan := LeasePlan{Revision: 1, Grants: []LeaseGrant{{
		LeaseID: "w", TaskID: "t1", Attempt: 1, Principal: "attempt:t1:1",
		Resource: Resource{Kind: "path", Value: base}, Operation: OperationWrite, PolicyVersion: "v5",
	}}}
	svc := NewFilesystemService()
	_, rej := svc.ValidateWrite(context.Background(), ValidateWriteRequest{
		Plan: plan, LeaseID: "w", Operation: OperationWrite, RequestedPath: file,
	})
	if rej == nil || rej.Code != FsCodeUnsupportedPlatform {
		t.Fatalf("rej=%+v, want %s", rej, FsCodeUnsupportedPlatform)
	}
}
