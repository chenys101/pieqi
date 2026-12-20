package agent

import (
	"context"
	"testing"
	"time"

	"pieqi/internal/config"
)

// TestClose_NonHalfCloserSkipsGracefulWait verifies Close falls back to
// Transport.Close (no CloseWrite) when the transport does not implement
// transport.HalfCloser, and does not hang waiting for graceful shutdown.
func TestClose_NonHalfCloserSkipsGracefulWait(t *testing.T) {
	tr := newCloseCountTransport() // implements Transport only, not HalfCloser
	a := NewACPAgent(config.ACPConfig{AgentType: "claude-code"}, nil)
	a.tr = tr
	a.markDone()

	start := time.Now()
	if err := a.Close(context.Background()); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if time.Since(start) > time.Second {
		t.Fatalf("Close with non-HalfCloser took %v", time.Since(start))
	}
	if tr.closeCalls.Load() < 1 {
		t.Fatal("Transport.Close not called for non-HalfCloser transport")
	}
	if tr.killCalls.Load() != 0 {
		t.Fatalf("Kill called %d times, want 0", tr.killCalls.Load())
	}
}
