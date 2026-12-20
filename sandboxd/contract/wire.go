// Package contract 是 sandboxd 的版本化契约包（M5-0B 原型，M5-1 起归属独立 module
// github.com/chenys101/pieqi/sandboxd）。
//
// 范围：版本/能力协商、TTL wire 单位（ttl_seconds 整秒）、LeasePlan revision 握手与
// 同 revision 摘要冲突检测（无 Snapshot）、ValidateWrite/Resolve 语义、流式 Exec 帧与
// 状态校验、Events/DenialSource 对齐、SelfTest 请求/响应与窄帧编码；不包含真实控制面
// 传输（命名管道/DACL/对端令牌）、不包含 ACL/srt-win 适配。
//
// 本包只依赖标准库，不 import pieqi/internal，确保独立 module 可单独编译测试。
package contract

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

const (
	// ContractVersion 当前契约主版本（wire 整数字段 contract_version）。
	ContractVersion = 1
	// MaxFrameBytes 单帧 JSON 载荷上限（1 MiB；流式数据分片；M5-1 可按测量调整）。
	MaxFrameBytes = 1 << 20
	// DefaultStreamWindowBytes Exec 输出流默认背压窗口（64 KiB）。
	DefaultStreamWindowBytes = 64 << 10
)

// 稳定错误码（wire error_code；与 fs-helper 的 FsCode 部分同名，M5-1 需统一映射表）。
const (
	CodeInvalidRequest        = "invalid_request"
	CodeProtocolError         = "protocol_error"
	CodeFrameTooLarge         = "frame_too_large"
	CodeVersionIncompatible   = "version_incompatible"
	CodeUnsupportedFeature    = "unsupported_feature"
	CodeUnsupportedOperation  = "unsupported_operation"
	CodeSnapshotNotSupported  = "snapshot_not_supported"
	CodeStaleRevision         = "stale_revision"
	CodeLeaseNotFound         = "lease_not_found"
	CodeOutOfLease            = "out_of_lease"
	CodeOperationNotAllowed   = "operation_not_allowed"
	CodeForbiddenPath         = "forbidden_path"
	CodeForbiddenGitPointer   = "forbidden_git_pointer"
	CodeForbiddenCapability   = "forbidden_capability"
	CodeInvalidPath           = "invalid_path"
	CodePathTraversal         = "path_traversal"
	CodeShortName83           = "short_name_8_3"
	CodeUNCDevicePath         = "unc_device_path"
	CodeColonADS              = "colon_ads"
	CodeReservedDeviceName    = "windows_reserved_device_name"
	CodeUnauthorizedReparse   = "unauthorized_reparse_point"
	CodeReparseNotFollowed    = "reparse_not_followed"
	CodeIdentityMismatch      = "identity_mismatch"
	CodeExecNotAllowed        = "exec_not_allowed"
	CodeExecTimeout           = "exec_timeout"
	CodeExecCancelled         = "exec_cancelled"
	CodeBackpressureViolation = "backpressure_violation"
	CodeStreamSequence        = "stream_sequence_error"
	CodeEventSequence         = "event_sequence_error"
	CodeEventGapDetected      = "event_gap_detected"
	CodeInvalidDenialSource   = "invalid_denial_source"
	CodeCapabilityUnverified  = "capability_unverified"
	CodeSelfTestFailed        = "selftest_failed"
	CodeInternalError         = "internal_error"
)

var knownErrorCodes = map[string]struct{}{
	CodeInvalidRequest:        {},
	CodeProtocolError:         {},
	CodeFrameTooLarge:         {},
	CodeVersionIncompatible:   {},
	CodeUnsupportedFeature:    {},
	CodeUnsupportedOperation:  {},
	CodeSnapshotNotSupported:  {},
	CodeStaleRevision:         {},
	CodeLeaseNotFound:         {},
	CodeOutOfLease:            {},
	CodeOperationNotAllowed:   {},
	CodeForbiddenPath:         {},
	CodeForbiddenGitPointer:   {},
	CodeForbiddenCapability:   {},
	CodeInvalidPath:           {},
	CodePathTraversal:         {},
	CodeShortName83:           {},
	CodeUNCDevicePath:         {},
	CodeColonADS:              {},
	CodeReservedDeviceName:    {},
	CodeUnauthorizedReparse:   {},
	CodeReparseNotFollowed:    {},
	CodeIdentityMismatch:      {},
	CodeExecNotAllowed:        {},
	CodeExecTimeout:           {},
	CodeExecCancelled:         {},
	CodeBackpressureViolation: {},
	CodeStreamSequence:        {},
	CodeEventSequence:         {},
	CodeEventGapDetected:      {},
	CodeInvalidDenialSource:   {},
	CodeCapabilityUnverified:  {},
	CodeSelfTestFailed:        {},
	CodeInternalError:         {},
}

