package sandbox

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// M2-7：Filesystem Service 契约 + 同句柄校验库（不接业务写入口）。
//
// 冻结口径（v5 / M0-0 G7）：
//   - 输入 LeasePlan / LeaseID / Operation / RequestedPath，返回校验后的句柄/身份/真实路径
//     或结构化拒绝；不暴露任意路径写 API（所有操作必须携带 LeasePlan+LeaseID）；
//   - 同一句柄语义：以不跟随 reparse 的方式打开（FILE_FLAG_OPEN_REPARSE_POINT 等）→
//     从该句柄取最终路径/卷 ID/文件 ID → 校验 → 经同一句柄执行写/删除/重命名；
//   - 创建校验父目录句柄；删除/重命名校验父目录句柄；重命名同时校验源与目标句柄；
//   - 不匹配/越界 fail-closed；句柄必须显式 Close（ValidateWrite/CreateFile 返回的句柄由调用方关闭）。
//   - Windows 为第一实现；非 Windows 提供同形状占位并返回 unsupported_platform。

// 结构化拒绝原因码（路径类原因码复用 Reason*）。
const (
	FsCodeInvalidRequest      = "invalid_request"
	FsCodeLeaseNotFound       = "lease_not_found"
	FsCodeOperationNotAllowed = "operation_not_allowed"
	FsCodeOutOfLease          = "out_of_lease"
	FsCodeIdentityMismatch    = "identity_mismatch"
	FsCodeReparseNotFollowed  = "reparse_not_followed"
	FsCodeAlreadyExists       = "already_exists"
	FsCodeNotFound            = "not_found"
	FsCodeIOError             = "io_error"
	FsCodeUnsupportedPlatform = "unsupported_platform"
)

var errFsUnsupported = errors.New("sandbox: filesystem service unsupported on this platform")

// ValidateWriteRequest 一次写/删除/重命名校验请求。
type ValidateWriteRequest struct {
	Plan          LeasePlan `json:"plan"`
	LeaseID       string    `json:"lease_id"`
	Operation     Operation `json:"operation"`
	RequestedPath string    `json:"requested_path"`

	// 可选身份/上下文约束（提供则必须与租约匹配）。
	LogicalTaskID string `json:"logical_task_id,omitempty"`
	TaskID        string `json:"task_id,omitempty"`
	Attempt       int    `json:"attempt,omitempty"`
	Principal     string `json:"principal,omitempty"`

	// 解析上下文（与 ResolveOptions 一致）。
	BaseDir                string        `json:"-"`
	AuthorizedReparsePaths []string      `json:"-"`
	Forbidden              *ForbiddenSet `json:"-"`
	// SecretDenies 可选：显式秘密 deny 检查（M2-11；不依赖未授权）。
	SecretDenies SecretDenyChecker `json:"-"`
	// attempts 可选（M4-2）：服务级 AttemptRegistry，由构造器/helper 服务端注入。
	attempts *AttemptRegistry
}

// ValidatedWrite 校验通过后的句柄/身份/真实路径（Close 释放底层句柄）。
type ValidatedWrite struct {
	LeaseID       string       `json:"lease_id"`
	Operation     Operation    `json:"operation"`
	RequestedPath string       `json:"requested_path"`
	CanonicalPath string       `json:"canonical_path"`
	Identity      FileIdentity `json:"identity"`
	IsReparse     bool         `json:"is_reparse"`

	handle *fsHandle
	closed bool
}

// Valid 报告校验句柄是否仍打开。
func (v *ValidatedWrite) Valid() bool {
	return v != nil && v.handle != nil && !v.closed
}

// Close 关闭底层句柄（幂等）。
func (v *ValidatedWrite) Close() error {
	if v == nil || v.handle == nil || v.closed {
		return nil
	}
	v.closed = true
	return v.handle.Close()
}

// Write 经同一已校验句柄写入（不提供任意路径写 API）。
func (v *ValidatedWrite) Write(data []byte) error {
	if !v.Valid() {
		return errors.New("sandbox: validated handle is not open")
	}
	return v.handle.platformWrite(data)
}

// FsRejection 结构化拒绝（fail-closed）。
type FsRejection struct {
	Code          string    `json:"code"`
	RequestedPath string    `json:"requested_path,omitempty"`
	CanonicalPath string    `json:"canonical_path,omitempty"`
	LeaseID       string    `json:"lease_id,omitempty"`
	Operation     Operation `json:"operation,omitempty"`
	Detail        string    `json:"detail,omitempty"`
	Err           error     `json:"-"`
}

// ReasonCode 实现统一原因码提取（ReasonCode(err)）。
func (r *FsRejection) ReasonCode() string {
	if r == nil {
		return ""
	}
	return r.Code
}

func (r *FsRejection) Error() string {
	if r == nil {
		return ""
	}
	msg := "sandbox fs rejection: " + r.Code
	if r.RequestedPath != "" {
		msg += fmt.Sprintf(" path=%q", r.RequestedPath)
	}
	if r.Detail != "" {
		msg += ": " + r.Detail
	}
	return msg
}

func (r *FsRejection) Unwrap() error {
	if r == nil {
		return nil
	}
	return r.Err
}

