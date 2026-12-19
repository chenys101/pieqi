// Package pipe implements the host-side Windows Named Pipe used to feed ACP
// requests into a sandboxed agent process.
//
// The host is the ACP client and therefore writes only: the pipe server is
// created with PIPE_ACCESS_OUTBOUND, a single instance, byte mode and
// PIPE_REJECT_REMOTE_CLIENTS. The sandboxed agent opens the pipe read-only via
// cmd.exe redirection (`< \.\pipe\<name>`). No data travels back over this
// pipe; agent stdout is carried by the sandbox exec stream.
package pipe

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
)

// ErrUnsupported is returned on platforms without Windows Named Pipe support.
var ErrUnsupported = errors.New("pipe: named pipe server is only supported on Windows")

// ErrClosed is returned when operations are attempted on a closed server.
var ErrClosed = errors.New("pipe: server closed")

// ErrNotConnected is returned when writing before a verified client connected.
var ErrNotConnected = errors.New("pipe: no verified client connected")

// Config describes the pipe security principals and optional fixed name.
type Config struct {
	// UserSID is the current host user SID (full access ACE).
	UserSID string
	// SandboxSID is the sandbox principal SID (generic read ACE).
	SandboxSID string
	// PipeName optionally overrides the random pipe name (mainly tests).
	// When empty, NewServer generates `\.\pipe\pieqi-acp-<random>`.
	PipeName string
	// BufferSize is the pipe buffer size in bytes; 0 uses 64 KiB.
	BufferSize int
}

// ClientInfo is the identity of the connected pipe client.
type ClientInfo struct {
	PID uint32
}

// Verifier decides whether a connected client is acceptable. Returning an
// error causes the server to disconnect and keep waiting for another client.
type Verifier func(ClientInfo) error

type backend interface {
	Connect(ctx context.Context) error
	ClientPID() (uint32, error)
	Disconnect() error
	Write(ctx context.Context, p []byte) (int, error)
	Close() error
}

// Server owns one single-instance outbound Named Pipe.
type Server struct {
	name string
	cfg  Config
	b    backend

	mu        sync.Mutex
	connected bool
	closed    bool
	ioMu      sync.Mutex // serializes writes vs Close/Disconnect
}

func newServerWithBackend(name string, cfg Config, b backend) *Server {
	return &Server{name: name, cfg: cfg, b: b}
}

// NewServer creates the single-instance outbound pipe. The pipe exists when
// NewServer returns (before any client connects).
func NewServer(cfg Config) (*Server, error) {
	return newPlatformServer(cfg)
}

// Name returns the full pipe path (`\.\pipe\...`).
func (s *Server) Name() string { return s.name }

// Config returns a copy of the server configuration.
func (s *Server) Config() Config { return s.cfg }

// WaitForClient waits until an acceptable client connects. Verification
// failures disconnect the client and continue waiting (pipe reuse) until ctx
// is done or a client is accepted.
func (s *Server) WaitForClient(ctx context.Context, verify Verifier) (ClientInfo, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	for {
		s.mu.Lock()
		closed := s.closed
		s.mu.Unlock()
		if closed {
			return ClientInfo{}, ErrClosed
		}
		if err := ctx.Err(); err != nil {
			return ClientInfo{}, err
		}
		if err := s.b.Connect(ctx); err != nil {
			return ClientInfo{}, err
		}
		pid, err := s.b.ClientPID()
		if err != nil {
			_ = s.b.Disconnect()
			return ClientInfo{}, err
		}
		info := ClientInfo{PID: pid}
		if verify != nil {
			if err := verify(info); err != nil {
				_ = s.b.Disconnect()
				continue
			}
		}
		s.mu.Lock()
		s.connected = true
		s.mu.Unlock()
		return info, nil
	}
}

// Disconnect disconnects the current client so the same pipe handle can accept
// another connection.
func (s *Server) Disconnect() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ErrClosed
	}
	s.connected = false
	s.mu.Unlock()
	return s.b.Disconnect()
}

// WriteContext writes all bytes to the connected pipe client, honoring ctx
// cancellation by cancelling pending overlapped I/O.
func (s *Server) WriteContext(ctx context.Context, p []byte) (int, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	closed := s.closed
	connected := s.connected
	s.mu.Unlock()
	if closed {
		return 0, ErrClosed
	}
	if !connected {
		return 0, ErrNotConnected
	}
	s.ioMu.Lock()
	defer s.ioMu.Unlock()
	if s.closed {
		return 0, ErrClosed
	}
	return s.b.Write(ctx, p)
}

// Write writes all bytes using a background context.
func (s *Server) Write(p []byte) (int, error) {
	return s.WriteContext(context.Background(), p)
}

// Close releases the pipe and its security descriptor. Idempotent.
func (s *Server) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.connected = false
	s.mu.Unlock()
	s.ioMu.Lock()
	defer s.ioMu.Unlock()
	return s.b.Close()
}

// RandomPipeName returns a fresh pipe path with 128 bits of randomness.
func RandomPipeName() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("pipe: random name: %w", err)
	}
	return `\\.\pipe\pieqi-acp-` + hex.EncodeToString(b[:]), nil
}

// BuildSDDL builds the protected DACL:
//
//	D:P(A;;FA;;;BA)(A;;FA;;;<user>)(A;;GR;;;<sandbox>)
//
// Administrators and the current host user get full access; the sandbox
// principal gets generic read only. No broad principals are allowed.
func BuildSDDL(userSID, sandboxSID string) (string, error) {
	user, err := canonicalSID(userSID)
	if err != nil {
		return "", fmt.Errorf("pipe: user SID: %w", err)
	}
	sandbox, err := canonicalSID(sandboxSID)
	if err != nil {
		return "", fmt.Errorf("pipe: sandbox SID: %w", err)
	}
	if strings.EqualFold(user, "") || strings.EqualFold(sandbox, "") {
		return "", errors.New("pipe: empty SID")
	}
	return fmt.Sprintf("D:P(A;;FA;;;BA)(A;;FA;;;%s)(A;;GR;;;%s)", user, sandbox), nil
}
