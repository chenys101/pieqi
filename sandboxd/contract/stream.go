package contract

import (
	"encoding/json"
	"fmt"
	"strings"
)

// FrameKind 流式 Exec 帧类型（双向各有独立 seq 序列；服务端→客户端 seq 从 0 连续递增）。
type FrameKind string

const (
	// 客户端 → 服务端
	FrameExecStart FrameKind = "exec_start"
	FrameStdin     FrameKind = "stdin"
	FrameCancel    FrameKind = "cancel"
	FrameWindow    FrameKind = "window"
	// 服务端 → 客户端
	FrameStarted FrameKind = "started"
	FrameStdout  FrameKind = "stdout"
	FrameStderr  FrameKind = "stderr"
	FrameExit    FrameKind = "exit"
	FrameError   FrameKind = "error"
)

func validFrameKind(k FrameKind) bool {
	switch k {
	case FrameExecStart, FrameStdin, FrameCancel, FrameWindow,
		FrameStarted, FrameStdout, FrameStderr, FrameExit, FrameError:
		return true
	default:
		return false
	}
}

// ExecRequest 流式 Exec 启动参数（放在客户端首帧 exec_start 的 Exec 字段）。
type ExecRequest struct {
	ContractVersion int      `json:"contract_version"`
	RequestID       string   `json:"request_id"`
	LeaseID         string   `json:"lease_id,omitempty"`
	PlanRevision    uint64   `json:"plan_revision"`
	LogicalTaskID   string   `json:"logical_task_id,omitempty"`
	TaskID          string   `json:"task_id"`
	Attempt         int      `json:"attempt"`
	Principal       string   `json:"principal"`
	Command         []string `json:"command"`
	TimeoutMS       int      `json:"timeout_ms"`
	WindowBytes     uint32   `json:"window_bytes,omitempty"`
}

// ValidateExecRequest 校验 Exec 启动参数（Exec 握手复核 contract_version，缺失/不匹配 fail-closed）。
func ValidateExecRequest(req ExecRequest) *WireError {
	if req.ContractVersion != ContractVersion {
		return &WireError{
			Code:    CodeVersionIncompatible,
			Message: fmt.Sprintf("exec contract_version %d != %d", req.ContractVersion, ContractVersion),
		}
	}
	if strings.TrimSpace(req.RequestID) == "" {
		return NewError(CodeInvalidRequest, "exec request_id is required")
	}
	if req.PlanRevision == 0 {
		return NewError(CodeInvalidRequest, "exec plan_revision must be > 0 (Exec 无沙箱/无已应用计划时拒绝)")
	}
	if strings.TrimSpace(req.TaskID) == "" || strings.TrimSpace(req.Principal) == "" {
		return NewError(CodeInvalidRequest, "exec task_id/principal are required")
	}
	if req.Attempt < 0 {
		return NewError(CodeInvalidRequest, "exec attempt must be >= 0")
	}
	if len(req.Command) == 0 || strings.TrimSpace(req.Command[0]) == "" {
		return NewError(CodeInvalidRequest, "exec command is required")
	}
	if req.TimeoutMS <= 0 {
		return NewError(CodeInvalidRequest, "exec timeout_ms must be > 0")
	}
	return nil
}

// StreamFrame 流式帧（所有帧携带 request_id + 单调 seq + contract_version + kind）。
type StreamFrame struct {
	ContractVersion int          `json:"contract_version"`
	RequestID       string       `json:"request_id"`
	Seq             uint64       `json:"seq"`
	Kind            FrameKind    `json:"kind"`
	Exec            *ExecRequest `json:"exec,omitempty"`
	Data            []byte       `json:"data,omitempty"`
	Window          uint32       `json:"window,omitempty"`
	ExitCode        *int         `json:"exit_code,omitempty"`
	ReasonCode      string       `json:"reason_code,omitempty"`
	Error           *WireError   `json:"error,omitempty"`
}