// FilesystemService 宿主写服务契约（所有方法都要求 LeasePlan+LeaseID 授权；不暴露任意路径写 API）。
type FilesystemService interface {
	ValidateWrite(ctx context.Context, req ValidateWriteRequest) (*ValidatedWrite, *FsRejection)
	WriteFile(ctx context.Context, req ValidateWriteRequest, content []byte) *FsRejection
	// PutFile 经同句柄校验写入：目标已存在走 ValidateWrite，不存在走 CreateFile(父句柄)；
	// 返回校验后的 canonical 路径。M2-9：宿主写入口统一走这里，不接受裸路径写。
	PutFile(ctx context.Context, req ValidateWriteRequest, content []byte) (string, *FsRejection)
	CreateFile(ctx context.Context, req ValidateWriteRequest) (*ValidatedWrite, *FsRejection)
	Delete(ctx context.Context, req ValidateWriteRequest) *FsRejection
	Rename(ctx context.Context, req ValidateWriteRequest, destinationPath string) *FsRejection
	// EnsureDir 经父目录句柄逐级创建/校验目录（MkdirAll 的同句柄语义；不暴露任意路径写 API）。
	EnsureDir(ctx context.Context, req ValidateWriteRequest) *FsRejection
}

type sameHandleFS struct {
	attempts *AttemptRegistry
}

// NewFilesystemService 构造同句柄 Filesystem Service（Windows 真实现；非 Windows 返回 unsupported）。
func NewFilesystemService() FilesystemService {
	return &sameHandleFS{}
}

// NewFilesystemServiceWithAttempts 构造带 AttemptRegistry 的同句柄服务（M4-2）：
// 请求必须携带 (LogicalTaskID, TaskID, Attempt) 且为活跃 Attempt，旧/伪造身份与跨 Attempt 根拒绝。
func NewFilesystemServiceWithAttempts(reg *AttemptRegistry) FilesystemService {
	return &sameHandleFS{attempts: reg}
}

func (s *sameHandleFS) attachAttempts(req ValidateWriteRequest) ValidateWriteRequest {
	if s != nil && s.attempts != nil {
		req.attempts = s.attempts
	}
	return req
}

func newFsRejection(code string, req ValidateWriteRequest, detail string, err error) *FsRejection {
	if code == "" {
		code = FsCodeInvalidRequest
	}
	return &FsRejection{
		Code:          code,
		RequestedPath: req.RequestedPath,
		LeaseID:       req.LeaseID,
		Operation:     req.Operation,
		Detail:        detail,
		Err:           err,
	}
}

func rejectionFromErr(req ValidateWriteRequest, leaseID, fallbackCode string, err error) *FsRejection {
	code := ReasonCode(err)
	if code == "" {
		code = fallbackCode
	}
	detail := err.Error()
	if detail == "" {
		detail = code
	}
	return &FsRejection{
		Code:          code,
		RequestedPath: req.RequestedPath,
		LeaseID:       leaseID,
		Operation:     req.Operation,
		Detail:        detail,
		Err:           err,
	}
}

func rejectionFromHandleErr(req ValidateWriteRequest, leaseID, fallbackCode, detail string, err error) *FsRejection {
	code := fallbackCode
	if errors.Is(err, errFsUnsupported) {
		code = FsCodeUnsupportedPlatform
	} else if isNotExistFS(err) {
		code = FsCodeNotFound
	}
	if detail == "" && err != nil {
		detail = err.Error()
	}
	return &FsRejection{
		Code:          code,
		RequestedPath: req.RequestedPath,
		LeaseID:       leaseID,
		Operation:     req.Operation,
		Detail:        detail,
		Err:           err,
	}
}

func ctxErr(ctx context.Context) error {
	if ctx == nil {
		return nil
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
		return nil
	}
}

type fsAccessLevel int

const (
	fsAccessRead fsAccessLevel = iota
	fsAccessWrite
	fsAccessDelete
	fsAccessDir
)

func accessForOperation(op Operation) (fsAccessLevel, bool) {
	switch op {
	case OperationRead:
		return fsAccessRead, true
	case OperationWrite:
		return fsAccessWrite, true
	case OperationDelete, OperationMove:
		return fsAccessDelete, true
	default:
		return 0, false
	}
}

func isMutationOperation(op Operation) bool {
	switch op {
	case OperationWrite, OperationDelete, OperationMove:
		return true
	default:
		return false
	}
}

