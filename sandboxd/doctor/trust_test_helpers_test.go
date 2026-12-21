package doctor

import (
	"sync"

	"github.com/chenys101/pieqi/sandboxd/trust"
)

// fakeTrustVerifier is a test double for RealProbeConfig.TrustVerifier.
type fakeTrustVerifier struct {
	mu    sync.Mutex
	calls int
	err   error
}

func (f *fakeTrustVerifier) Verify(path string) (trust.TrustedExec, error) {
	f.mu.Lock()
	f.calls++
	err := f.err
	f.mu.Unlock()
	if err != nil {
		return trust.TrustedExec{}, err
	}
	return trust.TrustedExec{Path: path, SHA256: "fake"}, nil
}

func (f *fakeTrustVerifier) Calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}
