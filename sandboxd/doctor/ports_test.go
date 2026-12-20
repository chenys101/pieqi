package doctor

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func hasWarningCode(ws []PortWarning, code string) bool {
	for _, w := range ws {
		if w.Code == code {
			return true
		}
	}
	return false
}

func findWarning(ws []PortWarning, code string) *PortWarning {
	for i := range ws {
		if ws[i].Code == code {
			return &ws[i]
		}
	}
	return nil
}

func TestPorts_MissingAndInvalidConfig(t *testing.T) {
	ws := AnalyzeListeners(PortConfig{})
	if len(ws) != 1 || ws[0].Code != WarnListenerConfigMissing ||
		ws[0].Severity != SeverityWarning || ws[0].Suggestion == "" {
		t.Fatalf("missing config warnings = %+v", ws)
	}
	ws = AnalyzeListeners(PortConfig{CloudTunnelEnabled: true, CloudTunnelMode: "named"})
	if !hasWarningCode(ws, WarnListenerConfigMissing) || !hasWarningCode(ws, WarnCloudTunnelExposed) {
		t.Fatalf("missing config + tunnel warnings = %+v", ws)
	}
	ws = AnalyzeListeners(PortConfig{Listeners: []ListenerInfo{{Name: "api", Kind: "admin", Address: "127.0.0.1"}}})
	if len(ws) != 1 || ws[0].Code != WarnListenerConfigInvalid || ws[0].Scope != ScopeInvalid {
		t.Fatalf("invalid address warnings = %+v", ws)
	}
}

func TestPorts_LoopbackIsQuiet(t *testing.T) {
	cases := []ListenerInfo{
		{Name: "api", Kind: "admin", Address: "127.0.0.1:3000"},
		{Name: "api", Kind: "admin", Address: "[::1]:3000"},
		{Name: "api", Kind: "api", Address: "localhost:3000"},
		{Name: "bridge", Kind: "bridge", Address: "127.0.0.1:18790"},
		{Name: "api", Kind: "admin", Address: "127.0.0.1:3000", AuthMode: "none"},
	}
	for _, tc := range cases {
		if ws := AnalyzeListeners(PortConfig{Listeners: []ListenerInfo{tc}}); len(ws) != 0 {
			t.Fatalf("loopback listener %+v warned: %+v", tc, ws)
		}
	}
}

func TestPorts_WildcardLANPublicExposure(t *testing.T) {
	cases := []struct {
		name      string
		listener  ListenerInfo
		wantScope string
		wantSev   string
	}{
		{
			name:      "wildcard v4 no auth",
			listener:  ListenerInfo{Name: "api", Kind: "admin", Address: "0.0.0.0:3000"},
			wantScope: ScopeWildcard, wantSev: SeverityCritical,
		},
		{
			name:      "wildcard v6 no auth",
			listener:  ListenerInfo{Name: "api", Kind: "admin", Address: "[::]:3000"},
			wantScope: ScopeWildcard, wantSev: SeverityCritical,
		},
		{
			name:      "empty host colon port",
			listener:  ListenerInfo{Name: "api", Kind: "control", Address: ":3000"},
			wantScope: ScopeWildcard, wantSev: SeverityCritical,
		},
		{
			name:      "lan no auth",
			listener:  ListenerInfo{Name: "api", Kind: "admin", Address: "192.168.1.10:3000"},
			wantScope: ScopeLAN, wantSev: SeverityCritical,
		},
		{
			name:      "public no auth",
			listener:  ListenerInfo{Name: "api", Kind: "admin", Address: "8.8.8.8:3000"},
			wantScope: ScopePublic, wantSev: SeverityCritical,
		},
		{
			name:      "hostname no auth",
			listener:  ListenerInfo{Name: "api", Kind: "admin", Address: "internal.example:3000"},
			wantScope: ScopeHostname, wantSev: SeverityCritical,
		},
		{
			name:      "wildcard token mitigated",
			listener:  ListenerInfo{Name: "api", Kind: "admin", Address: "0.0.0.0:3000", AuthMode: "token"},
			wantScope: ScopeWildcard, wantSev: SeverityWarning,
		},
		{
			name:      "lan cf_access mitigated",
			listener:  ListenerInfo{Name: "api", Kind: "admin", Address: "10.0.0.5:3000", AuthMode: "cf_access"},
			wantScope: ScopeLAN, wantSev: SeverityWarning,
		},
		{
			name:      "unknown auth treated as unauth",
			listener:  ListenerInfo{Name: "api", Kind: "admin", Address: "0.0.0.0:3000", AuthMode: "unknown"},
			wantScope: ScopeWildcard, wantSev: SeverityCritical,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ws := AnalyzeListeners(PortConfig{Listeners: []ListenerInfo{tc.listener}})
			w := findWarning(ws, WarnSensitivePortExposed)
			if w == nil {
				t.Fatalf("missing sensitive port warning: %+v", ws)
			}
			if w.Scope != tc.wantScope || w.Severity != tc.wantSev || !w.Sensitive ||
				w.Suggestion == "" || w.Message == "" {
				t.Fatalf("warning = %+v", *w)
			}
			if HighestSeverity(ws) != tc.wantSev {
				t.Fatalf("highest = %q want %q", HighestSeverity(ws), tc.wantSev)
			}
		})
	}
}