func validateWriteLease(req ValidateWriteRequest) (LeaseGrant, *FsRejection) {
	leaseID := strings.TrimSpace(req.LeaseID)
	if leaseID == "" {
		return LeaseGrant{}, newFsRejection(FsCodeLeaseNotFound, req, "lease id is required", nil)
	}
	var grant LeaseGrant
	found := false
	for _, g := range req.Plan.Grants {
		if g.LeaseID == leaseID {
			grant = g
			found = true
			break
		}
	}
	if !found {
		return LeaseGrant{}, newFsRejection(FsCodeLeaseNotFound, req, fmt.Sprintf("lease %q not in LeasePlan", leaseID), nil)
	}
	if !isPathResource(grant.Resource) {
		return LeaseGrant{}, newFsRejection(FsCodeOperationNotAllowed, req, fmt.Sprintf("lease %q resource %q is not a path", leaseID, grant.Resource.String()), nil)
	}
	if grant.Operation != req.Operation {
		return LeaseGrant{}, newFsRejection(FsCodeOperationNotAllowed, req,
			fmt.Sprintf("lease %q operation %q does not allow %q", leaseID, grant.Operation, req.Operation), nil)
	}
	if _, ok := accessForOperation(req.Operation); !ok {
		return LeaseGrant{}, newFsRejection(FsCodeOperationNotAllowed, req, fmt.Sprintf("unsupported operation %q", req.Operation), nil)
	}
	hasIdentity := strings.TrimSpace(req.TaskID) != "" || strings.TrimSpace(req.LogicalTaskID) != "" ||
		strings.TrimSpace(req.Principal) != "" || req.Attempt > 0
	if taskID := strings.TrimSpace(req.TaskID); taskID != "" && strings.TrimSpace(grant.TaskID) != taskID {
		return LeaseGrant{}, newFsRejection(FsCodeOutOfLease, req, fmt.Sprintf("lease %q task %q != %q", leaseID, grant.TaskID, taskID), nil)
	}
	if logical := strings.TrimSpace(req.LogicalTaskID); logical != "" && logicalTaskIDOrTaskID(grant) != logical {
		return LeaseGrant{}, newFsRejection(FsCodeOutOfLease, req, fmt.Sprintf("lease %q logical task %q != %q", leaseID, logicalTaskIDOrTaskID(grant), logical), nil)
	}
	if hasIdentity {
		reqAttempt := normalizedAttempt(req.Attempt)
		if normalizedAttempt(grant.Attempt) != reqAttempt {
			return LeaseGrant{}, newFsRejection(FsCodeOutOfLease, req, fmt.Sprintf("lease %q attempt %d != %d", leaseID, normalizedAttempt(grant.Attempt), reqAttempt), nil)
		}
		if strings.TrimSpace(req.LogicalTaskID) == "" && strings.TrimSpace(grant.LogicalTaskID) != "" &&
			logicalTaskIDOrTaskID(grant) != strings.TrimSpace(grant.TaskID) {
			return LeaseGrant{}, newFsRejection(FsCodeOutOfLease, req, fmt.Sprintf("lease %q requires matching logical_task_id", leaseID), nil)
		}
	}
	if p := strings.TrimSpace(req.Principal); p != "" && grant.Principal != p {
		return LeaseGrant{}, newFsRejection(FsCodeOutOfLease, req, fmt.Sprintf("lease %q principal mismatch", leaseID), nil)
	}
	if strings.TrimSpace(grant.Resource.Value) == "" {
		return LeaseGrant{}, newFsRejection(FsCodeInvalidRequest, req, "lease resource path is empty", nil)
	}
	return grant, nil
}

type writeContext struct {
	req      ValidateWriteRequest
	grant    LeaseGrant
	opts     ResolveOptions
	leaseRes ResolveResult
}

func prepareWriteContext(req ValidateWriteRequest) (*writeContext, *FsRejection) {
	grant, rej := validateWriteLease(req)
	if rej != nil {
		return nil, rej
	}
	opts := ResolveOptions{BaseDir: req.BaseDir, AuthorizedReparsePaths: req.AuthorizedReparsePaths}
	if req.attempts != nil {
		if strings.TrimSpace(req.TaskID) == "" || strings.TrimSpace(req.LogicalTaskID) == "" || req.Attempt <= 0 {
			return nil, newFsRejection(FsCodeOutOfLease, req, "attempt identity (logical_task_id/task_id/attempt) is required", nil)
		}
		id := AttemptIdentity{LogicalTaskID: req.LogicalTaskID, TaskID: req.TaskID, Attempt: req.Attempt}.Normalize()
		if err := req.attempts.CheckActive(id); err != nil {
			return nil, newFsRejection(FsCodeOutOfLease, req, "attempt identity rejected: "+err.Error(), err)
		}
		if isPathResource(grant.Resource) {
			if _, err := claimGrantRoot(req.attempts, id, grant, opts); err != nil {
				return nil, newFsRejection(FsCodeOutOfLease, req, "attempt root rejected: "+err.Error(), err)
			}
		}
	}
	leaseRes, err := ResolvePath(grant.Resource.Value, opts)
	if err != nil {
		return nil, rejectionFromErr(req, grant.LeaseID, FsCodeInvalidRequest, err)
	}
	return &writeContext{req: req, grant: grant, opts: opts, leaseRes: leaseRes}, nil
}

