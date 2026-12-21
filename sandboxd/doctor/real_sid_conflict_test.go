package doctor

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestDoctorBackend_StatusSIDConflictFailsClosed(t *testing.T) {
	const otherSID = "S-1-5-21-1111111111-2222222222-3333333333-1007"
	b, _ := json.Marshal(map[string]any{
		"user": map[string]any{
			"marker_user_sid":   fakeSID,
			"persistent_grants": map[string]any{"state": "none", "roots": []string{}, "pending": []string{}},
			"profile_grant":     map[string]any{"state": "none"},
			"user":              map[string]any{"exists": true, "sid": otherSID},
		},
	})
	runner := &fakeCmdRunner{handler: func(context.Context, string, []string, string, []string) (CommandResult, error) {
		return CommandResult{ExitCode: 0, Stdout: string(b)}, nil
	}}
	root := t.TempDir()
	probes, err := RealWindowsProbes(RealProbeConfig{
		SrtWinPath:    `C:\ProgramData\pqsrt\srt-win.exe`,
		TempRoot:      root,
		HolderPID:     4242,
		Runner:        runner,
		TrustVerifier: &fakeTrustVerifier{},
	})
	if err != nil {
		t.Fatalf("RealWindowsProbes: %v", err)
	}
	out := findProbe(t, probes, ProbeBackendAvailable).Run(context.Background())
	if out.Status != StatusFail || out.ReasonCode != "status_sid_conflict" {
		t.Fatalf("outcome=%+v want fail status_sid_conflict", out)
	}
	if strings.Contains(out.Evidence, fakeSID) || strings.Contains(out.Evidence, otherSID) {
		t.Fatalf("evidence leaked SID: %q", out.Evidence)
	}
}
