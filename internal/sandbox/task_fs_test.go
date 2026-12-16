package sandbox

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

type fakeFilesystemService struct {
	mu       sync.Mutex
	ensure   []ValidateWriteRequest
	puts     []ValidateWriteRequest
	putBytes [][]byte
	deletes  []ValidateWriteRequest
	renames  []string

	rejectOp string
	reject   *FsRejection
}

func (f *fakeFilesystemService) rejectFor(req ValidateWriteRequest) *FsRejection {
	if f.reject == nil {
		return nil
	}
	if f.rejectOp != "" && f.rejectOp != string(req.Operation) {
		return nil
	}
	cp := *f.reject
	cp.Operation = req.Operation
	cp.RequestedPath = req.RequestedPath
	cp.LeaseID = req.LeaseID
	return &cp
}

func (f *fakeFilesystemService) ValidateWrite(_ context.Context, req ValidateWriteRequest) (*ValidatedWrite, *FsRejection) {
	return nil, f.rejectFor(req)
}

func (f *fakeFilesystemService) WriteFile(_ context.Context, req ValidateWriteRequest, _ []byte) *FsRejection {
	return f.rejectFor(req)
}

func (f *fakeFilesystemService) PutFile(_ context.Context, req ValidateWriteRequest, content []byte) (string, *FsRejection) {
	f.mu.Lock()
	f.puts = append(f.puts, req)
	f.putBytes = append(f.putBytes, append([]byte(nil), content...))
	f.mu.Unlock()
	if rej := f.rejectFor(req); rej != nil {
		return "", rej
	}
	return req.RequestedPath, nil
}

func (f *fakeFilesystemService) CreateFile(_ context.Context, req ValidateWriteRequest) (*ValidatedWrite, *FsRejection) {
	return nil, f.rejectFor(req)
}

func (f *fakeFilesystemService) Delete(_ context.Context, req ValidateWriteRequest) *FsRejection {
	f.mu.Lock()
	f.deletes = append(f.deletes, req)
	f.mu.Unlock()
	return f.rejectFor(req)
}

func (f *fakeFilesystemService) Rename(_ context.Context, req ValidateWriteRequest, dst string) *FsRejection {
	f.mu.Lock()
	f.renames = append(f.renames, req.RequestedPath+"->"+dst)
	f.mu.Unlock()
	return f.rejectFor(req)
}

func (f *fakeFilesystemService) EnsureDir(_ context.Context, req ValidateWriteRequest) *FsRejection {
	f.mu.Lock()
	f.ensure = append(f.ensure, req)
	f.mu.Unlock()
	return f.rejectFor(req)
}

func taskFSPlan(work string) LeasePlan {
	grant := func(id string, op Operation) LeaseGrant {
		return LeaseGrant{
			LeaseID: id, TaskID: "t1", Attempt: 1, Principal: AttemptPrincipal("t1", 1),
			Resource: Resource{Kind: "path", Value: work}, Operation: op, PolicyVersion: "v5",
		}
	}
	return LeasePlan{Revision: 1, Grants: []LeaseGrant{
		grant("w", OperationWrite),
		grant("d", OperationDelete),
		grant("m", OperationMove),
	}}
}

func TestTaskFilesystem_WriteFileEnsureDirAndFailClosed(t *testing.T) {
	ctx := context.Background()
	work := filepath.Join(t.TempDir(), "work")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	fake := &fakeFilesystemService{}
	tf := NewTaskFilesystem(TaskFilesystemOptions{
		Service: fake, Plan: taskFSPlan(work), TaskID: "t1", Attempt: 1,
	})
	target := filepath.Join(work, "sub", "deep", "a.txt")
	canon, err := tf.WriteFile(ctx, target, []byte("hello"))
	if err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if !sameResolvedPath(canon, target) {
		t.Fatalf("canonical=%q want %q", canon, target)
	}
	if len(fake.ensure) != 1 {
		t.Fatalf("EnsureDir calls=%d, want 1", len(fake.ensure))
	}
	if !sameResolvedPath(fake.ensure[0].RequestedPath, filepath.Join(work, "sub", "deep")) {
		t.Fatalf("EnsureDir path=%q", fake.ensure[0].RequestedPath)
	}
	if fake.ensure[0].LeaseID != "w" || fake.ensure[0].TaskID != "t1" || fake.ensure[0].Attempt != 1 ||
		fake.ensure[0].Principal != AttemptPrincipal("t1", 1) {
		t.Fatalf("EnsureDir request identity/lease wrong: %+v", fake.ensure[0])
	}
	if len(fake.puts) != 1 || string(fake.putBytes[0]) != "hello" {
		t.Fatalf("PutFile calls=%d content=%q", len(fake.puts), fake.putBytes)
	}
	if !sameResolvedPath(fake.puts[0].RequestedPath, target) {
		t.Fatalf("PutFile path=%q want %q", fake.puts[0].RequestedPath, target)
	}

	// 租约外路径：在调用服务前 fail-closed（out_of_lease）。
	outside := filepath.Join(t.TempDir(), "outside.txt")
	if _, err := tf.WriteFile(ctx, outside, []byte("x")); err == nil {
		t.Fatal("outside lease write must be rejected")
	} else if code := FsRejectionCode(err); code != FsCodeOutOfLease {
		t.Fatalf("outside code=%q err=%v, want %s", code, err, FsCodeOutOfLease)
	}
	if len(fake.puts) != 1 || len(fake.ensure) != 1 {
		t.Fatalf("service called for out-of-lease target: puts=%d ensure=%d", len(fake.puts), len(fake.ensure))
	}

	// 无匹配租约（无 plan）：lease_not_found。
	empty := NewTaskFilesystem(TaskFilesystemOptions{
		Service: fake, Plan: LeasePlan{}, TaskID: "t1", Attempt: 1,
	})
	if _, err := empty.WriteFile(ctx, target, []byte("x")); !IsFsRejectionCode(err, FsCodeLeaseNotFound) {
		t.Fatalf("missing plan err=%v, want %s", err, FsCodeLeaseNotFound)
	}

	// 无服务：fail-closed。
	noSvc := NewTaskFilesystem(TaskFilesystemOptions{Plan: taskFSPlan(work), TaskID: "t1", Attempt: 1})
	if _, err := noSvc.WriteFile(ctx, target, []byte("x")); !IsFsRejectionCode(err, FsCodeInvalidRequest) {
		t.Fatalf("nil service err=%v, want invalid_request", err)
	}

	// 服务拒绝透传（如 forbidden_path）。
	fake.reject = &FsRejection{Code: ReasonForbiddenPath}
	if _, err := tf.WriteFile(ctx, target, []byte("x")); !IsFsRejectionCode(err, ReasonForbiddenPath) {
		t.Fatalf("rejected write err=%v, want %s", err, ReasonForbiddenPath)
	}
	fake.reject = nil

	// Delete/Rename 也经同一服务并带对应 lease。
	if err := tf.Delete(ctx, target); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if len(fake.deletes) != 1 || fake.deletes[0].LeaseID != "d" {
		t.Fatalf("Delete calls=%+v", fake.deletes)
	}
	dst := filepath.Join(work, "moved.txt")
	if err := tf.Rename(ctx, target, dst); err != nil {
		t.Fatalf("Rename: %v", err)
	}
	if len(fake.renames) != 1 || !sameResolvedPath(fake.renames[0], target+"->"+dst) {
		t.Fatalf("Rename calls=%+v", fake.renames)
	}
}