func resolveTargetWithinLease(wc *writeContext, targetPath string) (ResolveResult, *FsRejection) {
	tr, err := ResolvePath(targetPath, wc.opts)
	if err != nil {
		return ResolveResult{}, rejectionFromErr(wc.req, wc.grant.LeaseID, FsCodeInvalidRequest, err)
	}
	if !pathWithin(tr.CanonicalPath, wc.leaseRes.CanonicalPath) {
		return ResolveResult{}, newFsRejection(FsCodeOutOfLease, wc.req,
			fmt.Sprintf("resolved target %q is outside lease %q (%q)", tr.CanonicalPath, wc.grant.LeaseID, wc.leaseRes.CanonicalPath), nil)
	}
	if wc.req.Forbidden != nil {
		if _, ferr := wc.req.Forbidden.checkPathResolved(targetPath, wc.opts, &tr); ferr != nil {
			return ResolveResult{}, rejectionFromErr(wc.req, wc.grant.LeaseID, ReasonForbiddenPath, ferr)
		}
	}
	if wc.req.SecretDenies != nil {
		var derr error
		if scoped, ok := wc.req.SecretDenies.(TaskSecretDenyChecker); ok && strings.TrimSpace(wc.req.TaskID) != "" {
			derr = scoped.CheckResolvedForTask(wc.req.TaskID, wc.req.Attempt, tr, wc.req.Operation)
		} else {
			derr = wc.req.SecretDenies.CheckResolved(tr, wc.req.Operation)
		}
		if derr != nil {
			return ResolveResult{}, rejectionFromErr(wc.req, wc.grant.LeaseID, ReasonSecretDenied, derr)
		}
	}
	if wc.req.attempts != nil {
		id := AttemptIdentity{LogicalTaskID: wc.req.LogicalTaskID, TaskID: wc.req.TaskID, Attempt: wc.req.Attempt}.Normalize()
		if aerr := wc.req.attempts.CheckRoot(id, tr.CanonicalPath, wc.opts); aerr != nil {
			return ResolveResult{}, newFsRejection(FsCodeOutOfLease, wc.req, "cross-attempt root rejected: "+aerr.Error(), aerr)
		}
	}
	if isMutationOperation(wc.req.Operation) &&
		(hasPathComponentCase(tr.CanonicalPath, ".git") || hasPathComponentCase(tr.AbsolutePath, ".git")) {
		return ResolveResult{}, newFsRejection(ReasonForbiddenGitPointer, wc.req, "write to .git pointer/metadata denied", nil)
	}
	return tr, nil
}

func hasPathComponentCase(p, name string) bool {
	segs := strings.FieldsFunc(p, func(r rune) bool { return r == '/' || r == rune(92) })
	for _, seg := range segs {
		if strings.EqualFold(seg, name) {
			return true
		}
	}
	return false
}

func validSingleChildName(name string) bool {
	if name == "" || name == "." || name == ".." {
		return false
	}
	if strings.ContainsAny(name, "/:") || strings.Contains(name, string(rune(92))) {
		return false
	}
	return true
}

// checkHandleState 纯校验：reparse 不跟随 + 最终路径/卷 ID/文件 ID 必须与 Resolve 结果一致。
func checkHandleState(expected ResolveResult, identity FileIdentity, finalPath string, isReparse bool, req ValidateWriteRequest, leaseID string) *FsRejection {
	if isReparse {
		return newFsRejection(FsCodeReparseNotFollowed, req,
			fmt.Sprintf("handle refers to reparse point (no-follow): %q", finalPath), nil)
	}
	if !identity.Valid {
		return newFsRejection(FsCodeIdentityMismatch, req, "handle has no valid volume/file identity", nil)
	}
	if finalPath == "" || !sameResolvedPath(finalPath, expected.CanonicalPath) {
		return newFsRejection(FsCodeIdentityMismatch, req,
			fmt.Sprintf("handle final path %q != expected %q", finalPath, expected.CanonicalPath), nil)
	}
	if expected.FileIdentity.Valid {
		if identity.VolumeSerial != expected.FileIdentity.VolumeSerial {
			return newFsRejection(FsCodeIdentityMismatch, req,
				fmt.Sprintf("volume id mismatch: handle=%d expected=%d", identity.VolumeSerial, expected.FileIdentity.VolumeSerial), nil)
		}
		if identity.FileID != expected.FileIdentity.FileID {
			return newFsRejection(FsCodeIdentityMismatch, req,
				fmt.Sprintf("file id mismatch: handle=%d expected=%d", identity.FileID, expected.FileIdentity.FileID), nil)
		}
	}
	return nil
}

func validateOpenedHandle(h *fsHandle, expected ResolveResult, req ValidateWriteRequest, leaseID string) (*ValidatedWrite, *FsRejection) {
	if h == nil {
		return nil, newFsRejection(FsCodeIOError, req, "nil handle", nil)
	}
	identity, err := h.platformIdentity()
	if err != nil {
		_ = h.Close()
		return nil, rejectionFromHandleErr(req, leaseID, FsCodeIOError, "get handle identity failed", err)
	}
	finalPath, err := h.platformFinalPath()
	if err != nil {
		_ = h.Close()
		return nil, rejectionFromHandleErr(req, leaseID, FsCodeIOError, "get handle final path failed", err)
	}
	isRep, err := h.platformIsReparse()
	if err != nil {
		_ = h.Close()
		return nil, rejectionFromHandleErr(req, leaseID, FsCodeIOError, "get handle reparse flag failed", err)
	}
	if rej := checkHandleState(expected, identity, finalPath, isRep, req, leaseID); rej != nil {
		_ = h.Close()
		return nil, rej
	}
	return &ValidatedWrite{
		LeaseID:       leaseID,
		Operation:     req.Operation,
		RequestedPath: req.RequestedPath,
		CanonicalPath: expected.CanonicalPath,
		Identity:      identity,
		IsReparse:     isRep,
		handle:        h,
	}, nil
}

