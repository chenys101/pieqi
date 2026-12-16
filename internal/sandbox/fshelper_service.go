package sandbox

import (
	"context"
	"errors"
	"io"
	"sync"
	"time"
)

// M3-4（G7）：FsHelperService 是 FilesystemService 的 fs-helper 子进程客户端实现。
//
// 每个 TaskFilesystem/Attempt 持有一个 FsHelperService（由 provider/工厂创建并管理生命周期）；
// 所有写/删/改名/建目录/校验都只发送窄协议请求（LeasePlan + LeaseID + Operation +
// RequestedPath；rename 带 DestinationPath），真正的句柄打开、校验与写入在独立 helper
// 子进程内完成。helper 缺失、崩溃、协议错误、超时一律 fail-closed（不回退同进程服务/裸写）。

// FsCodeHelperUnavailable fs-helper 进程不可用/崩溃/超时（fail-closed）。
const FsCodeHelperUnavailable = "fs_helper_unavailable"

// FsHelperService 实现 FilesystemService，把请求转发到独立 fs-helper 子进程。
type FsHelperService struct {
	client  *FsHelperClient
	timeout time.Duration

	mu        sync.Mutex
	closed    bool
	broken    error
	closeOnce sync.Once
	closeErr  error
}

// NewFsHelperService 基于已启动的 FsHelperClient 构造服务（调用方负责 Close 回收进程/令牌）。
func NewFsHelperService(client *FsHelperClient, callTimeout time.Duration) *FsHelperService {
	return &FsHelperService{client: client, timeout: callTimeout}
}

// FsHelperBacked 标记该服务由独立 fs-helper 子进程执行（G7 强制检查）。
func (s *FsHelperService) FsHelperBacked() bool { return s != nil }

// PID 返回底层 helper 子进程 PID（流/测试客户端为 0）。
func (s *FsHelperService) PID() int {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	client := s.client
	s.mu.Unlock()
	if client == nil {
		return 0
	}
	return client.PID()
}

func (s *FsHelperService) closeClient() error {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		client := s.client
		s.mu.Unlock()
		if client != nil {
			s.closeErr = client.Close()
		}
	})
	return s.closeErr
}

// Close 关闭 helper 客户端并回收子进程/令牌（幂等）。
func (s *FsHelperService) Close() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	return s.closeClient()
}

func (s *FsHelperService) markBroken(err error) {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.broken == nil {
		s.broken = err
	}
	s.mu.Unlock()
	_ = s.closeClient()
}

