package lifecycle

import (
	"errors"
	"testing"
	"time"
)

func TestIdentityAndConsentValidation(t *testing.T) {
	if err := ValidatePerUserIdentity("tester", false, "tester"); err != nil {
		t.Fatalf("valid identity: %v", err)
	}
	if err := ValidatePerUserIdentity("TESTER", false, "tester"); err != nil {
		t.Fatalf("case-insensitive identity: %v", err)
	}
	if err := ValidatePerUserIdentity("other", false, "tester"); !errors.Is(err, ErrNonCurrentUser) {
		t.Fatalf("other user err=%v, want ErrNonCurrentUser", err)
	}
	if err := ValidatePerUserIdentity("tester", true, "tester"); !errors.Is(err, ErrSystemIdentityForbidden) {
		t.Fatalf("service config err=%v, want ErrSystemIdentityForbidden", err)
	}
	for _, acct := range []string{
		"LocalSystem", `NT AUTHORITY\SYSTEM`, "SYSTEM", "LocalService",
		`NT AUTHORITY\LocalService`, "NetworkService", `NT AUTHORITY\NetworkService`,
		"S-1-5-18", "S-1-5-19", "S-1-5-20", `NT SERVICE\Foo`, `CONTOSO\SYSTEM`, "MACHINE$",
	} {
		if !IsReservedSystemAccount(acct) {
			t.Fatalf("account %q should be reserved", acct)
		}
		if err := ValidatePerUserIdentity(acct, false, acct); !errors.Is(err, ErrSystemIdentityForbidden) {
			t.Fatalf("ValidatePerUserIdentity(%q) err=%v, want ErrSystemIdentityForbidden", acct, err)
		}
	}
	if err := ValidatePerUserIdentity("", false, "tester"); !errors.Is(err, ErrInvalidIdentity) {
		t.Fatalf("empty identity err=%v", err)
	}
	if err := ValidatePerUserIdentity("tester", false, ""); !errors.Is(err, ErrInvalidIdentity) {
		t.Fatalf("empty current err=%v", err)
	}

	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	valid := ConsentRecord{Version: ConsentVersion, User: "tester", GrantedAt: now.Add(-time.Minute)}
	if err := valid.Validate("tester", now); err != nil {
		t.Fatalf("valid consent: %v", err)
	}
	badVersion := valid
	badVersion.Version = ConsentVersion + 1
	if err := badVersion.Validate("tester", now); !errors.Is(err, ErrConsentInvalid) {
		t.Fatalf("bad consent version err=%v", err)
	}
	badUser := valid
	badUser.User = "other"
	if err := badUser.Validate("tester", now); !errors.Is(err, ErrConsentInvalid) {
		t.Fatalf("bad consent user err=%v", err)
	}
	reserved := valid
	reserved.User = `NT AUTHORITY\SYSTEM`
	if err := reserved.Validate(reserved.User, now); !errors.Is(err, ErrConsentInvalid) {
		t.Fatalf("reserved consent user err=%v", err)
	}
	zero := valid
	zero.GrantedAt = time.Time{}
	if err := zero.Validate("tester", now); !errors.Is(err, ErrConsentInvalid) {
		t.Fatalf("zero granted_at err=%v", err)
	}
	future := valid
	future.GrantedAt = now.Add(time.Hour)
	if err := future.Validate("tester", now); !errors.Is(err, ErrConsentInvalid) {
		t.Fatalf("future granted_at err=%v", err)
	}
}