func validateParentDirHandle(wc *writeContext, parentRequested string) (*fsHandle, ResolveResult, *FsRejection) {
	parentRes, rej := resolveTargetWithinLease(wc, parentRequested)
	if rej != nil {
		return nil, ResolveResult{}, rej
	}
	if !parentRes.Exists {
		return nil, ResolveResult{}, newFsRejection(FsCodeNotFound, wc.req,
			fmt.Sprintf("parent directory does not exist: %q", parentRes.CanonicalPath), nil)
	}
	h, err := platformOpenExisting(parentRes.AbsolutePath, fsAccessDir, true)
	if err != nil {
		return nil, ResolveResult{}, rejectionFromHandleErr(wc.req, wc.grant.LeaseID, FsCodeIOError, "open parent directory handle failed", err)
	}
	isDir, err := h.platformIsDir()
	if err != nil {
		_ = h.Close()
		return nil, ResolveResult{}, rejectionFromHandleErr(wc.req, wc.grant.LeaseID, FsCodeIOError, "query parent handle type failed", err)
	}
	if !isDir {
		_ = h.Close()
		return nil, ResolveResult{}, newFsRejection(FsCodeInvalidRequest, wc.req, fmt.Sprintf("parent is not a directory: %q", parentRequested), nil)
	}
	identity, err := h.platformIdentity()
	if err != nil {
		_ = h.Close()
		return nil, ResolveResult{}, rejectionFromHandleErr(wc.req, wc.grant.LeaseID, FsCodeIOError, "get parent handle identity failed", err)
	}
	finalPath, err := h.platformFinalPath()
	if err != nil {
		_ = h.Close()
		return nil, ResolveResult{}, rejectionFromHandleErr(wc.req, wc.grant.LeaseID, FsCodeIOError, "get parent handle final path failed", err)
	}
	isRep, err := h.platformIsReparse()
	if err != nil {
		_ = h.Close()
		return nil, ResolveResult{}, rejectionFromHandleErr(wc.req, wc.grant.LeaseID, FsCodeIOError, "get parent handle reparse flag failed", err)
	}
	if rej := checkHandleState(parentRes, identity, finalPath, isRep, wc.req, wc.grant.LeaseID); rej != nil {
		_ = h.Close()
		return nil, ResolveResult{}, rej
	}
	return h, parentRes, nil
}

// ValidateWrite 校验 LeasePlan/LeaseID/Operation/RequestedPath 并返回不跟随 reparse 的
// 已校验句柄/身份/真实路径；调用方必须 Close。
func (s *sameHandleFS) ValidateWrite(ctx context.Context, req ValidateWriteRequest) (*ValidatedWrite, *FsRejection) {
	req = s.attachAttempts(req)
	if err := ctxErr(ctx); err != nil {
		return nil, rejectionFromErr(req, req.LeaseID, FsCodeIOError, err)
	}
	wc, rej := prepareWriteContext(req)
	if rej != nil {
		return nil, rej
	}
	targetRes, rej := resolveTargetWithinLease(wc, req.RequestedPath)
	if rej != nil {
		return nil, rej
	}
	if !targetRes.Exists {
		return nil, newFsRejection(FsCodeNotFound, req, fmt.Sprintf("target does not exist: %q", targetRes.CanonicalPath), nil)
	}
	access, ok := accessForOperation(req.Operation)
	if !ok {
		return nil, newFsRejection(FsCodeOperationNotAllowed, req, fmt.Sprintf("unsupported operation %q", req.Operation), nil)
	}
	h, err := platformOpenExisting(targetRes.AbsolutePath, access, false)
	if err != nil {
		return nil, rejectionFromHandleErr(req, wc.grant.LeaseID, FsCodeIOError, "open target handle failed", err)
	}
	return validateOpenedHandle(h, targetRes, req, wc.grant.LeaseID)
}

// WriteFile 经同一已校验句柄写入（先校验再写；不暴露无租约的路径写 API）。
func (s *sameHandleFS) WriteFile(ctx context.Context, req ValidateWriteRequest, content []byte) *FsRejection {
	if req.Operation != OperationWrite {
		return newFsRejection(FsCodeOperationNotAllowed, req,
			fmt.Sprintf("WriteFile requires operation %q, got %q", OperationWrite, req.Operation), nil)
	}
	v, rej := s.ValidateWrite(ctx, req)
	if rej != nil {
		return rej
	}
	defer func() { _ = v.Close() }()
	if err := v.handle.platformWrite(content); err != nil {
		return rejectionFromHandleErr(req, v.LeaseID, FsCodeIOError, "write via validated handle failed", err)
	}
	return nil
}

