package trust

import (
	"strings"
	"testing"
)

func TestValidateSandboxSID_BroadPrincipalsRejected(t *testing.T) {
	valid := "S-1-5-21-1111111111-2222222222-3333333333-1006"
	if err := ValidateSandboxSID(valid); err != nil {
		t.Fatalf("valid sandbox SID rejected: %v", err)
	}
	broad := []string{
		"S-1-5-18",     // SYSTEM
		"S-1-5-32-544", // Administrators
		"S-1-1-0",      // Everyone
		"S-1-5-32-545", // Users
		"S-1-5-11",     // Authenticated Users
		"S-1-5-32-546", // Guests
		"S-1-5-7",      // Anonymous
		"S-1-5-19",     // Local Service
		"S-1-5-20",     // Network Service
	}
	for _, sid := range broad {
		err := ValidateSandboxSID(sid)
		if err == nil {
			t.Fatalf("broad/system SID %q accepted", sid)
		}
		if code := SIDErrorCode(err); code != CodeSIDBroadRejected {
			t.Fatalf("SID %q code=%q want %q", sid, code, CodeSIDBroadRejected)
		}
		if strings.Contains(err.Error(), sid) {
			t.Fatalf("error leaked SID %q: %q", sid, err.Error())
		}
	}
}

func TestParseStatusSIDJSON_ConflictAndSources(t *testing.T) {
	const sidA = "S-1-5-21-1111111111-2222222222-3333333333-1006"
	const sidB = "S-1-5-21-1111111111-2222222222-3333333333-1007"

	conflict := `{"user":{"marker_user_sid":"` + sidA + `","user":{"exists":true,"sid":"` + sidB + `"}}}`
	if _, err := ParseStatusSIDJSON([]byte(conflict)); SIDErrorCode(err) != CodeStatusSIDConflict {
		t.Fatalf("conflict code=%q want %q (err=%v)", SIDErrorCode(err), CodeStatusSIDConflict, err)
	}
	markerOnly := `{"user":{"marker_user_sid":"` + sidA + `","user":{"exists":true,"sid":""}}}`
	if got, err := ParseStatusSIDJSON([]byte(markerOnly)); err != nil || got != sidA {
		t.Fatalf("marker-only sid=%q err=%v", got, err)
	}
	accountOnly := `{"user":{"marker_user_sid":"","user":{"exists":true,"sid":"` + sidA + `"}}}`
	if got, err := ParseStatusSIDJSON([]byte(accountOnly)); err != nil || got != sidA {
		t.Fatalf("account-only sid=%q err=%v", got, err)
	}
	notProvisioned := `{"user":{"user":{"exists":false,"sid":"` + sidA + `"}}}`
	if _, err := ParseStatusSIDJSON([]byte(notProvisioned)); SIDErrorCode(err) != CodeSandboxAccountNotFound {
		t.Fatalf("not provisioned code=%q want %q", SIDErrorCode(err), CodeSandboxAccountNotFound)
	}
	missing := `{"user":{"user":{"exists":true,"sid":""}}}`
	if _, err := ParseStatusSIDJSON([]byte(missing)); SIDErrorCode(err) != CodeSIDNotConfigured {
		t.Fatalf("missing code=%q want %q", SIDErrorCode(err), CodeSIDNotConfigured)
	}
}
