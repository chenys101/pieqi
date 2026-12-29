//go:build windows

package winwinsta

import (
	"errors"
	"fmt"
	"syscall"
	"testing"

	"golang.org/x/sys/windows"
)

func TestIsWinstaFallbackErr(t *testing.T) {
	yes := []error{
		windows.ERROR_ACCESS_DENIED,
		syscall.Errno(5),
		windows.ERROR_PRIVILEGE_NOT_HELD,
		fmt.Errorf("CreateWindowStationW: %w", windows.ERROR_ACCESS_DENIED),
	}
	for _, err := range yes {
		if !isWinstaFallbackErr(err) {
			t.Errorf("isWinstaFallbackErr(%v)=false want true", err)
		}
	}
	no := []error{
		nil,
		errors.New("boom"),
		windows.ERROR_INVALID_NAME,
		syscall.Errno(87),
		syscall.Errno(0),
	}
	for _, err := range no {
		if isWinstaFallbackErr(err) {
			t.Errorf("isWinstaFallbackErr(%v)=true want false", err)
		}
	}
}
