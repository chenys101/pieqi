package sandbox

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// M2-9：TaskFilesystem 是某一任务 Attempt 的 Filesystem Service 绑定。
//
// 把 (LeasePlan, TaskID, Attempt) 与同句柄 FilesystemService 绑定为一个最小写面：
//   - 所有操作都必须从显式 LeasePlan 中选出覆盖目标的租约（按 operation + path 包含关系）；
//   - 无匹配租约/无服务/无 taskID 一律 fail-closed（返回结构化 *FsRejection）；
//   - 不自带任何裸 os 写路径；写入统一经 FilesystemService 的同句柄校验与句柄写。
//
// 非沙箱路径不构造本对象（核心/agent 保持原行为）；沙箱任务缺 provider 时调用方
// 也必须 fail-closed，绝不回退到裸写。

// TaskFilesystemOptions 构造 TaskFilesystem 的输入。
type TaskFilesystemOptions struct {
	Service                FilesystemService
	Plan                   LeasePlan
	LogicalTaskID          string
	TaskID                 string
	Attempt                int
	BaseDir                string
	AuthorizedReparsePaths []string
	Forbidden              *ForbiddenSet
	// SecretDenies 可选：显式秘密 deny 检查（M2-11/M5-6）；设置后宿主代写路径在发往
	// fs-helper 之前按显式 deny 拒绝写/删/改名/建目录（含 rename 目标），不绕过 deny。
	SecretDenies SecretDenyChecker
	// Attempts 可选：M4-2 Attempt 身份/根归属注册表；设置后旧/伪造 Attempt 与跨 Attempt 根拒绝。
	Attempts *AttemptRegistry
	// ReadRoots 可选：ACP ReadTextFile 允许读取的任务私有根（如沙箱任务私有 HOME/config）；
	// LeasePlan 路径根始终可读。
	ReadRoots []string
}

// TaskFilesystem 绑定某一任务 Attempt 的 Filesystem Service 写入口。
type TaskFilesystem struct {
	service       FilesystemService
	plan          LeasePlan
	logicalTaskID string
	taskID        string
	attempt       int
	baseDir       string
	reparse       []string
	forbidden     *ForbiddenSet
	secretDenies  SecretDenyChecker
	attempts      *AttemptRegistry
	readRoots     []string
}

// NewTaskFilesystem 构造 TaskFilesystem（不执行 I/O；具体操作逐次校验，缺服务 fail-closed）。
func NewTaskFilesystem(opts TaskFilesystemOptions) *TaskFilesystem {
	attempt := opts.Attempt
	if attempt <= 0 {
		attempt = 1
	}
	return &TaskFilesystem{
		service:       opts.Service,
		plan:          opts.Plan,
		logicalTaskID: strings.TrimSpace(opts.LogicalTaskID),
		taskID:        strings.TrimSpace(opts.TaskID),
		attempt:       attempt,
		baseDir:       strings.TrimSpace(opts.BaseDir),
		reparse:       append([]string(nil), opts.AuthorizedReparsePaths...),
		forbidden:     opts.Forbidden,
		secretDenies:  opts.SecretDenies,
		attempts:      opts.Attempts,
		readRoots:     append([]string(nil), opts.ReadRoots...),
	}
}

// AttemptIdentity 返回本 TaskFilesystem 绑定的执行身份（M4-2）。
func (tf *TaskFilesystem) AttemptIdentity() AttemptIdentity {
	if tf == nil {
		return AttemptIdentity{}
	}
	return AttemptIdentity{LogicalTaskID: tf.logicalTaskID, TaskID: tf.taskID, Attempt: tf.attempt}.Normalize()
}

// AttemptRegistry 返回绑定的 Attempt 注册表（可能为 nil）。
func (tf *TaskFilesystem) AttemptRegistry() *AttemptRegistry {
	if tf == nil {
		return nil
	}
	return tf.attempts
}

func (tf *TaskFilesystem) checkAttemptActive(target string, op Operation) *FsRejection {
	if tf == nil || tf.attempts == nil {
		return nil
	}
	if err := tf.attempts.CheckActive(tf.AttemptIdentity()); err != nil {
		return rejectionForTaskFS(FsCodeOutOfLease, target, op, "attempt identity rejected: "+err.Error())
	}
	return nil
}