// WireError 结构化拒绝/错误（线格式）。
type WireError struct {
	Code      string            `json:"code"`
	Message   string            `json:"message,omitempty"`
	Retryable bool              `json:"retryable,omitempty"`
	Details   map[string]string `json:"details,omitempty"`
}

// Error 实现 error（便于测试用 errors.As/ErrorCode 取码）。
func (e *WireError) Error() string {
	if e == nil {
		return ""
	}
	msg := "sandboxd: " + e.Code
	if e.Message != "" {
		msg += ": " + e.Message
	}
	return msg
}

// NewError 构造 WireError。
func NewError(code, message string) *WireError {
	if code == "" {
		code = CodeInternalError
	}
	return &WireError{Code: code, Message: message}
}

// ErrorCode 从 error 中提取 WireError.Code（无则空串）。
func ErrorCode(err error) string {
	if err == nil {
		return ""
	}
	var we *WireError
	if errors.As(err, &we) && we != nil {
		return we.Code
	}
	return ""
}

// IsKnownErrorCode 报告错误码是否在冻结集合内。
func IsKnownErrorCode(code string) bool {
	_, ok := knownErrorCodes[code]
	return ok
}

// MessageKind 控制面消息类型（不含 Snapshot；Snapshot 单独返回 snapshot_not_supported）。
type MessageKind string

const (
	KindHello             MessageKind = "hello"
	KindHelloResult       MessageKind = "hello_result"
	KindLeasePlanApply    MessageKind = "lease_plan_apply"
	KindLeasePlanApplyRes MessageKind = "lease_plan_apply_result"
	KindResolve           MessageKind = "resolve"
	KindResolveResult     MessageKind = "resolve_result"
	KindValidateWrite     MessageKind = "validate_write"
	KindValidateWriteRes  MessageKind = "validate_write_result"
	KindExec              MessageKind = "exec"
	KindExecFrame         MessageKind = "exec_frame"
	KindKill              MessageKind = "kill"
	KindKillResult        MessageKind = "kill_result"
	KindDestroy           MessageKind = "destroy"
	KindDestroyResult     MessageKind = "destroy_result"
	KindEvents            MessageKind = "events"
	KindEventsResult      MessageKind = "events_result"
	KindEventsAck         MessageKind = "events_ack"
	KindEventsAckResult   MessageKind = "events_ack_result"
	KindSelfTest          MessageKind = "selftest"
	KindSelfTestResult    MessageKind = "selftest_result"
	KindInfo              MessageKind = "info"
	KindInfoResult        MessageKind = "info_result"
)

var knownMessageKinds = map[MessageKind]struct{}{
	KindHello: {}, KindHelloResult: {},
	KindLeasePlanApply: {}, KindLeasePlanApplyRes: {},
	KindResolve: {}, KindResolveResult: {},
	KindValidateWrite: {}, KindValidateWriteRes: {},
	KindExec: {}, KindExecFrame: {},
	KindKill: {}, KindKillResult: {},
	KindDestroy: {}, KindDestroyResult: {},
	KindEvents: {}, KindEventsResult: {},
	KindEventsAck: {}, KindEventsAckResult: {},
	KindSelfTest: {}, KindSelfTestResult: {},
	KindInfo: {}, KindInfoResult: {},
}

// Message 控制面消息信封（一帧一消息；payload 为对应类型的严格 JSON 对象）。
type Message struct {
	ContractVersion int             `json:"contract_version"`
	RequestID       string          `json:"request_id"`
	Kind            MessageKind     `json:"kind"`
	Payload         json.RawMessage `json:"payload,omitempty"`
	Error           *WireError      `json:"error,omitempty"`
}

// NewMessage 构造并校验消息（payload 为结构体/指针/nil）。
func NewMessage(kind MessageKind, requestID string, payload any) (Message, error) {
	msg := Message{
		ContractVersion: ContractVersion,
		RequestID:       requestID,
		Kind:            kind,
	}
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return Message{}, NewError(CodeInternalError, "marshal payload: "+err.Error())
		}
		msg.Payload = b
	}
	if err := ValidateMessage(&msg); err != nil {
		return Message{}, err
	}
	return msg, nil
}

