package sandbox

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

// M2-8：fs-helper 独立子进程窄 IPC 协议。
//
// 冻结口径（v5 / G7 / M0-0）：
//   - 只接受窄接口：ValidateWrite / WriteFile / PutFile / CreateFile / Delete / Rename / EnsureDir；
//     （M2-8 冻结五种，M3-4 G7 补齐 PutFile/EnsureDir 仍为租约绑定窄操作，不引入任意路径写 API）
//   - 每个请求必须携带只读 LeasePlan + LeaseID + Operation + RequestedPath（Rename 另带 DestinationPath）；
//   - 不提供任意路径写 API，不接受任意 ACL/Principal 参数（严格 JSON 解码拒绝未知字段）；
//   - 传输为长度前缀（4 字节大端）+ JSON 载荷帧；帧大小有上限，协议异常一次性结构化拒绝并 fail-closed；
//   - 响应包含结构化拒绝（FsRejection）或操作结果；不允许静默成功/静默降级。

const (
	// FsHelperProtocolVersion fs-helper IPC 协议版本。
	FsHelperProtocolVersion = 1
	// FsHelperMaxFrameBytes 单帧 JSON 载荷上限（64 MiB）。
	FsHelperMaxFrameBytes = 64 << 20
	// FsHelperCodeProtocolError 协议帧/JSON 解码错误原因码。
	FsHelperCodeProtocolError = "protocol_error"
)

// FsHelperOp fs-helper 暴露的窄操作集合（不提供任意路径写 API）。
type FsHelperOp string

const (
	FsHelperOpValidateWrite FsHelperOp = "validate_write"
	FsHelperOpWriteFile     FsHelperOp = "write_file"
	FsHelperOpPutFile       FsHelperOp = "put_file"
	FsHelperOpCreateFile    FsHelperOp = "create_file"
	FsHelperOpDelete        FsHelperOp = "delete"
	FsHelperOpRename        FsHelperOp = "rename"
	FsHelperOpEnsureDir     FsHelperOp = "ensure_dir"
)

func validFsHelperOp(op FsHelperOp) bool {
	switch op {
	case FsHelperOpValidateWrite, FsHelperOpWriteFile, FsHelperOpPutFile,
		FsHelperOpCreateFile, FsHelperOpDelete, FsHelperOpRename, FsHelperOpEnsureDir:
		return true
	default:
		return false
	}
}

// FsHelperRequest 一次 helper 请求。
//
// 注意：刻意不包含 Principal / ACL 参数；LeasePlan 仅为父进程下发的只读租约上下文。
// 所有字段经严格 JSON 解码（DisallowUnknownFields），任何额外字段（如 "principal" / "acl" /
// "path"）都按协议错误拒绝。
type FsHelperRequest struct {
	ID              string     `json:"id,omitempty"`
	Op              FsHelperOp `json:"op"`
	Plan            LeasePlan  `json:"plan"`
	LeaseID         string     `json:"lease_id"`
	Operation       Operation  `json:"operation"`
	RequestedPath   string     `json:"requested_path"`
	DestinationPath string     `json:"destination_path,omitempty"`
	Content         []byte     `json:"content,omitempty"`
	// LogicalTaskID/TaskID/Attempt 仅用于与租约内绑定身份做一致性校验（不匹配即 out_of_lease）。
	LogicalTaskID string `json:"logical_task_id,omitempty"`
	TaskID        string `json:"task_id,omitempty"`
	Attempt       int    `json:"attempt,omitempty"`
}

// FsHelperResult 成功响应结果（不回传底层句柄）。
type FsHelperResult struct {
	LeaseID       string       `json:"lease_id,omitempty"`
	Operation     Operation    `json:"operation,omitempty"`
	RequestedPath string       `json:"requested_path,omitempty"`
	CanonicalPath string       `json:"canonical_path,omitempty"`
	Identity      FileIdentity `json:"identity,omitempty"`
	IsReparse     bool         `json:"is_reparse,omitempty"`
}

// FsHelperResponse 一次 helper 响应；失败时 Rejection 必填（结构化拒绝，fail-closed）。
type FsHelperResponse struct {
	ID              string          `json:"id,omitempty"`
	ProtocolVersion int             `json:"protocol_version"`
	OK              bool            `json:"ok"`
	Op              FsHelperOp      `json:"op,omitempty"`
	Rejection       *FsRejection    `json:"rejection,omitempty"`
	Result          *FsHelperResult `json:"result,omitempty"`
}

// FsHelperProtocolError 帧/协议级错误。
type FsHelperProtocolError struct {
	Code   string
	Detail string
	Err    error
}

