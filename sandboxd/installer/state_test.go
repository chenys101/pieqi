package installer

import (
	"errors"
	"testing"
)

func TestInstallerStateTransitionTable(t *testing.T) {
	legal := []struct {
		from InstallerState
		op   string
		want InstallerState
	}{
		{InstallerAbsent, "install", InstallerInstalled},
		{InstallerInstalled, "upgrade", InstallerInstalled},
		{InstallerInstalled, "rollback", InstallerInstalled},
		{InstallerInstalled, "repair", InstallerInstalled},
		{InstallerInstalled, "uninstall", InstallerAbsent},
		{InstallerAbsent, "uninstall", InstallerAbsent},
	}
	for _, tc := range legal {
		got, err := transitionInstallerState(tc.from, tc.op)
		if err != nil {
			t.Fatalf("%s + %s: %v", tc.from, tc.op, err)
		}
		if got != tc.want {
			t.Fatalf("%s + %s = %s, want %s", tc.from, tc.op, got, tc.want)
		}
	}
	illegal := []struct {
		from InstallerState
		op   string
	}{
		{InstallerInstalled, "install"},
		{InstallerAbsent, "upgrade"},
		{InstallerAbsent, "rollback"},
		{InstallerAbsent, "repair"},
		{InstallerAbsent, "unknown"},
	}
	for _, tc := range illegal {
		if _, err := transitionInstallerState(tc.from, tc.op); !errors.Is(err, ErrIllegalTransition) {
			t.Fatalf("%s + %s err = %v, want ErrIllegalTransition", tc.from, tc.op, err)
		}
	}
}