func (tf *TaskFilesystem) checkAttemptRoot(target, canonical string, op Operation) *FsRejection {
	if tf == nil || tf.attempts == nil {
		return nil
	}
	if err := tf.attempts.CheckRoot(tf.AttemptIdentity(), canonical, tf.options()); err != nil {
		return rejectionForTaskFS(FsCodeOutOfLease, target, op, "cross-attempt root rejected: "+err.Error())
	}
	return nil
}

func (tf *TaskFilesystem) checkSecretResolved(res ResolveResult, op Operation) error {
	if tf == nil || tf.secretDenies == nil {
		return nil
	}
	if scoped, ok := tf.secretDenies.(TaskSecretDenyChecker); ok {
		return scoped.CheckResolvedForTask(tf.taskID, tf.attempt, res, op)
	}
	return tf.secretDenies.CheckResolved(res, op)
}

// IsFsHelperBacked 报告该 TaskFilesystem 是否绑定了独立 fs-helper 子进程服务。
// M3-4（G7）：沙箱模式只允许 provider 产出 helper-backed 实例，核心层据此强制 fail-closed。
func (tf *TaskFilesystem) IsFsHelperBacked() bool {
	if tf == nil || tf.service == nil {
		return false
	}
	marker, ok := tf.service.(interface{ FsHelperBacked() bool })
	return ok && marker.FsHelperBacked()
}

// Close 关闭绑定的服务（若实现 io.Closer，例如 fs-helper 子进程/令牌回收）；幂等。
func (tf *TaskFilesystem) Close() error {
	if tf == nil || tf.service == nil {
		return nil
	}
	if c, ok := tf.service.(interface{ Close() error }); ok {
		return c.Close()
	}
	return nil
}

// HelperPID 返回 helper 子进程 PID（非 helper 服务/流客户端为 0），供诊断/测试回收检查。
func (tf *TaskFilesystem) HelperPID() int {
	if tf == nil || tf.service == nil {
		return 0
	}
	if p, ok := tf.service.(interface{ PID() int }); ok {
		return p.PID()
	}
	return 0
}

func rejectionForTaskFS(code, target string, op Operation, detail string) *FsRejection {
	if code == "" {
		code = FsCodeInvalidRequest
	}
	return &FsRejection{
		Code:          code,
		RequestedPath: target,
		Operation:     op,
		Detail:        detail,
	}
}

func (tf *TaskFilesystem) options() ResolveOptions {
	if tf == nil {
		return ResolveOptions{}
	}
	return ResolveOptions{BaseDir: tf.baseDir, AuthorizedReparsePaths: tf.reparse}
}

func (tf *TaskFilesystem) resolve(target string, op Operation) (ResolveResult, *FsRejection) {
	p := strings.TrimSpace(target)
	if p == "" {
		return ResolveResult{}, rejectionForTaskFS(FsCodeInvalidRequest, target, op, "requested path is required")
	}
	res, err := ResolvePath(p, tf.options())
	if err != nil {
		code := ReasonCode(err)
		if code == "" {
			code = FsCodeInvalidRequest
		}
		return ResolveResult{}, &FsRejection{
			Code:          code,
			RequestedPath: p,
			Operation:     op,
			Detail:        err.Error(),
			Err:           err,
		}
	}
	return res, nil
}

