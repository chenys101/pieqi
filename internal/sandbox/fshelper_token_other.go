//go:build !windows

package sandbox

import "os/exec"

func newRestrictedTokenPlatform(string, int) (*restrictedTokenPlatform, error) {
	return nil, ErrRestrictedTokenUnsupported
}

type restrictedTokenPlatform struct{}

func (p *restrictedTokenPlatform) valid() bool  { return false }
func (p *restrictedTokenPlatform) close() error { return nil }

func applyFsHelperToken(_ *exec.Cmd, tok *RestrictedAttemptToken) error {
	if tok == nil {
		return nil
	}
	return ErrRestrictedTokenUnsupported
}