// ValidateStreamFrame 基础校验（版本/request id/kind/exec 约束）。
func ValidateStreamFrame(f StreamFrame) *WireError {
	if f.ContractVersion != ContractVersion {
		return &WireError{
			Code:    CodeVersionIncompatible,
			Message: fmt.Sprintf("stream frame contract_version %d != %d", f.ContractVersion, ContractVersion),
		}
	}
	if strings.TrimSpace(f.RequestID) == "" {
		return NewError(CodeInvalidRequest, "stream frame request_id is required")
	}
	if !validFrameKind(f.Kind) {
		return NewError(CodeStreamSequence, fmt.Sprintf("unknown stream frame kind %q", f.Kind))
	}
	if f.Kind == FrameExecStart && f.Exec == nil {
		return NewError(CodeInvalidRequest, "exec_start frame requires exec payload")
	}
	if f.Kind != FrameExecStart && f.Exec != nil {
		return NewError(CodeInvalidRequest, "exec payload is only valid on exec_start frame")
	}
	return nil
}

// EncodeStreamFrame 严格编码为 JSON（配合 WriteFrame）。
func EncodeStreamFrame(f StreamFrame) ([]byte, error) {
	if err := ValidateStreamFrame(f); err != nil {
		return nil, err
	}
	return json.Marshal(f)
}

// DecodeStreamFrame 严格解码流式帧（拒绝未知字段）。
func DecodeStreamFrame(data []byte) (StreamFrame, error) {
	var f StreamFrame
	if err := DecodeStrictJSON(data, &f); err != nil {
		return StreamFrame{}, NewError(CodeProtocolError, "invalid stream frame JSON: "+err.Error())
	}
	if err := ValidateStreamFrame(f); err != nil {
		return StreamFrame{}, err
	}
	return f, nil
}

// StreamValidator 校验单条 Exec 流的状态机：seq 连续性、started/terminal 顺序、取消、背压与错误。
// 双向流各自维护独立 seq（客户端→服务端、服务端→客户端均从 0 开始连续递增）。
type StreamValidator struct {
	requestID       string
	clientNext      uint64
	serverNext      uint64
	clientStarted   bool
	serverStarted   bool
	terminal        bool
	cancelRequested bool
	defaultWindow   int64
	outputWindow    int64
}

// NewStreamValidator 构造流校验器；defaultWindow==0 时用 DefaultStreamWindowBytes。
func NewStreamValidator(requestID string, defaultWindow uint32) *StreamValidator {
	w := int64(defaultWindow)
	if w <= 0 {
		w = DefaultStreamWindowBytes
	}
	return &StreamValidator{requestID: requestID, defaultWindow: w, outputWindow: w}
}

// FeedClient 校验客户端→服务端帧（exec_start 必须 seq=0；之后 stdin/cancel/window）。
func (v *StreamValidator) FeedClient(f StreamFrame) *WireError {
	if v == nil {
		return NewError(CodeInvalidRequest, "nil stream validator")
	}
	if err := ValidateStreamFrame(f); err != nil {
		return err
	}
	if f.RequestID != v.requestID {
		return NewError(CodeProtocolError, fmt.Sprintf("client frame request_id %q != %q", f.RequestID, v.requestID))
	}
	if f.Seq != v.clientNext {
		return NewError(CodeStreamSequence, fmt.Sprintf("client seq %d != expected %d", f.Seq, v.clientNext))
	}
	if f.Kind == FrameExecStart {
		if v.clientNext != 0 || v.clientStarted {
			return NewError(CodeStreamSequence, "exec_start must be the first client frame")
		}
		if f.Exec.RequestID != v.requestID {
			return NewError(CodeInvalidRequest, fmt.Sprintf("exec payload request_id %q != %q", f.Exec.RequestID, v.requestID))
		}
		if werr := ValidateExecRequest(*f.Exec); werr != nil {
			return werr
		}
		if f.Exec.WindowBytes > 0 {
			v.outputWindow = int64(f.Exec.WindowBytes)
		}
		v.clientStarted = true
		v.clientNext++
		return nil
	}
	if !v.clientStarted {
		return NewError(CodeStreamSequence, "first client frame must be exec_start")
	}
	if v.cancelRequested {
		return NewError(CodeStreamSequence, "client frame after cancel is not allowed")
	}
	switch f.Kind {
	case FrameStdin:
		// 数据帧本身不消耗输出窗口；服务端可通过 window 帧对 stdin 实施对称背压（M5-1 细化）。
	case FrameCancel:
		v.cancelRequested = true
	case FrameWindow:
		if f.Window == 0 {
			return NewError(CodeInvalidRequest, "window credit must be > 0")
		}
		if v.outputWindow > (1<<62)-int64(f.Window) {
			return NewError(CodeInvalidRequest, "window credit overflow")
		}
		v.outputWindow += int64(f.Window)
	default:
		return NewError(CodeStreamSequence, fmt.Sprintf("unexpected client frame kind %q", f.Kind))
	}
	v.clientNext++
	return nil
}

