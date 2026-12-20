//go:build !windows

package sandbox

import (
	"errors"
	"time"
)

// DiscoverSandboxSID is only implemented on Windows (srt-win is a Windows tool).
func DiscoverSandboxSID(srtWinPath string, timeout time.Duration) (string, error) {
	return "", errors.New("sandbox sid discovery: only supported on Windows")
}