// requestFor 解析目标路径并从 LeasePlan 选择覆盖该目标的最具体租约。
func (tf *TaskFilesystem) requestFor(target string, op Operation) (ValidateWriteRequest, *FsRejection) {
	if tf == nil {
		return ValidateWriteRequest{}, rejectionForTaskFS(FsCodeInvalidRequest, target, op, "nil task filesystem")
	}
	if tf.service == nil {
		return ValidateWriteRequest{}, rejectionForTaskFS(FsCodeInvalidRequest, target, op, "filesystem service is required")
	}
	if tf.taskID == "" {
		return ValidateWriteRequest{}, rejectionForTaskFS(FsCodeInvalidRequest, target, op, "task id is required")
	}
	if _, ok := accessForOperation(op); !ok {
		return ValidateWriteRequest{}, rejectionForTaskFS(FsCodeOperationNotAllowed, target, op,
			fmt.Sprintf("unsupported operation %q", op))
	}
	if rej := tf.checkAttemptActive(target, op); rej != nil {
		return ValidateWriteRequest{}, rej
	}
	targetRes, rej := tf.resolve(target, op)
	if rej != nil {
		return ValidateWriteRequest{}, rej
	}
	if derr := tf.checkSecretResolved(targetRes, op); derr != nil {
		return ValidateWriteRequest{}, rejectionFromErr(ValidateWriteRequest{RequestedPath: targetRes.AbsolutePath, Operation: op}, "", ReasonSecretDenied, derr)
	}
	var best *LeaseGrant
	bestLen := -1
	anyMatchingOp := false
	for i := range tf.plan.Grants {
		g := tf.plan.Grants[i]
		if strings.TrimSpace(g.LeaseID) == "" || !isPathResource(g.Resource) {
			continue
		}
		if g.Operation != op {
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
			// 显式 LogicalTaskID 绑定必须与请求身份同时存在；缺省不能绕过绑定。
			continue
		}
		anyMatchingOp = true
		grantRes, gerr := ResolvePath(strings.TrimSpace(g.Resource.Value), tf.options())
		if gerr != nil {
			continue
		}
		if !pathWithin(targetRes.CanonicalPath, grantRes.CanonicalPath) {
			continue
		}
		if len(grantRes.CanonicalPath) > bestLen {
			bestLen = len(grantRes.CanonicalPath)
			gcopy := g
			best = &gcopy
		}
	}
	if best == nil {
		code := FsCodeLeaseNotFound
		if anyMatchingOp {
			code = FsCodeOutOfLease
		}
		return ValidateWriteRequest{}, rejectionForTaskFS(code, targetRes.AbsolutePath, op,
			fmt.Sprintf("no LeasePlan grant allows %q on %q", op, targetRes.CanonicalPath))
	}
	if tf.attempts != nil {
		if _, err := claimGrantRoot(tf.attempts, tf.AttemptIdentity(), *best, tf.options()); err != nil {
			return ValidateWriteRequest{}, rejectionForTaskFS(FsCodeOutOfLease, targetRes.AbsolutePath, op,
				"attempt root rejected: "+err.Error())
		}
		if rej := tf.checkAttemptRoot(targetRes.AbsolutePath, targetRes.CanonicalPath, op); rej != nil {
			return ValidateWriteRequest{}, rej
		}
	}
	req := ValidateWriteRequest{
		Plan:                   tf.plan,
		LeaseID:                best.LeaseID,
		Operation:              op,
		RequestedPath:          targetRes.AbsolutePath,
		LogicalTaskID:          tf.logicalTaskID,
		TaskID:                 tf.taskID,
		Attempt:                tf.attempt,
		Principal:              AttemptPrincipal(tf.taskID, tf.attempt),
		BaseDir:                tf.baseDir,
		AuthorizedReparsePaths: tf.reparse,
		Forbidden:              tf.forbidden,
	}
	return req, nil
}

// EnsureDir 通过 Filesystem Service 校验并创建目录（同句柄语义）。
func (tf *TaskFilesystem) EnsureDir(ctx context.Context, dir string) error {
	req, rej := tf.requestFor(dir, OperationWrite)
	if rej != nil {
		return rej
	}
	if rej := tf.service.EnsureDir(ctx, req); rej != nil {
		return rej
	}
	return nil
}

// WriteFile 通过 Filesystem Service 写入文件（必要时先经 EnsureDir 创建父目录），
// 返回校验后的 canonical 路径。
func (tf *TaskFilesystem) WriteFile(ctx context.Context, target string, content []byte) (string, error) {
	req, rej := tf.requestFor(target, OperationWrite)
	if rej != nil {
		return "", rej
	}
	parent := filepath.Dir(req.RequestedPath)
	if sameResolvedPath(parent, req.RequestedPath) {
		return "", rejectionForTaskFS(FsCodeInvalidRequest, target, OperationWrite, "target has no parent directory")
	}
	preq, prej := tf.requestFor(parent, OperationWrite)
	if prej != nil {
		return "", prej
	}
	if rej := tf.service.EnsureDir(ctx, preq); rej != nil {
		return "", rej
	}
	canonical, rej := tf.service.PutFile(ctx, req, content)
	if rej != nil {
		return "", rej
	}
	if canonical == "" {
		canonical = req.RequestedPath
	}
	return canonical, nil
}

// ValidateDelete 仅做删除授权/路径同句柄预检（不执行删除）；供宿主 git 路径删除前
// 确认沙箱任务租约覆盖目标（M2-9f 越界 fail-closed）。
func (tf *TaskFilesystem) ValidateDelete(ctx context.Context, target string) error {
	req, rej := tf.requestFor(target, OperationDelete)
	if rej != nil {
		return rej
	}
	v, rej := tf.service.ValidateWrite(ctx, req)
	if rej != nil {
		return rej
	}
	if v != nil {
		return v.Close()
	}
	return nil
}

