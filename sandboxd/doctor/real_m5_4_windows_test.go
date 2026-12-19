//go:build windows

package doctor

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"testing"
	"time"

	"github.com/chenys101/pieqi/sandboxd/contract"
	"github.com/chenys101/pieqi/sandboxd/controlpipe"
)

// TestControlPlaneReachable_DefaultDialTempServer starts an in-process
// temporary controlpipe server with a unique pipe name (no service install,
// never port 3000) and verifies the probe's default current-user dial path,
// then verifies the same probe fails closed once the pipe is gone.
func TestControlPlaneReachable_DefaultDialTempServer(t *testing.T) {
	var nonce [8]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		t.Fatal(err)
	}
	pipeName := `\\.\pipe\pieqi-sandboxd-m54-` + hex.EncodeToString(nonce[:])
	srv, err := controlpipe.NewServer(controlpipe.Config{
		PipeName: pipeName,
		Security: controlpipe.SecurityConfig{
			SandboxSIDs: []string{"S-1-5-21-2222222222-3333333333-4444444444-1006"},
		},
		ServerProfile: contract.ServerProfile{
			Versions: contract.VersionRange{Min: contract.ContractVersion, Max: contract.ContractVersion},
			Backend:  "doctor-temp-cp-test",
		},
		MaxConnections:   4,
		HandshakeTimeout: time.Second,
		ReadTimeout:      time.Second,
		WriteTimeout:     time.Second,
		MaxRequestIDs:    16,
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	if err := srv.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	// Wait until the named pipe is actually connectable before invoking the
	// probe (readiness poll, not a fixed sleep). Start() creates the pipe
	// instance synchronously, but accepting is asynchronous and under load the
	// first probe attempt should not race listener readiness.
	readyDeadline := time.Now().Add(2 * time.Second)
	for {
		st, dialErr := controlpipe.Dial(pipeName, 200*time.Millisecond)
		if dialErr == nil {
			_ = st.Close()
			break
		}
		if time.Now().After(readyDeadline) {
			t.Fatalf("temp controlpipe never became dialable: %v", dialErr)
		}
		time.Sleep(10 * time.Millisecond)
	}
	stopped := false
	stop := func() {
		if stopped {
			return
		}
		stopped = true
		if err := srv.Stop(); err != nil {
			t.Errorf("Stop: %v", err)
		}
	}
	defer stop()

	root := t.TempDir()
	probes := mkRealProbes(t, RealProbeConfig{
		// Generous budget: positive reachability must not depend on machine load.
		TempRoot: root, ControlPlanePipeName: pipeName, ControlPlaneTimeout: 2 * time.Second,
	})
	out := findProbe(t, probes, ProbeControlPlaneReachable).Run(context.Background())
	if out.Status != StatusPass {
		t.Fatalf("temp controlpipe dial = %+v", out)
	}
	stop()

	probes2 := mkRealProbes(t, RealProbeConfig{
		TempRoot: root, ControlPlanePipeName: pipeName, ControlPlaneTimeout: 150 * time.Millisecond,
	})
	out2 := findProbe(t, probes2, ProbeControlPlaneReachable).Run(context.Background())
	// Removed pipe must fail closed. Dial now reports DeadlineExceeded on
	// timeout, so both the probe timer and the dial result deterministically
	// classify as controlplane_timeout (no race with controlplane_unreachable).
	if out2.Status != StatusFail || out2.ReasonCode != "controlplane_timeout" {
		t.Fatalf("removed pipe dial = %+v", out2)
	}
}