// PutFile 校验并写入文件：已存在 → ValidateWrite + 同句柄 Write；不存在 → 父句柄 CreateFile +
// 同句柄 Write。返回校验后的 canonical 路径。
func (s *sameHandleFS) PutFile(ctx context.Context, req ValidateWriteRequest, content []byte) (string, *FsRejection) {
	req = s.attachAttempts(req)
	if req.Operation != OperationWrite {
		return "", newFsRejection(FsCodeOperationNotAllowed, req,
			fmt.Sprintf("PutFile requires operation %q, got %q", OperationWrite, req.Operation), nil)
	}
	if err := ctxErr(ctx); err != nil {
		return "", rejectionFromErr(req, req.LeaseID, FsCodeIOError, err)
	}
	v, rej := s.ValidateWrite(ctx, req)
	if rej == nil {
		canonical := v.CanonicalPath
		if err := v.Write(content); err != nil {
			_ = v.Close()
			return "", rejectionFromHandleErr(req, v.LeaseID, FsCodeIOError, "write via validated handle failed", err)
		}
		if err := v.Close(); err != nil {
			return "", rejectionFromHandleErr(req, v.LeaseID, FsCodeIOError, "close validated handle failed", err)
		}
		return canonical, nil
	}
	if rej.Code != FsCodeNotFound {
		return "", rej
	}
	cv, crej := s.CreateFile(ctx, req)
	if crej != nil {
		return "", crej
	}
	canonical := cv.CanonicalPath
	if err := cv.Write(content); err != nil {
		_ = cv.Close()
		return "", rejectionFromHandleErr(req, cv.LeaseID, FsCodeIOError, "write created handle failed", err)
	}
	if err := cv.Close(); err != nil {
		return "", rejectionFromHandleErr(req, cv.LeaseID, FsCodeIOError, "close created handle failed", err)
	}
	return canonical, nil
}

// EnsureDir 校验/创建目录：目标已存在则校验目录句柄（不跟随 reparse）；不存在则从租约内
// 最近存在祖先句柄起逐级创建子目录句柄并校验身份/最终路径；任一步失败 fail-closed。
func (s *sameHandleFS) EnsureDir(ctx context.Context, req ValidateWriteRequest) *FsRejection {
	req = s.attachAttempts(req)
	if req.Operation != OperationWrite {
		return newFsRejection(FsCodeOperationNotAllowed, req,
			fmt.Sprintf("EnsureDir requires operation %q, got %q", OperationWrite, req.Operation), nil)
	}
	if err := ctxErr(ctx); err != nil {
		return rejectionFromErr(req, req.LeaseID, FsCodeIOError, err)
	}
	wc, rej := prepareWriteContext(req)
	if rej != nil {
		return rej
	}
	targetRes, rej := resolveTargetWithinLease(wc, req.RequestedPath)
	if rej != nil {
		return rej
	}
	if targetRes.Exists {
		h, err := platformOpenExisting(targetRes.AbsolutePath, fsAccessDir, true)
		if err != nil {
			return rejectionFromHandleErr(req, wc.grant.LeaseID, FsCodeIOError, "open directory handle failed", err)
		}
		v, rej := validateOpenedHandle(h, targetRes, req, wc.grant.LeaseID)
		if rej != nil {
			return rej
		}
		isDir, derr := v.handle.platformIsDir()
		if derr != nil {
			_ = v.Close()
			return rejectionFromHandleErr(req, wc.grant.LeaseID, FsCodeIOError, "query directory handle type failed", derr)
		}
		if cerr := v.Close(); cerr != nil {
			return rejectionFromHandleErr(req, wc.grant.LeaseID, FsCodeIOError, "close directory handle failed", cerr)
		}
		if !isDir {
			return newFsRejection(FsCodeInvalidRequest, req,
				fmt.Sprintf("target is not a directory: %q", targetRes.CanonicalPath), nil)
		}
		return nil
	}
	abs := filepath.Clean(targetRes.AbsolutePath)
	var missing []string
	cur := abs
	for {
		if _, err := os.Stat(cur); err == nil {
			break
		} else if !os.IsNotExist(err) {
			return rejectionFromHandleErr(req, wc.grant.LeaseID, FsCodeIOError, "stat nearest ancestor failed", err)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return newFsRejection(FsCodeNotFound, req, fmt.Sprintf("no existing ancestor for %q", abs), nil)
		}
		missing = append([]string{filepath.Base(cur)}, missing...)
		cur = parent
	}
	parentHandle, parentRes, rej := validateParentDirHandle(wc, cur)
	if rej != nil {
		return rej
	}
	curCanon := parentRes.CanonicalPath
	for _, name := range missing {
		if !validSingleChildName(name) {
			_ = parentHandle.Close()
			return newFsRejection(FsCodeInvalidRequest, req, fmt.Sprintf("invalid directory child name %q", name), nil)
		}
		child, err := platformCreateDirChild(parentHandle, name)
		if err != nil {
			_ = parentHandle.Close()
			return rejectionFromHandleErr(req, wc.grant.LeaseID, FsCodeIOError, "create child directory via parent handle failed", err)
		}
		expected := ResolveResult{CanonicalPath: filepath.Join(curCanon, name)}
		if rej := validateOpenTargetHandle(child, expected, req, wc.grant.LeaseID); rej != nil {
			_ = child.Close()
			_ = parentHandle.Close()
			return rej
		}
		isDir, derr := child.platformIsDir()
		if derr != nil {
			_ = child.Close()
			_ = parentHandle.Close()
			return rejectionFromHandleErr(req, wc.grant.LeaseID, FsCodeIOError, "query created directory handle type failed", derr)
		}
		if !isDir {
			_ = child.Close()
			_ = parentHandle.Close()
			return newFsRejection(FsCodeInvalidRequest, req, "created child is not a directory", nil)
		}
		_ = parentHandle.Close()
		parentHandle = child
		curCanon = expected.CanonicalPath
	}
	if !sameResolvedPath(curCanon, targetRes.CanonicalPath) {
		_ = parentHandle.Close()
		return newFsRejection(FsCodeIdentityMismatch, req,
			fmt.Sprintf("created directory path %q != resolved target %q", curCanon, targetRes.CanonicalPath), nil)
	}
	if err := parentHandle.Close(); err != nil {
		return rejectionFromHandleErr(req, wc.grant.LeaseID, FsCodeIOError, "close created directory handle failed", err)
	}
	return nil
}

