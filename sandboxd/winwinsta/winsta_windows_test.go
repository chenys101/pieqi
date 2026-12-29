//go:build windows

package winwinsta

import (
	"fmt"
	"testing"

	"golang.org/x/sys/windows"
)

func TestIsWinstaUnavailable(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"wrapped access denied", fmt.Errorf("CreateWindowStationW: %w", windows.ERROR_ACCESS_DENIED), true},
		{"wrapped privilege not held", fmt.Errorf("CreateWindowStationW: %w", windows.ERROR_PRIVILEGE_NOT_HELD), true},
		{"wrapped invalid parameter", fmt.Errorf("CreateDesktopW: %w", windows.ERROR_INVALID_PARAMETER), false},
		{"nil", nil, false},
	}
	for _, tc := range cases {
		if got := isWinstaUnavailable(tc.err); got != tc.want {
			t.Errorf("%s: isWinstaUnavailable(%v)=%v want %v", tc.name, tc.err, got, tc.want)
		}
	}
}