func TestTaskFilesystem_AttemptMismatchRejected(t *testing.T) {
	work := t.TempDir()
	fake := &fakeFilesystemService{}
	tf := NewTaskFilesystem(TaskFilesystemOptions{
		Service: fake, Plan: taskFSPlan(work), TaskID: "t1", Attempt: 2,
	})
	_, err := tf.WriteFile(context.Background(), filepath.Join(work, "a.txt"), []byte("x"))
	if !IsFsRejectionCode(err, FsCodeLeaseNotFound) {
		t.Fatalf("attempt mismatch err=%v, want %s", err, FsCodeLeaseNotFound)
	}
}

func TestTaskFilesystem_SecretDeniesBlockHostMutationWithinLease(t *testing.T) {
	ctx := context.Background()
	work := filepath.Join(t.TempDir(), "work")
	secretDir := filepath.Join(work, "secret")
	if err := os.MkdirAll(secretDir, 0o755); err != nil {
		t.Fatal(err)
	}
	secretFile := filepath.Join(secretDir, "secret.txt")
	secrets := NewSecretDenyManager(NewFakeACLBackend())
	if _, err := secrets.AddHolder(SecretHolder("t1", 1), DenySpec{
		Path: secretFile, DenyRead: true, DenyWrite: true, Reason: "credential",
	}); err != nil {
		t.Fatalf("AddHolder secret deny: %v", err)
	}
	fake := &fakeFilesystemService{}
	tf := NewTaskFilesystem(TaskFilesystemOptions{
		Service: fake, Plan: taskFSPlan(work), TaskID: "t1", Attempt: 1, SecretDenies: secrets,
	})

	// 租约内命中显式 deny 的写/删/改名必须在调用服务前拒绝，且服务不收到任何请求。
	if _, err := tf.WriteFile(ctx, secretFile, []byte("overwritten")); !IsFsRejectionCode(err, ReasonSecretDenied) {
		t.Fatalf("write secret err=%v, want %s", err, ReasonSecretDenied)
	}
	if err := tf.Delete(ctx, secretFile); !IsFsRejectionCode(err, ReasonSecretDenied) {
		t.Fatalf("delete secret err=%v, want %s", err, ReasonSecretDenied)
	}
	normal := filepath.Join(work, "normal.txt")
	if err := tf.Rename(ctx, secretFile, filepath.Join(work, "moved-secret.txt")); !IsFsRejectionCode(err, ReasonSecretDenied) {
		t.Fatalf("rename secret source err=%v, want %s", err, ReasonSecretDenied)
	}
	if err := tf.Rename(ctx, normal, secretFile); !IsFsRejectionCode(err, ReasonSecretDenied) {
		t.Fatalf("rename to secret dest err=%v, want %s", err, ReasonSecretDenied)
	}
	if len(fake.ensure) != 0 || len(fake.puts) != 0 || len(fake.deletes) != 0 || len(fake.renames) != 0 {
		t.Fatalf("denied secret mutations reached service: ensure=%d puts=%d deletes=%d renames=%d",
			len(fake.ensure), len(fake.puts), len(fake.deletes), len(fake.renames))
	}
	// 非显式 deny 的租约内路径仍正常经服务处理。
	if _, err := tf.WriteFile(ctx, normal, []byte("ok")); err != nil {
		t.Fatalf("normal write: %v", err)
	}
	if len(fake.puts) != 1 || string(fake.putBytes[0]) != "ok" {
		t.Fatalf("normal write calls=%d content=%q", len(fake.puts), fake.putBytes)
	}
}
