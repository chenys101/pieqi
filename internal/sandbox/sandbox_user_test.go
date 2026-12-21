package sandbox

import (
	"strings"
	"testing"
)

func TestParseSandboxSIDFromStatusJSON(t *testing.T) {
	const validSID = "S-1-5-21-516428644-1466633620-1238176749-1006"
	const otherSID = "S-1-5-21-516428644-1466633620-1238176749-1007"
	ok := `{"ambient":{"paths":[]},"user":{"marker_version":3,"user":{"exists":true,"name":"srt-sandbox","sid":"` + validSID + `"}},"wfp":{"state":"cannot-read"}}`
	sid, err := parseSandboxSIDFromStatusJSON([]byte(ok))
	if err != nil {
		t.Fatalf("parse valid status: %v", err)
	}
	if sid != validSID {
		t.Fatalf("sid=%q want %q", sid, validSID)
	}

	// marker_user_sid only / user.user.sid only are both accepted.
	markerOnly := `{"user":{"marker_user_sid":"` + validSID + `","user":{"exists":true,"sid":""}}}`
	if got, err := parseSandboxSIDFromStatusJSON([]byte(markerOnly)); err != nil || got != validSID {
		t.Fatalf("marker-only: sid=%q err=%v", got, err)
	}
	acctOnly := `{"user":{"marker_user_sid":"","user":{"exists":true,"sid":"` + validSID + `"}}}`
	if got, err := parseSandboxSIDFromStatusJSON([]byte(acctOnly)); err != nil || got != validSID {
		t.Fatalf("account-only: sid=%q err=%v", got, err)
	}
	// Both present and equal (case-insensitive) accepted.
	bothSame := `{"user":{"marker_user_sid":"` + strings.ToLower(validSID) + `","user":{"exists":true,"sid":"` + validSID + `"}}}`
	if got, err := parseSandboxSIDFromStatusJSON([]byte(bothSame)); err != nil || !strings.EqualFold(got, validSID) {
		t.Fatalf("both-same: sid=%q err=%v", got, err)
	}
	// Both present and conflicting -> explicit status_sid_conflict failure.
	conflict := `{"user":{"marker_user_sid":"` + validSID + `","user":{"exists":true,"sid":"` + otherSID + `"}}}`
	if got, err := parseSandboxSIDFromStatusJSON([]byte(conflict)); err == nil || got != "" {
		t.Fatalf("conflict accepted: sid=%q err=%v", got, err)
	} else if SIDErrorCode(err) != SIDCodeStatusConflict {
		t.Fatalf("conflict code=%q want %q", SIDErrorCode(err), SIDCodeStatusConflict)
	}

	cases := []struct {
		name     string
		body     string
		wantCode string
	}{
		{"not-json", "not json at all", SIDCodeDiscoveryFailed},
		{"missing-user", `{"ambient":{}}`, SIDCodeSandboxAccountNotFound},
		{"user-not-provisioned", `{"user":{"user":{"exists":false,"sid":"` + validSID + `"}}}`, SIDCodeSandboxAccountNotFound},
		{"invalid-sid", `{"user":{"user":{"exists":true,"sid":"not-a-sid"}}}`, SIDCodeInvalid},
		{"empty-sid", `{"user":{"user":{"exists":true,"sid":"   "}}}`, SIDCodeNotConfigured},
		{"broad-sid", `{"user":{"marker_user_sid":"S-1-5-18","user":{"exists":true,"sid":"S-1-5-18"}}}`, SIDCodeBroadRejected},
		{"broad-guest", `{"user":{"user":{"exists":true,"sid":"S-1-5-32-546"}}}`, SIDCodeBroadRejected},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sid, err := parseSandboxSIDFromStatusJSON([]byte(tc.body))
			if err == nil || sid != "" {
				t.Fatalf("expected fail-closed error, sid=%q err=%v", sid, err)
			}
			if code := SIDErrorCode(err); code != tc.wantCode {
				t.Fatalf("code=%q want %q (err=%v)", code, tc.wantCode, err)
			}
		})
	}
}
