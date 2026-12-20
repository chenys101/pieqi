package sandbox

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
)

// FsHelperServer fs-helper 子进程内的窄写服务端。
//
// 服务端只做协议解码/窄接口校验/调用 FilesystemService（M2-7 同句柄语义），
// 不持有任何宿主凭据、不接受任意 ACL/Principal 参数、不暴露任意路径写 API。
type FsHelperServer struct {
	Service FilesystemService
	// Attempts 可选：M4-2 AttemptRegistry；设置后请求必须携带活跃 Attempt 身份且不得使用
	// 已退休/伪造身份或跨 Attempt 根目录。
	Attempts *AttemptRegistry
}

// NewFsHelperServer 构造 helper 服务端；svc 为 nil 时使用 NewFilesystemService()。
func NewFsHelperServer(svc FilesystemService) *FsHelperServer {
	if svc == nil {
		svc = NewFilesystemService()
	}
	return &FsHelperServer{Service: svc}
}

// NewFsHelperServerWithAttempts 构造带 AttemptRegistry 的 helper 服务端（M4-2）。
func NewFsHelperServerWithAttempts(svc FilesystemService, reg *AttemptRegistry) *FsHelperServer {
	srv := NewFsHelperServer(svc)
	srv.Attempts = reg
	return srv
}

func fsHelperReject(id string, op FsHelperOp, code, detail string) FsHelperResponse {
	if code == "" {
		code = FsCodeInvalidRequest
	}
	if detail == "" {
		detail = code
	}
	return FsHelperResponse{
		ID:              id,
		ProtocolVersion: FsHelperProtocolVersion,
		OK:              false,
		Op:              op,
		Rejection: &FsRejection{
			Code:   code,
			Detail: detail,
		},
	}
}

func fsHelperRejectFrom(id string, op FsHelperOp, rej *FsRejection) FsHelperResponse {
	if rej == nil {
		return fsHelperReject(id, op, FsCodeIOError, "nil rejection")
	}
	return FsHelperResponse{
		ID:              id,
		ProtocolVersion: FsHelperProtocolVersion,
		OK:              false,
		Op:              op,
		Rejection:       rej,
	}
}

// Serve 在 r/w 上循环处理请求帧，直到 EOF 或上下文取消。
//
// 协议异常（空帧/超限/截断/非 JSON/未知字段）写回结构化拒绝后退出（fail-closed），
// 避免失步后继续解释不可信字节流。业务拒绝/越权请求逐条结构化拒绝，不执行任何操作。
func (s *FsHelperServer) Serve(ctx context.Context, r io.Reader, w io.Writer) error {
	if s == nil {
		return errors.New("fs-helper: nil server")
	}
	if r == nil || w == nil {
		return errors.New("fs-helper: nil stream")
	}
	if s.Service == nil {
		s.Service = NewFilesystemService()
	}
	if ctx == nil {
		ctx = context.Background()
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		payload, err := ReadFsHelperFrame(r)
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			// 协议帧错误：尽力写回结构化拒绝，然后 fail-closed 退出。
			_ = WriteFsHelperResponse(w, fsHelperReject("", "", FsHelperCodeProtocolError, err.Error()))
			return err
		}
		req, err := DecodeFsHelperRequest(payload)
		if err != nil {
			_ = WriteFsHelperResponse(w, fsHelperReject("", "", FsHelperCodeProtocolError, err.Error()))
			return err
		}
		resp := s.Handle(ctx, req)
		if err := WriteFsHelperResponse(w, resp); err != nil {
			return err
		}
	}
}

