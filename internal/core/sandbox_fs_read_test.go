package core

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"pieqi/internal/model"
	"pieqi/internal/sandbox"
)

func TestSandboxFileSystemAdapter_ReadTextFileAndNilFailClosed(t *testing.T) {
	work := t.TempDir()
	target := filepath.Join(work, "read.txt")
	if err := os.WriteFile(target, []byte("core-adapter-read"), 0o600); err != nil {
		t.Fatal(err)
	}
	plan := sandbox.LeasePlan{Revision: 1, Grants: []sandbox.LeaseGrant{{
		LeaseID: "lease:t-core-read:1:write", LogicalTaskID: "t-core-read", TaskID: "t-core-read", Attempt: 1,
		Principal: sandbox.AttemptPrincipal("t-core-read", 1),
		Resource:  sandbox.Resource{Kind: "path", Value: work}, Operation: sandbox.OperationWrite,
		PolicyVersion: model.SandboxPolicyVersion,
	}}}
	tf := sandbox.NewTaskFilesystem(sandbox.TaskFilesystemOptions{
		Service: sandbox.NewFilesystemService(), Plan: plan,
		LogicalTaskID: "t-core-read", TaskID: "t-core-read", Attempt: 1, BaseDir: work,
	})
	adapter := sandboxFileSystemAdapter{fs: tf}
	canonical, data, err := adapter.ReadTextFile(context.Background(), target)
	if err != nil {
		t.Fatalf("adapter ReadTextFile: %v", err)
	}
	if !sameTestPath(canonical, target) || string(data) != "core-adapter-read" {
		t.Fatalf("canonical=%q data=%q", canonical, string(data))
	}
	// 缺 provider/task filesystem：读入口 fail-closed（不回退裸读）。
	var missing sandboxFileSystemAdapter
	if _, _, err := missing.ReadTextFile(context.Background(), target); err == nil {
		t.Fatal("nil sandbox filesystem adapter must fail closed on read")
	}
}
