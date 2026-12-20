package sandbox

import "testing"

func TestParseSandboxSIDFromStatusJSON(t *testing.T) {
	const validSID = "S-1-5-21-516428644-1466633620-1238176749-1006"
	ok := `{"ambient":{"paths":[]},"user":{"marker_version":3,"user":{"exists":true,"name":"srt-sandbox","sid":"` + validSID + `"}},"wfp":{"state":"cannot-read"}}`
	sid, err := parseSandboxSIDFromStatusJSON([]byte(ok))
	if err != nil {
		t.Fatalf("parse valid status: %v", err)
	}
	if sid != validSID {
		t.Fatalf("sid=%q want %q", sid, validSID)
	}

	cases := []struct {
		name string
		body string
	}{
		{"not-json", "not json at all"},
		{"missing-user", `{"ambient":{}}`},
		{"user-not-provisioned", `{"user":{"user":{"exists":false,"sid":"` + validSID + `"}}}`},
		{"invalid-sid", `{"user":{"user":{"exists":true,"sid":"not-a-sid"}}}`},
		{"empty-sid", `{"user":{"user":{"exists":true,"sid":"   "}}}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if sid, err := parseSandboxSIDFromStatusJSON([]byte(tc.body)); err == nil || sid != "" {
				t.Fatalf("expected fail-closed error, sid=%q err=%v", sid, err)
			}
		})
	}
}