// ValidateMessage 校验信封：版本、request id、kind（Snapshot 明确拒绝）、payload 形状。
func ValidateMessage(msg *Message) *WireError {
	if msg == nil {
		return NewError(CodeInvalidRequest, "nil message")
	}
	if msg.ContractVersion != ContractVersion {
		return &WireError{
			Code:    CodeVersionIncompatible,
			Message: fmt.Sprintf("unsupported contract_version %d (supported %d)", msg.ContractVersion, ContractVersion),
		}
	}
	if strings.TrimSpace(msg.RequestID) == "" {
		return NewError(CodeInvalidRequest, "request_id is required")
	}
	kind := strings.ToLower(strings.TrimSpace(string(msg.Kind)))
	if kind == "snapshot" || kind == "snapshot_result" {
		return NewError(CodeSnapshotNotSupported, "Snapshot is explicitly not part of sandboxd v1 contract")
	}
	if _, ok := knownMessageKinds[MessageKind(kind)]; !ok {
		return NewError(CodeUnsupportedOperation, fmt.Sprintf("unknown message kind %q", msg.Kind))
	}
	if len(msg.Payload) > 0 && !json.Valid(msg.Payload) {
		return NewError(CodeProtocolError, "payload is not valid JSON")
	}
	return nil
}

// DecodePayloadStrict 严格解码消息 payload（拒绝未知字段与尾随数据）。
func (m Message) DecodePayloadStrict(out any) error {
	if len(m.Payload) == 0 {
		return NewError(CodeInvalidRequest, "message payload is empty")
	}
	if err := DecodeStrictJSON(m.Payload, out); err != nil {
		return NewError(CodeProtocolError, "invalid payload JSON: "+err.Error())
	}
	return nil
}

// DecodeStrictJSON 严格解码单个 JSON 值：拒绝未知字段与尾随数据。
func DecodeStrictJSON(data []byte, out any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(out); err != nil {
		return err
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		if err == nil {
			return errors.New("trailing JSON data")
		}
		return err
	}
	return nil
}

// WriteFrame 写入一帧：4 字节大端长度 + 载荷（与 fs-helper 帧格式一致）。
func WriteFrame(w io.Writer, payload []byte) error {
	if w == nil {
		return NewError(CodeInvalidRequest, "nil writer")
	}
	if len(payload) == 0 {
		return NewError(CodeProtocolError, "empty frame")
	}
	if len(payload) > MaxFrameBytes {
		return &WireError{
			Code:    CodeFrameTooLarge,
			Message: fmt.Sprintf("frame too large: %d > %d", len(payload), MaxFrameBytes),
		}
	}
	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], uint32(len(payload)))
	if err := writeAll(w, hdr[:]); err != nil {
		return err
	}
	return writeAll(w, payload)
}

func writeAll(w io.Writer, b []byte) error {
	for len(b) > 0 {
		n, err := w.Write(b)
		if err != nil {
			return err
		}
		if n <= 0 {
			return io.ErrShortWrite
		}
		b = b[n:]
	}
	return nil
}

// ReadFrame 读取一帧载荷；空帧/超限/截断返回结构化 WireError，底层 EOF 原样返回。
func ReadFrame(r io.Reader) ([]byte, error) {
	if r == nil {
		return nil, NewError(CodeInvalidRequest, "nil reader")
	}
	var hdr [4]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, err
	}
	n := binary.BigEndian.Uint32(hdr[:])
	if n == 0 {
		return nil, NewError(CodeProtocolError, "empty frame")
	}
	if uint64(n) > MaxFrameBytes {
		return nil, &WireError{
			Code:    CodeFrameTooLarge,
			Message: fmt.Sprintf("frame too large: %d > %d", n, MaxFrameBytes),
		}
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(r, buf); err != nil {
		return nil, &WireError{Code: CodeProtocolError, Message: "truncated frame"}
	}
	return buf, nil
}

// MarshalMessage 校验并编码整条消息为 JSON 载荷（配合 WriteFrame 使用）。
func MarshalMessage(msg Message) ([]byte, error) {
	if err := ValidateMessage(&msg); err != nil {
		return nil, err
	}
	return json.Marshal(msg)
}

// UnmarshalMessage 严格解码消息并校验信封。
func UnmarshalMessage(data []byte) (Message, error) {
	var msg Message
	if err := DecodeStrictJSON(data, &msg); err != nil {
		return Message{}, NewError(CodeProtocolError, "invalid message JSON: "+err.Error())
	}
	if err := ValidateMessage(&msg); err != nil {
		return Message{}, err
	}
	return msg, nil
}

// WriteMessage 编码并写入一帧消息。
func WriteMessage(w io.Writer, msg Message) error {
	b, err := MarshalMessage(msg)
	if err != nil {
		return err
	}
	return WriteFrame(w, b)
}

// ReadMessage 读取一帧并严格解码消息。
func ReadMessage(r io.Reader) (Message, error) {
	payload, err := ReadFrame(r)
	if err != nil {
		return Message{}, err
	}
	return UnmarshalMessage(payload)
}