// FeedServer 校验服务端→客户端帧（started → stdout/stderr → exit/error，或首个 error 终止）。
func (v *StreamValidator) FeedServer(f StreamFrame) *WireError {
	if v == nil {
		return NewError(CodeInvalidRequest, "nil stream validator")
	}
	if err := ValidateStreamFrame(f); err != nil {
		return err
	}
	if f.RequestID != v.requestID {
		return NewError(CodeProtocolError, fmt.Sprintf("server frame request_id %q != %q", f.RequestID, v.requestID))
	}
	if v.terminal {
		return NewError(CodeStreamSequence, "server frame after terminal frame")
	}
	if f.Seq != v.serverNext {
		return NewError(CodeStreamSequence, fmt.Sprintf("server seq %d != expected %d", f.Seq, v.serverNext))
	}
	switch f.Kind {
	case FrameStarted:
		if v.serverNext != 0 || v.serverStarted {
			return NewError(CodeStreamSequence, "started must be the first server frame")
		}
		if !v.clientStarted {
			return NewError(CodeStreamSequence, "server started before client exec_start")
		}
		v.serverStarted = true
	case FrameStdout, FrameStderr:
		if !v.serverStarted {
			return NewError(CodeStreamSequence, "data frame before started")
		}
		n := int64(len(f.Data))
		if n > v.outputWindow {
			return &WireError{
				Code:    CodeBackpressureViolation,
				Message: fmt.Sprintf("frame data %d bytes exceeds remaining window %d", n, v.outputWindow),
			}
		}
		v.outputWindow -= n
	case FrameExit:
		if !v.serverStarted {
			return NewError(CodeStreamSequence, "exit frame before started")
		}
		if f.ExitCode == nil && strings.TrimSpace(f.ReasonCode) == "" {
			return NewError(CodeInvalidRequest, "exit frame requires exit_code or reason_code")
		}
		if f.ReasonCode != "" && f.ReasonCode != CodeExecCancelled && f.ReasonCode != CodeExecTimeout {
			return NewError(CodeInvalidRequest, fmt.Sprintf("unknown terminal reason_code %q", f.ReasonCode))
		}
		if v.cancelRequested && f.ReasonCode != CodeExecCancelled && f.ReasonCode != CodeExecTimeout {
			return NewError(CodeStreamSequence, "cancelled stream must terminate with reason_code=exec_cancelled (or exec_timeout race)")
		}
		v.terminal = true
	case FrameError:
		if f.Error == nil {
			return NewError(CodeInvalidRequest, "error frame requires error payload")
		}
		if !IsKnownErrorCode(f.Error.Code) {
			return NewError(CodeProtocolError, fmt.Sprintf("unknown error code %q", f.Error.Code))
		}
		v.terminal = true
	case FrameWindow:
		// 服务端给 stdin 授予 credit（M5-1 在 stdin 流上校验，本 spike 先固化帧型）。
	default:
		return NewError(CodeStreamSequence, fmt.Sprintf("unexpected server frame kind %q", f.Kind))
	}
	v.serverNext++
	return nil
}

// Terminal 报告流是否已收到终止帧（exit/error）。
func (v *StreamValidator) Terminal() bool { return v != nil && v.terminal }

// CancelRequested 报告客户端是否已发送 cancel。
func (v *StreamValidator) CancelRequested() bool { return v != nil && v.cancelRequested }

// OutputWindow 报告当前服务端输出剩余 credit。
func (v *StreamValidator) OutputWindow() int64 { return v.outputWindow }
