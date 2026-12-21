//go:build !windows

package sandbox

import (
	"time"

	"github.com/chenys101/pieqi/sandboxd/trust"
)

// DiscoverSandboxSID is only implemented on Windows (srt-win is a Windows tool).
func DiscoverSandboxSID(srtWinPath string, timeout time.Duration) (string, error) {
	return "", &trust.SIDError{Code: trust.CodeSIDDiscoveryFailed, Reason: "only supported on Windows"}
}
