package sandbox

import (
	"path/filepath"
	"strings"
	"testing"

	"pieqi/internal/model"
)

func newReadTestTaskFS(t *testing.T, work, privateRoot string) (*TaskFilesystem, string, string, string) {
	t.Helper()
	okFile := filepath.Join(work, "ok.txt")
	if err := writeTestFile(okFile, "hello"); err != nil {
		t.Fatal(err)
	}
	secretDir := filepath.Join(work, "secret")
	if err := ensureTestDir(secretDir); err != nil {
		t.Fatal(err)
	}
	secretFile := filepath.Join(secretDir, "credential.txt")
	if err := writeTestFile(secretFile, "token"); err != nil {
		t.Fatal(err)
	}
	if err := ensureTestDir(privateRoot); err != nil {
		t.Fatal(err)
	}
	if err := writeTestFile(filepath.Join(privateRoot, "memory.md"), "private"); err != nil {
		t.Fatal(err)
	}
	backend := NewFakeACLBackend()
	secrets := NewSecretDenyManager(backend)
	if _, err := secrets.AddHolder("task:t-read:1", DenySpec{Path: secretFile, DenyRead: true, DenyWrite: true, Reason: "credential"}); err != nil {
		t.Fatal(err)
	}
	reg := NewAttemptRegistry()
	if err := reg.Activate(NewAttemptIdentity("t-read", "t-read", 1)); err != nil {
		t.Fatal(err)
	}
	plan := LeasePlan{Revision: 1, Grants: []LeaseGrant{{
		LeaseID: "lease:t-read:1:write", LogicalTaskID: "t-read", TaskID: "t-read", Attempt: 1,
		Principal: AttemptPrincipal("t-read", 1), Resource: Resource{Kind: "path", Value: work},
		Operation: OperationWrite, PolicyVersion: model.SandboxPolicyVersion,
	}}}
	tf := NewTaskFilesystem(TaskFilesystemOptions{
		Service: NewFilesystemService(), Plan: plan, LogicalTaskID: "t-read", TaskID: "t-read", Attempt: 1,
		BaseDir: work, SecretDenies: secrets, Attempts: reg, ReadRoots: []string{privateRoot},
	})
	return tf, okFile, secretFile, privateRoot
}

func TestTaskFilesystem_CheckReadScopeSecretDenyAttemptAndReadRoots(t *testing.T) {
	base := t.TempDir()
	work := filepath.Join(base, "work")
	privateRoot := filepath.Join(base, "private")
	if err := ensureTestDir(work); err != nil {
		t.Fatal(err)
	}
	tf, okFile, secretFile, privateRoot := newReadTestTaskFS(t, work, privateRoot)

	res, rej := tf.CheckRead(okFile)
	if rej != nil {
		t.Fatalf("CheckRead work file: %+v", rej)
	}
	if !sameResolvedPath(res.CanonicalPath, okFile) {
		t.Fatalf("canonical=%q want %q", res.CanonicalPath, okFile)
	}
	// 私有读取根（任务私有 HOME/config）允许。
	if _, rej := tf.CheckRead(filepath.Join(privateRoot, "memory.md")); rej != nil {
		t.Fatalf("CheckRead private read root: %+v", rej)
	}
	// SecretDeny(OperationRead) 拒绝 secret deny-read 目标。
	if _, rej := tf.CheckRead(secretFile); rej == nil || rej.Code != ReasonSecretDenied {
		t.Fatalf("CheckRead secret file rej=%+v want %s", rej, ReasonSecretDenied)
	}
	// 越界（工作区与私有读取根之外）拒绝。
	outside := filepath.Join(base, "outside.txt")
	if err := writeTestFile(outside, "outside"); err != nil {
		t.Fatal(err)
	}
	if _, rej := tf.CheckRead(outside); rej == nil || rej.Code != FsCodeOutOfLease {
		t.Fatalf("CheckRead outside rej=%+v want %s", rej, FsCodeOutOfLease)
	}
	// 不存在目标返回 NotFound。
	if _, rej := tf.CheckRead(filepath.Join(work, "missing.txt")); rej == nil || rej.Code != FsCodeNotFound {
		t.Fatalf("CheckRead missing rej=%+v want %s", rej, FsCodeNotFound)
	}
	// Attempt 退休后读拒绝（失败闭环）。
	if reg := tf.AttemptRegistry(); reg != nil {
		reg.Retire(NewAttemptIdentity("t-read", "t-read", 1))
	} else {
		t.Fatal("attempt registry missing")
	}
	if _, rej := tf.CheckRead(okFile); rej == nil || rej.Error() == "" || !strings.Contains(rej.Error(), "attempt") {
		t.Fatalf("CheckRead retired attempt rej=%+v want attempt rejection", rej)
	}
}