func (e *FsHelperProtocolError) Error() string {
	if e == nil {
		return ""
	}
	msg := "fs-helper protocol error"
	if e.Code != "" {
		msg += " [" + e.Code + "]"
	}
	if e.Detail != "" {
		msg += ": " + e.Detail
	}
	return msg
}

func (e *FsHelperProtocolError) Unwrap() error { return e.Err }

func fsHelperProtocolErr(detail string, err error) *FsHelperProtocolError {
	return &FsHelperProtocolError{Code: FsHelperCodeProtocolError, Detail: detail, Err: err}
}

// WriteFsHelperFrame 写入一帧：4 字节大端长度 + 载荷。
func WriteFsHelperFrame(w io.Writer, payload []byte) error {
	if w == nil {
		return errors.New("fs-helper: nil writer")
	}
	if len(payload) == 0 {
		return fsHelperProtocolErr("empty frame", nil)
	}
	if len(payload) > FsHelperMaxFrameBytes {
		return fsHelperProtocolErr(fmt.Sprintf("frame too large: %d > %d", len(payload), FsHelperMaxFrameBytes), nil)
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

// ReadFsHelperFrame 读取一帧载荷；空帧/超限/截断均返回 *FsHelperProtocolError（或 io.EOF）。
func ReadFsHelperFrame(r io.Reader) ([]byte, error) {
	if r == nil {
		return nil, errors.New("fs-helper: nil reader")
	}
	var hdr [4]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, err
	}
	n := binary.BigEndian.Uint32(hdr[:])
	if n == 0 {
		return nil, fsHelperProtocolErr("empty frame", nil)
	}
	if uint64(n) > FsHelperMaxFrameBytes {
		return nil, fsHelperProtocolErr(fmt.Sprintf("frame too large: %d > %d", n, FsHelperMaxFrameBytes), nil)
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(r, buf); err != nil {
		return nil, fsHelperProtocolErr("truncated frame", err)
	}
	return buf, nil
}

// WriteFsHelperRequest 编码并写入请求帧。
func WriteFsHelperRequest(w io.Writer, req FsHelperRequest) error {
	payload, err := json.Marshal(req)
	if err != nil {
		return err
	}
	return WriteFsHelperFrame(w, payload)
}

// decodeStrictJSONObject 严格解码单个 JSON 对象（拒绝未知字段与尾随数据）。
func decodeStrictJSONObject(data []byte, out any) error {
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

// DecodeFsHelperRequest 严格解码请求载荷。
func DecodeFsHelperRequest(payload []byte) (FsHelperRequest, error) {
	var req FsHelperRequest
	if err := decodeStrictJSONObject(payload, &req); err != nil {
		return FsHelperRequest{}, fsHelperProtocolErr("invalid request JSON: "+err.Error(), err)
	}
	return req, nil
}

// ReadFsHelperRequest 读帧并严格解码请求。
func ReadFsHelperRequest(r io.Reader) (FsHelperRequest, error) {
	payload, err := ReadFsHelperFrame(r)
	if err != nil {
		return FsHelperRequest{}, err
	}
	return DecodeFsHelperRequest(payload)
}

// WriteFsHelperResponse 编码并写入响应帧。
func WriteFsHelperResponse(w io.Writer, resp FsHelperResponse) error {
	if resp.ProtocolVersion == 0 {
		resp.ProtocolVersion = FsHelperProtocolVersion
	}
	payload, err := json.Marshal(resp)
	if err != nil {
		return err
	}
	return WriteFsHelperFrame(w, payload)
}

// ReadFsHelperResponse 读帧并解码响应；响应字段向后兼容，不拒绝未知字段。
func ReadFsHelperResponse(r io.Reader) (FsHelperResponse, error) {
	payload, err := ReadFsHelperFrame(r)
	if err != nil {
		return FsHelperResponse{}, err
	}
	var resp FsHelperResponse
	if err := json.Unmarshal(payload, &resp); err != nil {
		return FsHelperResponse{}, fsHelperProtocolErr("invalid response JSON: "+err.Error(), err)
	}
	if resp.ProtocolVersion != 0 && resp.ProtocolVersion != FsHelperProtocolVersion {
		return FsHelperResponse{}, fsHelperProtocolErr(fmt.Sprintf("unsupported protocol version %d", resp.ProtocolVersion), nil)
	}
	return resp, nil
}

// normalizeFsHelperOp 归一化操作名（严格受限：仅窄接口五种）。
func normalizeFsHelperOp(op FsHelperOp) FsHelperOp {
	return FsHelperOp(strings.ToLower(strings.TrimSpace(string(op))))
}
