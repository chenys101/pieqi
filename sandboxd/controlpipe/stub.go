//go:build !windows

package controlpipe

import "time"

func platformServerIdentity() (PeerIdentity, error) {
	return PeerIdentity{}, ErrUnsupported
}

func platformInspectPeer(pid uint32) (PeerIdentity, error) {
	return PeerIdentity{}, ErrUnsupported
}

func resolveSandboxAccounts(accounts []string) ([]string, error) {
	return nil, ErrUnsupported
}

func newPlatformListener(cfg Config) (platformListener, error) {
	return nil, ErrUnsupported
}

// Dial is unavailable on non-Windows builds.
func Dial(pipeName string, timeout time.Duration) (Stream, error) {
	return nil, ErrUnsupported
}

func platformCurrentSessionID() (uint32, error) {
	return 0, ErrUnsupported
}