func (s *FsHelperService) unavailable(req ValidateWriteRequest, code string, err error) *FsRejection {
	if code == "" {
		code = FsCodeHelperUnavailable
	}
	detail := ""
	if err != nil {
		detail = err.Error()
	}
	if detail == "" {
		detail = code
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

func fsHelperServiceFailure(err error) (code string, detail string) {
	var pe *FsHelperProtocolError
	if errors.As(err, &pe) {
		code = pe.Code
		if code == "" {
			code = FsHelperCodeProtocolError
		}
		if pe.Detail != "" {
			detail = pe.Detail
		}
	}
	return code, detail
}

// call 发送一条窄请求；任何传输/协议/崩溃/超时错误都 fail-closed 并永久标记服务损坏。
func (s *FsHelperService) call(ctx context.Context, req FsHelperRequest) (FsHelperResponse, *FsRejection) {
	if s == nil {
		return FsHelperResponse{}, &FsRejection{Code: FsCodeHelperUnavailable, RequestedPath: req.RequestedPath, LeaseID: req.LeaseID, Operation: req.Operation, Detail: "fs-helper service is nil"}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	closed := s.closed
	broken := s.broken
	client := s.client
	timeout := s.timeout
	s.mu.Unlock()
	baseReq := ValidateWriteRequest{RequestedPath: req.RequestedPath, LeaseID: req.LeaseID, Operation: req.Operation}
	if closed {
		return FsHelperResponse{}, s.unavailable(baseReq, FsCodeHelperUnavailable, errors.New("fs-helper service is closed"))
	}
	if broken != nil {
		code, _ := fsHelperServiceFailure(broken)
		return FsHelperResponse{}, s.unavailable(baseReq, code, broken)
	}
	if client == nil {
		return FsHelperResponse{}, s.unavailable(baseReq, FsCodeHelperUnavailable, errors.New("fs-helper client is nil"))
	}
	callCtx := ctx
	var cancel context.CancelFunc
	if timeout > 0 {
		callCtx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	resp, err := client.Call(callCtx, req)
	if err != nil {
		s.markBroken(err)
		code, detail := fsHelperServiceFailure(err)
		if code == "" {
			code = FsCodeHelperUnavailable
		}
		if detail == "" {
			detail = err.Error()
		}
		return FsHelperResponse{}, &FsRejection{
			Code:          code,
			RequestedPath: req.RequestedPath,
			LeaseID:       req.LeaseID,
			Operation:     req.Operation,
			Detail:        detail,
			Err:           err,
		}
	}
	if !resp.OK {
		rej := resp.Rejection
		if rej == nil {
			rej = &FsRejection{Code: FsHelperCodeProtocolError, Detail: "helper returned ok=false without rejection"}
			s.markBroken(&FsHelperProtocolError{Code: FsHelperCodeProtocolError, Detail: rej.Detail})
		}
		cp := *rej
		if cp.RequestedPath == "" {
			cp.RequestedPath = req.RequestedPath
		}
		if cp.LeaseID == "" {
			cp.LeaseID = req.LeaseID
		}
		if cp.Operation == "" {
			cp.Operation = req.Operation
		}
		return resp, &cp
	}
	return resp, nil
}

func fsHelperRequestFor(req ValidateWriteRequest, op FsHelperOp, content []byte, dst string) FsHelperRequest {
	return FsHelperRequest{
		Op:              op,
		Plan:            req.Plan,
		LeaseID:         req.LeaseID,
		Operation:       req.Operation,
		RequestedPath:   req.RequestedPath,
		DestinationPath: dst,
		Content:         content,
		LogicalTaskID:   req.LogicalTaskID,
		TaskID:          req.TaskID,
		Attempt:         req.Attempt,
	}
}

func validatedWriteFromResult(req ValidateWriteRequest, res *FsHelperResult) *ValidatedWrite {
	v := &ValidatedWrite{
		LeaseID:       req.LeaseID,
		Operation:     req.Operation,
		RequestedPath: req.RequestedPath,
		CanonicalPath: req.RequestedPath,
	}
	if res != nil {
		if res.LeaseID != "" {
			v.LeaseID = res.LeaseID
		}
		if res.Operation != "" {
			v.Operation = res.Operation
		}
		if res.RequestedPath != "" {
			v.RequestedPath = res.RequestedPath
		}
		if res.CanonicalPath != "" {
			v.CanonicalPath = res.CanonicalPath
		}
		v.Identity = res.Identity
		v.IsReparse = res.IsReparse
	}
	// 句柄留在 helper 进程内并已关闭；这里的远端结果不暴露可写句柄。
	v.closed = true
	return v
}

// ValidateWrite 发送 validate_write 窄请求（helper 内打开并校验同句柄后关闭）。
func (s *FsHelperService) ValidateWrite(ctx context.Context, req ValidateWriteRequest) (*ValidatedWrite, *FsRejection) {
	resp, rej := s.call(ctx, fsHelperRequestFor(req, FsHelperOpValidateWrite, nil, ""))
	if rej != nil {
		return nil, rej
	}
	if resp.Result == nil {
		rej := s.unavailable(req, FsHelperCodeProtocolError, errors.New("validate_write response missing result"))
		s.markBroken(errors.New("fs-helper protocol error: validate_write response missing result"))
		return nil, rej
	}
	return validatedWriteFromResult(req, resp.Result), nil
}

// WriteFile 发送 write_file 窄请求。
func (s *FsHelperService) WriteFile(ctx context.Context, req ValidateWriteRequest, content []byte) *FsRejection {
	_, rej := s.call(ctx, fsHelperRequestFor(req, FsHelperOpWriteFile, content, ""))
	return rej
}

// PutFile 发送 put_file 窄请求（已存在/不存在一律在 helper 内校验并写入，返回 canonical 路径）。
func (s *FsHelperService) PutFile(ctx context.Context, req ValidateWriteRequest, content []byte) (string, *FsRejection) {
	resp, rej := s.call(ctx, fsHelperRequestFor(req, FsHelperOpPutFile, content, ""))
	if rej != nil {
		return "", rej
	}
	canonical := req.RequestedPath
	if resp.Result != nil && resp.Result.CanonicalPath != "" {
		canonical = resp.Result.CanonicalPath
	}
	return canonical, nil
}

// CreateFile 发送 create_file 窄请求（句柄创建/关闭在 helper 内完成）。
func (s *FsHelperService) CreateFile(ctx context.Context, req ValidateWriteRequest) (*ValidatedWrite, *FsRejection) {
	resp, rej := s.call(ctx, fsHelperRequestFor(req, FsHelperOpCreateFile, nil, ""))
	if rej != nil {
		return nil, rej
	}
	return validatedWriteFromResult(req, resp.Result), nil
}

// Delete 发送 delete 窄请求。
func (s *FsHelperService) Delete(ctx context.Context, req ValidateWriteRequest) *FsRejection {
	_, rej := s.call(ctx, fsHelperRequestFor(req, FsHelperOpDelete, nil, ""))
	return rej
}

// Rename 发送 rename 窄请求（带目标路径，源/目标句柄校验在 helper 内完成）。
func (s *FsHelperService) Rename(ctx context.Context, req ValidateWriteRequest, destinationPath string) *FsRejection {
	_, rej := s.call(ctx, fsHelperRequestFor(req, FsHelperOpRename, nil, destinationPath))
	return rej
}

// EnsureDir 发送 ensure_dir 窄请求（父目录句柄逐级创建/校验在 helper 内完成）。
func (s *FsHelperService) EnsureDir(ctx context.Context, req ValidateWriteRequest) *FsRejection {
	_, rej := s.call(ctx, fsHelperRequestFor(req, FsHelperOpEnsureDir, nil, ""))
	return rej
}

// StartFsHelperService 启动独立 fs-helper 子进程并包装为 FilesystemService。
func StartFsHelperService(ctx context.Context, exe string, args []string, opts FsHelperProcessOptions, callTimeout time.Duration) (*FsHelperService, error) {
	client, err := StartFsHelperProcess(ctx, exe, args, opts)
	if err != nil {
		return nil, err
	}
	return NewFsHelperService(client, callTimeout), nil
}

// FsHelperTaskFilesystemOptions 启动一个 fs-helper 支撑的 TaskFilesystem 的选项。
type FsHelperTaskFilesystemOptions struct {
	TaskFilesystemOptions
	Exe         string
	Args        []string
	HostEnv     []string
	Stderr      io.Writer
	Token       *RestrictedAttemptToken
	CallTimeout time.Duration
}

// StartFsHelperTaskFilesystem 为单个 TaskFilesystem/Attempt 启动独立 fs-helper 子进程，
// 返回 helper-backed 的 TaskFilesystem；调用方必须 Close 回收进程/令牌。
func StartFsHelperTaskFilesystem(ctx context.Context, opts FsHelperTaskFilesystemOptions) (*TaskFilesystem, error) {
	svc, err := StartFsHelperService(ctx, opts.Exe, opts.Args, FsHelperProcessOptions{
		HostEnv: opts.HostEnv,
		Token:   opts.Token,
		Stderr:  opts.Stderr,
	}, opts.CallTimeout)
	if err != nil {
		return nil, err
	}
	fsOpts := opts.TaskFilesystemOptions
	fsOpts.Service = svc
	return NewTaskFilesystem(fsOpts), nil
}
