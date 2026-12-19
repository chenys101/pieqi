//go:build !windows

package sandbox

import "errors"

// InspectCurrentTokenFacts is Windows-only (native token assertions).
func InspectCurrentTokenFacts() (TokenFacts, error) {
	return TokenFacts{}, errors.New("sandbox: native token facts unsupported on this platform")
}