// Handle 处理单条请求（永远返回结构化响应；panic 也转换为拒绝）。
func (s *FsHelperServer) Handle(ctx context.Context, req FsHelperRequest) (resp FsHelperResponse) {
	op := normalizeFsHelperOp(req.Op)
	defer func() {
		if r := recover(); r != nil {
			resp = fsHelperReject(req.ID, op, FsCodeIOError, fmt.Sprintf("fs-helper panic: %v", r))
		}
	}()
	if s == nil || s.Service == nil {
		return fsHelperReject(req.ID, op, FsCodeIOError, "nil filesystem service")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return fsHelperReject(req.ID, op, FsCodeIOError, err.Error())
	}
	if !validFsHelperOp(op) {
		return fsHelperReject(req.ID, op, FsCodeOperationNotAllowed,
			fmt.Sprintf("unsupported helper operation %q (only validate_write/write_file/put_file/create_file/delete/rename/ensure_dir)", req.Op))
	}
	// 租约/操作/目标路径是必须随每个请求下发的窄接口字段；缺一即拒。
	if strings.TrimSpace(req.LeaseID) == "" {
		return fsHelperReject(req.ID, op, FsCodeLeaseNotFound, "lease_id is required")
	}
	if strings.TrimSpace(string(req.Operation)) == "" {
		return fsHelperReject(req.ID, op, FsCodeOperationNotAllowed, "operation is required")
	}
	reqPath := strings.TrimSpace(req.RequestedPath)
	if reqPath == "" {
		return fsHelperReject(req.ID, op, FsCodeInvalidRequest, "requested_path is required")
	}
	if !filepath.IsAbs(reqPath) {
		return fsHelperReject(req.ID, op, FsCodeInvalidRequest, "requested_path must be absolute")
	}
	dstPath := strings.TrimSpace(req.DestinationPath)
	if op == FsHelperOpRename {
		if dstPath == "" {
			return fsHelperReject(req.ID, op, FsCodeInvalidRequest, "destination_path is required for rename")
		}
		if !filepath.IsAbs(dstPath) {
			return fsHelperReject(req.ID, op, FsCodeInvalidRequest, "destination_path must be absolute")
		}
	} else if dstPath != "" {
		return fsHelperReject(req.ID, op, FsCodeInvalidRequest, "destination_path is only valid for rename")
	}

	baseReq := ValidateWriteRequest{
		Plan:          req.Plan,
		LeaseID:       req.LeaseID,
		Operation:     req.Operation,
		RequestedPath: reqPath,
		LogicalTaskID: req.LogicalTaskID,
		TaskID:        req.TaskID,
		Attempt:       req.Attempt,
		// 刻意不设置 Principal / Forbidden / AuthorizedReparsePaths：不接受任意 ACL/Principal 参数。
	}
	if s.Attempts != nil {
		baseReq.attempts = s.Attempts
	}

	switch op {
	case FsHelperOpValidateWrite:
		v, rej := s.Service.ValidateWrite(ctx, baseReq)
		if rej != nil {
			return fsHelperRejectFrom(req.ID, op, rej)
		}
		if v == nil {
			return fsHelperReject(req.ID, op, FsCodeIOError, "validated write is nil")
		}
		res := &FsHelperResult{
			LeaseID:       v.LeaseID,
			Operation:     v.Operation,
			RequestedPath: v.RequestedPath,
			CanonicalPath: v.CanonicalPath,
			Identity:      v.Identity,
			IsReparse:     v.IsReparse,
		}
		if err := v.Close(); err != nil {
			return fsHelperReject(req.ID, op, FsCodeIOError, "close validated handle failed: "+err.Error())
		}
		return FsHelperResponse{
			ID: req.ID, ProtocolVersion: FsHelperProtocolVersion, OK: true, Op: op, Result: res,
		}

	case FsHelperOpWriteFile:
		if rej := s.Service.WriteFile(ctx, baseReq, req.Content); rej != nil {
			return fsHelperRejectFrom(req.ID, op, rej)
		}
		return FsHelperResponse{
			ID: req.ID, ProtocolVersion: FsHelperProtocolVersion, OK: true, Op: op,
			Result: &FsHelperResult{LeaseID: req.LeaseID, Operation: req.Operation, RequestedPath: reqPath},
		}

	case FsHelperOpPutFile:
		canonical, rej := s.Service.PutFile(ctx, baseReq, req.Content)
		if rej != nil {
			return fsHelperRejectFrom(req.ID, op, rej)
		}
		if canonical == "" {
			canonical = reqPath
		}
		return FsHelperResponse{
			ID: req.ID, ProtocolVersion: FsHelperProtocolVersion, OK: true, Op: op,
			Result: &FsHelperResult{LeaseID: req.LeaseID, Operation: req.Operation, RequestedPath: reqPath, CanonicalPath: canonical},
		}

	case FsHelperOpEnsureDir:
		if rej := s.Service.EnsureDir(ctx, baseReq); rej != nil {
			return fsHelperRejectFrom(req.ID, op, rej)
		}
		return FsHelperResponse{
			ID: req.ID, ProtocolVersion: FsHelperProtocolVersion, OK: true, Op: op,
			Result: &FsHelperResult{LeaseID: req.LeaseID, Operation: req.Operation, RequestedPath: reqPath},
		}

	case FsHelperOpCreateFile:
		v, rej := s.Service.CreateFile(ctx, baseReq)
		if rej != nil {
			return fsHelperRejectFrom(req.ID, op, rej)
		}
		if v == nil {
			return fsHelperReject(req.ID, op, FsCodeIOError, "created file handle is nil")
		}
		res := &FsHelperResult{
			LeaseID:       v.LeaseID,
			Operation:     v.Operation,
			RequestedPath: v.RequestedPath,
			CanonicalPath: v.CanonicalPath,
			Identity:      v.Identity,
			IsReparse:     v.IsReparse,
		}
		if len(req.Content) > 0 {
			if err := v.Write(req.Content); err != nil {
				_ = v.Close()
				return fsHelperReject(req.ID, op, FsCodeIOError, "write created file failed: "+err.Error())
			}
		}
		if err := v.Close(); err != nil {
			return fsHelperReject(req.ID, op, FsCodeIOError, "close created handle failed: "+err.Error())
		}
		return FsHelperResponse{
			ID: req.ID, ProtocolVersion: FsHelperProtocolVersion, OK: true, Op: op, Result: res,
		}

	case FsHelperOpDelete:
		if rej := s.Service.Delete(ctx, baseReq); rej != nil {
			return fsHelperRejectFrom(req.ID, op, rej)
		}
		return FsHelperResponse{
			ID: req.ID, ProtocolVersion: FsHelperProtocolVersion, OK: true, Op: op,
			Result: &FsHelperResult{LeaseID: req.LeaseID, Operation: req.Operation, RequestedPath: reqPath},
		}

	case FsHelperOpRename:
		if rej := s.Service.Rename(ctx, baseReq, dstPath); rej != nil {
			return fsHelperRejectFrom(req.ID, op, rej)
		}
		return FsHelperResponse{
			ID: req.ID, ProtocolVersion: FsHelperProtocolVersion, OK: true, Op: op,
			Result: &FsHelperResult{LeaseID: req.LeaseID, Operation: req.Operation, RequestedPath: reqPath},
		}
	}
	return fsHelperReject(req.ID, op, FsCodeOperationNotAllowed, "unsupported helper operation")
}