func TestPorts_NonSensitiveAndCloudTunnel(t *testing.T) {
	ws := AnalyzeListeners(PortConfig{Listeners: []ListenerInfo{{Name: "bridge", Kind: "bridge", Address: "0.0.0.0:18790"}}})
	w := findWarning(ws, WarnNonLoopbackListener)
	if w == nil || w.Severity != SeverityWarning || w.Sensitive {
		t.Fatalf("non-sensitive warning = %+v", ws)
	}
	ws = AnalyzeListeners(PortConfig{Listeners: []ListenerInfo{{Name: "bridge", Kind: "bridge", Address: "0.0.0.0:18790", AuthMode: "token"}}})
	w = findWarning(ws, WarnNonLoopbackListener)
	if w == nil || w.Severity != SeverityInfo {
		t.Fatalf("non-sensitive authed warning = %+v", ws)
	}

	ws = AnalyzeListeners(PortConfig{
		Listeners:          []ListenerInfo{{Name: "api", Kind: "admin", Address: "127.0.0.1:3000", AuthMode: "cf_access"}},
		CloudTunnelEnabled: true, CloudTunnelMode: "named",
	})
	if len(ws) != 1 || ws[0].Code != WarnCloudTunnelExposed || ws[0].Severity != SeverityInfo {
		t.Fatalf("cloud tunnel loopback = %+v", ws)
	}

	ws = AnalyzeListeners(PortConfig{
		Listeners:          []ListenerInfo{{Name: "api", Kind: "admin", Address: "0.0.0.0:3000"}},
		CloudTunnelEnabled: true, CloudTunnelMode: "quick",
	})
	if !hasWarningCode(ws, WarnSensitivePortExposed) ||
		!hasWarningCode(ws, WarnCloudTunnelSensitiveNoAuth) ||
		!hasWarningCode(ws, WarnCloudTunnelNonLoopback) {
		t.Fatalf("combined warnings = %+v", ws)
	}
	if HighestSeverity(ws) != SeverityCritical {
		t.Fatalf("highest = %q", HighestSeverity(ws))
	}
}

func TestPorts_ReportWarningsAndAuditSummary(t *testing.T) {
	clk := &testClock{t: time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)}
	audit := NewMemoryAuditSink()
	reg := NewRegistry().MustRegister(passProbe("a.req", true))
	pcfg := &PortConfig{Listeners: []ListenerInfo{{Name: "api", Kind: "admin", Address: "0.0.0.0:3000"}}}
	d, err := New(Config{Registry: reg, AuditSink: audit, Listeners: pcfg, Now: clk.Now})
	if err != nil {
		t.Fatal(err)
	}
	rep, err := d.EnsureFresh(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Health != HealthHealthy {
		t.Fatalf("port warnings must not hide probe health: %+v", rep)
	}
	if rep.HighestWarningSeverity != SeverityCritical || len(rep.Warnings) == 0 {
		t.Fatalf("report warnings = %+v", rep.Warnings)
	}
	recs := audit.Records()
	if len(recs) != 1 || len(recs[0].Payload.Warnings) == 0 {
		t.Fatalf("audit records = %+v", recs)
	}
	if recs[0].Payload.Warnings[0].Code != WarnSensitivePortExposed ||
		recs[0].Payload.Warnings[0].Port != 3000 {
		t.Fatalf("audit warnings = %+v", recs[0].Payload.Warnings)
	}
	b, _ := json.Marshal(recs[0].Payload.Warnings)
	if strings.Contains(string(b), "0.0.0.0") {
		t.Fatalf("audit warning should not include raw address: %s", b)
	}
}
