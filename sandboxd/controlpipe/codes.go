// Package controlpipe implements the sandboxd M5-2b named-pipe control-plane
// prototype and its security boundary (DACL deny for sandbox SIDs, peer token
// validation, server-side frame/timeout/dedup/concurrency constraints).
//
// It is a local prototype only: it does not install services, implement M5-2a
// lifecycle or M5-3 installer, or materialize real ACLs/srt-win state.
package controlpipe

import (
	"errors"
	"io"
	"time"
)

// Stable control-plane transport error codes (WireError.Code).
const (
	// CodeTimeout frame/handshake/write timeout (slow-client protection).
	CodeTimeout = "timeout"
	// CodeTooManyConnections connection rejected before handshake due to limit.
	CodeTooManyConnections = "too_many_connections"
	// CodeDuplicateRequest duplicate request_id within one session.
	CodeDuplicateRequest = "duplicate_request"
	// CodeHandshakeRequired first message must be hello handshake.
	CodeHandshakeRequired = "handshake_required"
	// CodeSelfTestUnavailable selftest provider is not configured (fail-closed).
	CodeSelfTestUnavailable = "selftest_unavailable"
	// CodeSelfTestTimeout selftest exceeded the server/request timeout.
	CodeSelfTestTimeout = "selftest_timeout"
	// CodeSelfTestCanceled selftest was canceled by server shutdown or provider.
	CodeSelfTestCanceled = "selftest_canceled"
	// CodeSelfTestResponseTooLarge selftest report exceeds item/frame limits.
	CodeSelfTestResponseTooLarge = "selftest_response_too_large"
)

const (
	DefaultMaxConnections   = 8
	DefaultMaxFrameBytes    = 256 * 1024
	DefaultHandshakeTimeout = 5 * time.Second
	DefaultReadTimeout      = 10 * time.Second
	DefaultWriteTimeout     = 5 * time.Second
	DefaultMaxRequestIDs    = 1024
	DefaultSelfTestTimeout  = 10 * time.Second
	MaxSelfTestItems        = 128
	MaxSelfTestEvidenceLen  = 240
	MaxSelfTestFieldLen     = 80
	PipePrefix              = `\\.\pipe\`
	PipeNamePrefix          = `\\.\pipe\pieqi-sandboxd-`
	PipeNameMaxLen          = 256
)

// Well-known SIDs used to reject broad/unsafe security configuration.
const (
	SIDSystem         = "S-1-5-18"
	SIDAdministrators = "S-1-5-32-544"
	SIDEveryone       = "S-1-1-0"
	SIDUsers          = "S-1-5-32-545"
	SIDAnonymous      = "S-1-5-7"
	SIDAuthUsers      = "S-1-5-11"
)

// ErrUnsupported is returned on non-Windows builds where the real named-pipe
// control plane is unavailable.
var ErrUnsupported = errors.New("controlpipe: named pipe control plane is only supported on Windows")

// Stream is the minimal control-plane connection stream (Windows named pipe
// implementation supports deadlines via overlapped I/O).
type Stream interface {
	io.ReadWriteCloser
	SetReadDeadline(t time.Time) error
	SetWriteDeadline(t time.Time) error
}

type platformConn struct {
	stream    Stream
	clientPID uint32
	closeFn   func()
}

func (c platformConn) close() {
	if c.closeFn != nil {
		c.closeFn()
		return
	}
	if c.stream != nil {
		_ = c.stream.Close()
	}
}

type platformListener interface {
	Accept() (platformConn, error)
	Close() error
	Cleanup() error
}

var errListenerClosed = errors.New("controlpipe: listener closed")
