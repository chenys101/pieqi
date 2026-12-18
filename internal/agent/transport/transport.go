// Package transport defines the byte-stream + lifecycle seam between ACPAgent
// and the agent process.
//
// The default implementation (LocalStdioTransport) spawns a local child process
// with stdio pipes, preserving the pre-existing non-sandbox behavior. Sandbox
// mode supplies a different Transport implementation that speaks to an agent
// running inside a sandbox via a Named Pipe.
package transport

import (
	"context"
	"io"
)

// Spec is the launch description handed to a Factory.
type Spec struct {
	// Command is the executable to run (already resolved by the caller).
	Command string
	// Args are the command-line arguments.
	Args []string
	// Dir is the child working directory; empty means inherit the caller's cwd.
	Dir string
	// Env is the complete child environment; nil means inherit the caller's env.
	Env []string
	// Stderr receives the child's stderr; nil discards it.
	Stderr io.Writer
	// TaskID is the owning task id (empty for non-task scenarios such as title
	// generation or model probing).
	TaskID string
	// Attempt is the normalized task attempt (0 is treated as 1 by callers).
	Attempt int
}

// Transport is the byte-stream and lifecycle handle for one agent connection.
//
// Contract:
//   - Read/Write carry ACP JSON-RPC bytes.
//   - Close closes I/O only (idempotent, must unblock pending Read/Write) and
//     must not kill the process; Wait can still be called afterwards.
//   - Kill terminates the underlying process/transport and confirms exit.
//   - Wait blocks until exit and returns a cached result; it is safe to call
//     from multiple goroutines and after Kill/Close.
type Transport interface {
	io.ReadWriteCloser
	Kill() error
	Wait() error
}

// HalfCloser is an optional capability for transports that can half-close the
// write side (stdin EOF) while keeping the read side alive.
type HalfCloser interface {
	CloseWrite() error
}

// Factory starts a Transport for spec.
type Factory func(ctx context.Context, spec Spec) (Transport, error)

// LocalFactory is the default factory: spawn a local child process with stdio
// pipes.
func LocalFactory(ctx context.Context, spec Spec) (Transport, error) {
	return StartLocal(ctx, spec)
}
