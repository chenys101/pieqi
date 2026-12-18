//go:build !windows

package pipe

import "errors"

func newPlatformServer(cfg Config) (*Server, error) {
	return nil, ErrUnsupported
}

func canonicalSID(s string) (string, error) {
	if s == "" {
		return "", errors.New("empty SID")
	}
	return s, nil
}
