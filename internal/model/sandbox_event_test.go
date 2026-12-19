package model

import "testing"

func TestDenialSource_EnumAndAuthority(t *testing.T) {
	want := map[DenialSource]bool{
		DenialSourcePolicy:         false,
		DenialSourceNetworkProxy:   true,
		DenialSourceWindowsAudit:   true,
		DenialSourceToolBestEffort: false,
	}
	for src, auth := range want {
		if got := src.IsAuthoritativeOS(); got != auth {
			t.Errorf("%s.IsAuthoritativeOS()=%v, want %v", src, got, auth)
		}
	}
	if DenialSourceToolBestEffort.IsAuthoritativeOS() {
		t.Fatal("tool_best_effort must never upgrade to authoritative OS event")
	}
	if NormalizeDenialSource("unknown") != DenialSourceToolBestEffort {
		t.Fatal("unknown DenialSource must fall back to tool_best_effort")
	}
}