// CreateFile 校验父目录句柄后经父句柄相对创建文件，并校验新文件句柄；返回句柄需 Close。
func (s *sameHandleFS) CreateFile(ctx context.Context, req ValidateWriteRequest) (*ValidatedWrite, *FsRejection) {
	req = s.attachAttempts(req)
	if req.Operation != OperationWrite {
		return nil, newFsRejection(FsCodeOperationNotAllowed, req,
			fmt.Sprintf("CreateFile requires operation %q, got %q", OperationWrite, req.Operation), nil)
	}
	if err := ctxErr(ctx); err != nil {
		return nil, rejectionFromErr(req, req.LeaseID, FsCodeIOError, err)
	}
	wc, rej := prepareWriteContext(req)
	if rej != nil {
		return nil, rej
	}
	targetRes, rej := resolveTargetWithinLease(wc, req.RequestedPath)
	if rej != nil {
		return nil, rej
	}
	if targetRes.Exists {
		return nil, newFsRejection(FsCodeAlreadyExists, req, fmt.Sprintf("target already exists: %q", targetRes.CanonicalPath), nil)
	}
	abs := targetRes.AbsolutePath
	parentAbs := filepath.Dir(abs)
	childName := filepath.Base(abs)
	if !validSingleChildName(childName) {
		return nil, newFsRejection(FsCodeInvalidRequest, req, fmt.Sprintf("invalid child name %q", childName), nil)
	}
	parentHandle, parentRes, rej := validateParentDirHandle(wc, parentAbs)
	if rej != nil {
		return nil, rej
	}
	defer func() { _ = parentHandle.Close() }()
	expectedCanon := filepath.Join(parentRes.CanonicalPath, childName)
	if !sameResolvedPath(expectedCanon, targetRes.CanonicalPath) {
		return nil, newFsRejection(FsCodeIdentityMismatch, req,
			fmt.Sprintf("resolved target %q != parent handle path %q", targetRes.CanonicalPath, expectedCanon), nil)
	}
	child, err := platformOpenChild(parentHandle, childName, fsAccessWrite, true)
	if err != nil {
		return nil, rejectionFromHandleErr(req, wc.grant.LeaseID, FsCodeIOError, "create child via parent handle failed", err)
	}
	expected := targetRes
	expected.CanonicalPath = expectedCanon
	expected.FileIdentity = FileIdentity{}
	return validateOpenedHandle(child, expected, req, wc.grant.LeaseID)
}

// Delete 校验父目录句柄与目标句柄后，经同一目标句柄设置删除处置。
func (s *sameHandleFS) Delete(ctx context.Context, req ValidateWriteRequest) *FsRejection {
	req = s.attachAttempts(req)
	if req.Operation != OperationDelete {
		return newFsRejection(FsCodeOperationNotAllowed, req,
			fmt.Sprintf("Delete requires operation %q, got %q", OperationDelete, req.Operation), nil)
	}
	if err := ctxErr(ctx); err != nil {
		return rejectionFromErr(req, req.LeaseID, FsCodeIOError, err)
	}
	wc, rej := prepareWriteContext(req)
	if rej != nil {
		return rej
	}
	targetRes, rej := resolveTargetWithinLease(wc, req.RequestedPath)
	if rej != nil {
		return rej
	}
	if !targetRes.Exists {
		return newFsRejection(FsCodeNotFound, req, fmt.Sprintf("target does not exist: %q", targetRes.CanonicalPath), nil)
	}
	abs := targetRes.AbsolutePath
	parentAbs := filepath.Dir(abs)
	childName := filepath.Base(abs)
	if !validSingleChildName(childName) {
		return newFsRejection(FsCodeInvalidRequest, req, fmt.Sprintf("invalid child name %q", childName), nil)
	}
	parentHandle, parentRes, rej := validateParentDirHandle(wc, parentAbs)
	if rej != nil {
		return rej
	}
	defer func() { _ = parentHandle.Close() }()
	expectedCanon := filepath.Join(parentRes.CanonicalPath, childName)
	if !sameResolvedPath(expectedCanon, targetRes.CanonicalPath) {
		return newFsRejection(FsCodeIdentityMismatch, req,
			fmt.Sprintf("resolved target %q != parent handle path %q", targetRes.CanonicalPath, expectedCanon), nil)
	}
	h, err := platformOpenChild(parentHandle, childName, fsAccessDelete, false)
	if err != nil {
		return rejectionFromHandleErr(req, wc.grant.LeaseID, FsCodeIOError, "open target via parent handle failed", err)
	}
	expected := targetRes
	expected.CanonicalPath = expectedCanon
	if rej := validateOpenTargetHandle(h, expected, req, wc.grant.LeaseID); rej != nil {
		_ = h.Close()
		return rej
	}
	if err := h.platformDelete(); err != nil {
		_ = h.Close()
		return rejectionFromHandleErr(req, wc.grant.LeaseID, FsCodeIOError, "delete via validated handle failed", err)
	}
	if err := h.Close(); err != nil {
		return rejectionFromHandleErr(req, wc.grant.LeaseID, FsCodeIOError, "close deleted handle failed", err)
	}
	return nil
}

