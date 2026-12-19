package sandbox

import (
	"context"
	"fmt"
	"strings"
)

// Task 2.5: host-side ACP ReadTextFile sandbox gate.
//
// The fs-helper subprocess protocol intentionally has no read service in the MVP;
// host-side reads use a no-follow same-handle check/read locally: CheckRead validates
// active Attempt identity, resolved target scope (LeasePlan path roots or explicit
// task private read roots), secret deny-read and cross-Attempt root boundaries;
// ReadFile opens the resolved target with FILE_FLAG_OPEN_REPARSE_POINT, verifies
// identity/final path and reads via that same handle.

// CheckRead validates a host-side read target and returns its resolved path.
func (tf *TaskFilesystem) CheckRead(target string) (ResolveResult, *FsRejection) {
	target = strings.TrimSpace(target)
	if tf == nil {
		return ResolveResult{}, rejectionForTaskFS(FsCodeInvalidRequest, target, OperationRead, "nil task filesystem")
	}
	if tf.service == nil {
		return ResolveResult{}, rejectionForTaskFS(FsCodeInvalidRequest, target, OperationRead, "filesystem service is required")
	}
	if tf.taskID == "" {
		return ResolveResult{}, rejectionForTaskFS(FsCodeInvalidRequest, target, OperationRead, "task id is required")
	}
	if rej := tf.checkAttemptActive(target, OperationRead); rej != nil {
		return ResolveResult{}, rej
	}
	res, rej := tf.resolve(target, OperationRead)
	if rej != nil {
		return ResolveResult{}, rej
	}
	if !res.Exists {
		return ResolveResult{}, newFsRejection(FsCodeNotFound, ValidateWriteRequest{RequestedPath: res.AbsolutePath, Operation: OperationRead},
			fmt.Sprintf("read target does not exist: %q", res.CanonicalPath), nil)
	}
	if tf.secretDenies != nil {
		if derr := tf.secretDenies.CheckResolved(res, OperationRead); derr != nil {
			return ResolveResult{}, rejectionFromErr(ValidateWriteRequest{RequestedPath: res.AbsolutePath, Operation: OperationRead}, "", ReasonSecretDenied, derr)
		}
	}
	if !tf.readAllowed(res.CanonicalPath) {
		return ResolveResult{}, rejectionForTaskFS(FsCodeOutOfLease, res.AbsolutePath, OperationRead,
			fmt.Sprintf("read target %q is outside task read scope", res.CanonicalPath))
	}
	if tf.attempts != nil {
		if rej := tf.checkAttemptRoot(res.AbsolutePath, res.CanonicalPath, OperationRead); rej != nil {
			return ResolveResult{}, rej
		}
	}
	return res, nil
}

func (tf *TaskFilesystem) readAllowed(canonical string) bool {
	if tf == nil || strings.TrimSpace(canonical) == "" {
		return false
	}
	for _, root := range tf.readRoots {
		root = strings.TrimSpace(root)
		if root == "" {
			continue
		}
		rr, err := ResolvePath(root, tf.options())
		if err != nil || strings.TrimSpace(rr.CanonicalPath) == "" {
			continue
		}
		if pathWithin(canonical, rr.CanonicalPath) {
			return true
		}
	}
	for _, g := range tf.plan.Grants {
		if strings.TrimSpace(g.LeaseID) == "" || !isPathResource(g.Resource) {
			continue
		}
		if strings.TrimSpace(g.TaskID) != tf.taskID || normalizedAttempt(g.Attempt) != tf.attempt {
			continue
		}
		if tf.logicalTaskID != "" {
			if logicalTaskIDOrTaskID(g) != tf.logicalTaskID {
				continue
			}
		} else if strings.TrimSpace(g.LogicalTaskID) != "" {
			continue
		}
		gr, err := ResolvePath(strings.TrimSpace(g.Resource.Value), tf.options())
		if err != nil || strings.TrimSpace(gr.CanonicalPath) == "" {
			continue
		}
		if pathWithin(canonical, gr.CanonicalPath) {
			return true
		}
	}
	return false
}

// ReadFile performs CheckRead then a same-handle no-follow read. Returns canonical
// path and raw file bytes; errors are structured *FsRejection (fail-closed).
func (tf *TaskFilesystem) ReadFile(ctx context.Context, target string) (canonical string, content []byte, err error) {
	if tf == nil {
		return "", nil, rejectionForTaskFS(FsCodeInvalidRequest, target, OperationRead, "nil task filesystem")
	}
	if cerr := ctxErr(ctx); cerr != nil {
		return "", nil, rejectionFromErr(ValidateWriteRequest{RequestedPath: target, Operation: OperationRead}, "", FsCodeIOError, cerr)
	}
	res, rej := tf.CheckRead(target)
	if rej != nil {
		return "", nil, rej
	}
	req := ValidateWriteRequest{
		RequestedPath: res.AbsolutePath,
		Operation:     OperationRead,
		LogicalTaskID: tf.logicalTaskID,
		TaskID:        tf.taskID,
		Attempt:       tf.attempt,
	}
	h, herr := platformOpenExisting(res.AbsolutePath, fsAccessRead, false)
	if herr != nil {
		return "", nil, rejectionFromHandleErr(req, "", FsCodeIOError, "open read handle failed", herr)
	}
	v, rej := validateOpenedHandle(h, res, req, "")
	if rej != nil {
		return "", nil, rej
	}
	defer func() { _ = v.Close() }()
	data, rerr := v.handle.platformReadAll()
	if rerr != nil {
		return "", nil, rejectionFromHandleErr(req, "", FsCodeIOError, "read via validated handle failed", rerr)
	}
	return res.CanonicalPath, data, nil
}