// Delete 通过 Filesystem Service 删除文件（同句柄校验父目录与目标句柄）。
func (tf *TaskFilesystem) Delete(ctx context.Context, target string) error {
	req, rej := tf.requestFor(target, OperationDelete)
	if rej != nil {
		return rej
	}
	if rej := tf.service.Delete(ctx, req); rej != nil {
		return rej
	}
	return nil
}

// Rename 通过 Filesystem Service 移动文件（同时校验源与目标父目录句柄）。
func (tf *TaskFilesystem) Rename(ctx context.Context, src, dst string) error {
	req, rej := tf.requestFor(src, OperationMove)
	if rej != nil {
		return rej
	}
	if rej := tf.checkAttemptActive(dst, OperationMove); rej != nil {
		return rej
	}
	dstRes, rej := tf.resolve(dst, OperationMove)
	if rej != nil {
		return rej
	}
	if derr := tf.checkSecretResolved(dstRes, OperationMove); derr != nil {
		return rejectionFromErr(ValidateWriteRequest{RequestedPath: dstRes.AbsolutePath, Operation: OperationMove}, "", ReasonSecretDenied, derr)
	}
	if rej := tf.checkAttemptRoot(dstRes.AbsolutePath, dstRes.CanonicalPath, OperationMove); rej != nil {
		return rej
	}
	if rej := tf.service.Rename(ctx, req, dstRes.AbsolutePath); rej != nil {
		return rej
	}
	return nil
}

// DeleteTree 递归删除目录树：逐项经 TaskFilesystem.Delete 走 Filesystem Service 同句柄校验，
// 不跟随 reparse/symlink（遇 reparse 直接 fail-closed）；最后删除根目录。
// 用于沙箱任务上下文清理 worktree（M2-9f），替代裸 os.RemoveAll。
func (tf *TaskFilesystem) DeleteTree(ctx context.Context, target string) error {
	if _, rej := tf.requestFor(target, OperationDelete); rej != nil {
		return rej
	}
	res, rej := tf.resolve(target, OperationDelete)
	if rej != nil {
		return rej
	}
	root := res.AbsolutePath
	info, err := os.Lstat(root)
	if err != nil {
		if os.IsNotExist(err) {
			return rejectionForTaskFS(FsCodeNotFound, target, OperationDelete, "target does not exist")
		}
		code := ReasonCode(err)
		if code == "" {
			code = FsCodeIOError
		}
		return rejectionForTaskFS(code, target, OperationDelete, "lstat target failed: "+err.Error())
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return rejectionForTaskFS(FsCodeReparseNotFollowed, target, OperationDelete, "refusing to delete reparse point tree")
	}
	if !info.IsDir() {
		return tf.Delete(ctx, target)
	}
	return tf.deleteTreeDir(ctx, root)
}

func (tf *TaskFilesystem) deleteTreeDir(ctx context.Context, dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		code := ReasonCode(err)
		if code == "" {
			code = FsCodeIOError
		}
		return rejectionForTaskFS(code, dir, OperationDelete, "read directory failed: "+err.Error())
	}
	for _, entry := range entries {
		child := filepath.Join(dir, entry.Name())
		info, lerr := os.Lstat(child)
		if lerr != nil {
			code := ReasonCode(lerr)
			if code == "" {
				code = FsCodeIOError
			}
			return rejectionForTaskFS(code, child, OperationDelete, "lstat child failed: "+lerr.Error())
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return rejectionForTaskFS(FsCodeReparseNotFollowed, child, OperationDelete, "refusing to follow reparse point during tree delete")
		}
		if info.IsDir() {
			if err := tf.deleteTreeDir(ctx, child); err != nil {
				return err
			}
			continue
		}
		if err := tf.Delete(ctx, child); err != nil {
			return err
		}
	}
	return tf.Delete(ctx, dir)
}

// FsRejectionCode 提取错误中的结构化拒绝码（兼容 ReasonError）。
func FsRejectionCode(err error) string {
	if err == nil {
		return ""
	}
	var rej *FsRejection
	if errors.As(err, &rej) {
		return rej.Code
	}
	return ReasonCode(err)
}

// IsFsRejectionCode 判断错误是否为指定拒绝码。
func IsFsRejectionCode(err error, code string) bool {
	return code != "" && FsRejectionCode(err) == code
}