func validateOpenTargetHandle(h *fsHandle, expected ResolveResult, req ValidateWriteRequest, leaseID string) *FsRejection {
	identity, err := h.platformIdentity()
	if err != nil {
		return rejectionFromHandleErr(req, leaseID, FsCodeIOError, "get target handle identity failed", err)
	}
	finalPath, err := h.platformFinalPath()
	if err != nil {
		return rejectionFromHandleErr(req, leaseID, FsCodeIOError, "get target handle final path failed", err)
	}
	isRep, err := h.platformIsReparse()
	if err != nil {
		return rejectionFromHandleErr(req, leaseID, FsCodeIOError, "get target handle reparse flag failed", err)
	}
	return checkHandleState(expected, identity, finalPath, isRep, req, leaseID)
}

// Rename 校验源/目标父目录句柄与源句柄后，经源句柄相对目标父句柄重命名。
func (s *sameHandleFS) Rename(ctx context.Context, req ValidateWriteRequest, destinationPath string) *FsRejection {
	req = s.attachAttempts(req)
	if req.Operation != OperationMove {
		return newFsRejection(FsCodeOperationNotAllowed, req,
			fmt.Sprintf("Rename requires operation %q, got %q", OperationMove, req.Operation), nil)
	}
	if err := ctxErr(ctx); err != nil {
		return rejectionFromErr(req, req.LeaseID, FsCodeIOError, err)
	}
	wc, rej := prepareWriteContext(req)
	if rej != nil {
		return rej
	}
	srcRes, rej := resolveTargetWithinLease(wc, req.RequestedPath)
	if rej != nil {
		return rej
	}
	if !srcRes.Exists {
		return newFsRejection(FsCodeNotFound, req, fmt.Sprintf("source does not exist: %q", srcRes.CanonicalPath), nil)
	}
	dstRes, rej := resolveTargetWithinLease(wc, destinationPath)
	if rej != nil {
		return rej
	}
	if dstRes.Exists {
		return newFsRejection(FsCodeAlreadyExists, req, fmt.Sprintf("destination already exists: %q", dstRes.CanonicalPath), nil)
	}
	srcAbs, dstAbs := srcRes.AbsolutePath, dstRes.AbsolutePath
	srcParentAbs, srcName := filepath.Dir(srcAbs), filepath.Base(srcAbs)
	dstParentAbs, dstName := filepath.Dir(dstAbs), filepath.Base(dstAbs)
	if !validSingleChildName(srcName) || !validSingleChildName(dstName) {
		return newFsRejection(FsCodeInvalidRequest, req, "invalid rename source/destination child name", nil)
	}
	srcParent, srcParentRes, rej := validateParentDirHandle(wc, srcParentAbs)
	if rej != nil {
		return rej
	}
	defer func() { _ = srcParent.Close() }()
	dstParent, dstParentRes, rej := validateParentDirHandle(wc, dstParentAbs)
	if rej != nil {
		return rej
	}
	defer func() { _ = dstParent.Close() }()
	srcExpectedCanon := filepath.Join(srcParentRes.CanonicalPath, srcName)
	if !sameResolvedPath(srcExpectedCanon, srcRes.CanonicalPath) {
		return newFsRejection(FsCodeIdentityMismatch, req,
			fmt.Sprintf("resolved source %q != source parent handle path %q", srcRes.CanonicalPath, srcExpectedCanon), nil)
	}
	dstExpectedCanon := filepath.Join(dstParentRes.CanonicalPath, dstName)
	if !sameResolvedPath(dstExpectedCanon, dstRes.CanonicalPath) {
		return newFsRejection(FsCodeIdentityMismatch, req,
			fmt.Sprintf("resolved destination %q != destination parent handle path %q", dstRes.CanonicalPath, dstExpectedCanon), nil)
	}
	srcHandle, err := platformOpenChild(srcParent, srcName, fsAccessDelete, false)
	if err != nil {
		return rejectionFromHandleErr(req, wc.grant.LeaseID, FsCodeIOError, "open rename source via parent handle failed", err)
	}
	srcExpected := srcRes
	srcExpected.CanonicalPath = srcExpectedCanon
	if rej := validateOpenTargetHandle(srcHandle, srcExpected, req, wc.grant.LeaseID); rej != nil {
		_ = srcHandle.Close()
		return rej
	}
	if err := srcHandle.platformRename(dstParent, dstName, false); err != nil {
		_ = srcHandle.Close()
		return rejectionFromHandleErr(req, wc.grant.LeaseID, FsCodeIOError, "rename via validated handle failed", err)
	}
	if err := srcHandle.Close(); err != nil {
		return rejectionFromHandleErr(req, wc.grant.LeaseID, FsCodeIOError, "close renamed handle failed", err)
	}
	return nil
}
