package core

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"pieqi/internal/sandbox"
)

type coreFakeFS struct {
	mu       sync.Mutex
	ensure   []sandbox.ValidateWriteRequest
	puts     []sandbox.ValidateWriteRequest
	putBytes [][]byte
	deletes  []sandbox.ValidateWriteRequest
	renames  []string
	ops      []string

	reject   *sandbox.FsRejection
	rejectOp string
}

func (f *coreFakeFS) rejectFor(req sandbox.ValidateWriteRequest) *sandbox.FsRejection {
	if f.reject == nil {
		return nil
	}
	if f.rejectOp != "" && f.rejectOp != string(req.Operation) {
		return nil
	}
	cp := *f.reject
	cp.RequestedPath = req.RequestedPath
	cp.LeaseID = req.LeaseID
	cp.Operation = req.Operation
	return &cp
}

func (f *coreFakeFS) ValidateWrite(_ context.Context, req sandbox.ValidateWriteRequest) (*sandbox.ValidatedWrite, *sandbox.FsRejection) {
	if rej := f.rejectFor(req); rej != nil {
		return nil, rej
	}
	return &sandbox.ValidatedWrite{
		LeaseID: req.LeaseID, Operation: req.Operation,
		RequestedPath: req.RequestedPath, CanonicalPath: req.RequestedPath,
	}, nil
}

func (f *coreFakeFS) WriteFile(_ context.Context, req sandbox.ValidateWriteRequest, _ []byte) *sandbox.FsRejection {
	return f.rejectFor(req)
}

func (f *coreFakeFS) PutFile(_ context.Context, req sandbox.ValidateWriteRequest, content []byte) (string, *sandbox.FsRejection) {
	f.mu.Lock()
	f.puts = append(f.puts, req)
	f.putBytes = append(f.putBytes, append([]byte(nil), content...))
	f.ops = append(f.ops, "put:"+req.RequestedPath)
	f.mu.Unlock()
	if rej := f.rejectFor(req); rej != nil {
		return "", rej
	}
	return req.RequestedPath, nil
}

func (f *coreFakeFS) CreateFile(_ context.Context, req sandbox.ValidateWriteRequest) (*sandbox.ValidatedWrite, *sandbox.FsRejection) {
	return nil, f.rejectFor(req)
}

func (f *coreFakeFS) Delete(_ context.Context, req sandbox.ValidateWriteRequest) *sandbox.FsRejection {
	f.mu.Lock()
	f.deletes = append(f.deletes, req)
	f.ops = append(f.ops, "delete:"+req.RequestedPath)
	f.mu.Unlock()
	return f.rejectFor(req)
}

func (f *coreFakeFS) Rename(_ context.Context, req sandbox.ValidateWriteRequest, dst string) *sandbox.FsRejection {
	f.mu.Lock()
	f.renames = append(f.renames, req.RequestedPath+"->"+dst)
	f.ops = append(f.ops, "rename:"+req.RequestedPath+"->"+dst)
	f.mu.Unlock()
	return f.rejectFor(req)
}

func (f *coreFakeFS) EnsureDir(_ context.Context, req sandbox.ValidateWriteRequest) *sandbox.FsRejection {
	f.mu.Lock()
	f.ensure = append(f.ensure, req)
	f.ops = append(f.ops, "mkdir:"+req.RequestedPath)
	f.mu.Unlock()
	return f.rejectFor(req)
}

func coreFSPlan(taskID string, attempt int, roots ...string) sandbox.LeasePlan {
	var plan sandbox.LeasePlan
	plan.Revision = 1
	for i, root := range roots {
		grant := func(op sandbox.Operation) sandbox.LeaseGrant {
			return sandbox.LeaseGrant{
				LeaseID: fmt.Sprintf("l%d-%s", i, op), TaskID: taskID, Attempt: attempt,
				Principal: sandbox.AttemptPrincipal(taskID, attempt),
				Resource:  sandbox.Resource{Kind: "path", Value: root},
				Operation: op, PolicyVersion: "v5",
			}
		}
		plan.Grants = append(plan.Grants,
			grant(sandbox.OperationWrite),
			grant(sandbox.OperationDelete),
			grant(sandbox.OperationMove),
		)
	}
	return plan
}

func sameTestPath(a, b string) bool {
	return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
}

// newCoreHelperTaskFS 用内存管道把 coreFakeFS 包进真实 FsHelperServer 协议边界，
// 生成 fs-helper-backed TaskFilesystem（M3-4：同进程 fake 不再作为沙箱实例直接注入）。
func newCoreHelperTaskFS(t *testing.T, fake *coreFakeFS, plan sandbox.LeasePlan, taskID string, attempt int) *sandbox.TaskFilesystem {
	t.Helper()
	return newStreamHelperTaskFS(t, fake, plan, taskID, attempt)
}

// newStreamHelperTaskFS 在内存管道上启动 FsHelperServer 与 FsHelperService（协议边界真实）。
func newStreamHelperTaskFS(t *testing.T, svc sandbox.FilesystemService, plan sandbox.LeasePlan, taskID string, attempt int) *sandbox.TaskFilesystem {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	srv := sandbox.NewFsHelperServer(svc)
	go func() {
		_ = srv.Serve(context.Background(), inR, outW)
		_ = outW.Close()
	}()
	client := sandbox.NewFsHelperStreamClient(outR, inW)
	helperSvc := sandbox.NewFsHelperService(client, 0)
	t.Cleanup(func() {
		_ = helperSvc.Close()
		_ = inR.Close()
		_ = inW.Close()
		_ = outR.Close()
		_ = outW.Close()
	})
	return sandbox.NewTaskFilesystem(sandbox.TaskFilesystemOptions{
		Service: helperSvc, Plan: plan, TaskID: taskID, Attempt: attempt,
	})
}

// newRealHelperTaskFS 启动真实 fs-helper 子进程（测试二进制充当 -- child-server，
// 服务端使用真实同句柄 FilesystemService）并返回 helper-backed TaskFilesystem。
func newRealHelperTaskFS(t *testing.T, plan sandbox.LeasePlan, taskID string, attempt int) *sandbox.TaskFilesystem {
	t.Helper()
	fs, err := sandbox.StartFsHelperTaskFilesystem(context.Background(), sandbox.FsHelperTaskFilesystemOptions{
		TaskFilesystemOptions: sandbox.TaskFilesystemOptions{Plan: plan, TaskID: taskID, Attempt: attempt},
		Exe:                   os.Args[0],
		Args:                  []string{"-test.run=^TestSandboxHelperChildServer$", "--", "child-server"},
		HostEnv:               append([]string(nil), os.Environ()...),
		CallTimeout:           15 * time.Second,
	})
	if err != nil {
		t.Fatalf("start real fs-helper: %v", err)
	}
	t.Cleanup(func() { _ = fs.Close() })
	return fs
}

// TestSandboxHelperChildServer 子进程探针：测试二进制以真实同句柄 FilesystemService 充当 helper。
func TestSandboxHelperChildServer(t *testing.T) {
	found := false
	for i, a := range os.Args {
		if a == "--" && i+1 < len(os.Args) && os.Args[i+1] == "child-server" {
			found = true
			break
		}
	}
	if !found {
		return
	}
	if err := sandbox.NewFsHelperServer(sandbox.NewFilesystemService()).Serve(context.Background(), os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(4)
	}
	os.Exit(0)
}
