package lifecycle

import (
	"errors"
	"testing"

	"github.com/chenys101/pieqi/sandboxd/version"
)

func TestVersionCompatibilityPolicy(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"0.1.0-dev", "0.1.0", -1},
		{"0.1.0", "0.2.0", -1},
		{"1.2.3", "1.10.0", -1},
		{"0.2.0-alpha.1", "0.2.0-alpha.2", -1},
		{"0.2.0-alpha.2", "0.2.0", -1},
		{"1.0.0", "1.0.0", 0},
		{"1.0.0+build1", "1.0.0+build2", 0},
	}
	for _, tc := range cases {
		got, err := CompareVersions(tc.a, tc.b)
		if err != nil {
			t.Fatalf("CompareVersions(%q,%q): %v", tc.a, tc.b, err)
		}
		if got != tc.want {
			t.Fatalf("CompareVersions(%q,%q)=%d want %d", tc.a, tc.b, got, tc.want)
		}
	}
	for _, bad := range []string{"", "1.2", "1.2.x", "v1.2.3", "1.2.3-", "1..2"} {
		if _, err := CompareVersions(bad, "1.0.0"); !errors.Is(err, ErrVersionInvalid) {
			t.Fatalf("CompareVersions(%q) err=%v, want ErrVersionInvalid", bad, err)
		}
	}

	policy := DefaultVersionPolicy()
	if policy.ContractVersion != version.ContractVersion() {
		t.Fatalf("policy contract %d != version.ContractVersion %d", policy.ContractVersion, version.ContractVersion())
	}
	cur := CurrentVersionInfo()
	if cur.Version != version.Version || cur.ContractVersion != version.ContractVersion() {
		t.Fatalf("CurrentVersionInfo mismatch: %+v", cur)
	}
	if err := policy.CheckInstall(cur); err != nil {
		t.Fatalf("CheckInstall(current): %v", err)
	}
	if err := policy.CheckInstall(VersionInfo{Version: "0.2.0", ContractVersion: policy.ContractVersion + 1}); !errors.Is(err, ErrContractIncompatible) {
		t.Fatalf("contract mismatch err=%v", err)
	}
	if err := policy.CheckInstall(VersionInfo{Version: "bad", ContractVersion: policy.ContractVersion}); !errors.Is(err, ErrVersionInvalid) {
		t.Fatalf("bad version err=%v", err)
	}

	base := VersionInfo{Version: "0.1.0", ContractVersion: policy.ContractVersion}
	up := VersionInfo{Version: "0.2.0", ContractVersion: policy.ContractVersion}
	if err := policy.CheckUpgrade(base, up); err != nil {
		t.Fatalf("CheckUpgrade 0.1.0->0.2.0: %v", err)
	}
	if err := policy.CheckUpgrade(base, base); err != nil {
		t.Fatalf("CheckUpgrade same version should be idempotent: %v", err)
	}
	if err := policy.CheckUpgrade(up, base); !errors.Is(err, ErrDowngradeNotAllowed) {
		t.Fatalf("downgrade err=%v, want ErrDowngradeNotAllowed", err)
	}
	if err := policy.CheckUpgrade(base, VersionInfo{Version: "1.0.0", ContractVersion: policy.ContractVersion}); !errors.Is(err, ErrVersionIncompatible) {
		t.Fatalf("major bump err=%v, want ErrVersionIncompatible", err)
	}
	if err := policy.CheckUpgrade(base, VersionInfo{Version: "0.2.0", ContractVersion: policy.ContractVersion + 1}); !errors.Is(err, ErrContractIncompatible) {
		t.Fatalf("upgrade contract mismatch err=%v", err)
	}
	if err := policy.CheckRollback(up, base); err != nil {
		t.Fatalf("CheckRollback 0.2.0->0.1.0: %v", err)
	}
	if err := policy.CheckRollback(base, up); !errors.Is(err, ErrVersionIncompatible) {
		t.Fatalf("rollback to newer err=%v, want ErrVersionIncompatible", err)
	}
	if err := policy.CheckRollback(up, VersionInfo{Version: "0.1.0", ContractVersion: policy.ContractVersion + 1}); !errors.Is(err, ErrContractIncompatible) {
		t.Fatalf("rollback contract mismatch err=%v", err)
	}
}
