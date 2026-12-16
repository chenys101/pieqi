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
		TempRoot: root, ControlPlanePipeName: pipeName, ControlPlaneTimeout: 500 * time.Millisecond,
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
	if out2.Status != StatusFail || out2.ReasonCode != "controlplane_unreachable" {
		t.Fatalf("removed pipe dial = %+v", out2)
	}
}
