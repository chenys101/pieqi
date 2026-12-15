package core

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"sync"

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
	return nil, f.rejectFor(req)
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
