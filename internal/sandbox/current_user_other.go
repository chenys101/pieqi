//go:build !windows

package sandbox

import "errors"

// CurrentUserSID is only available on Windows.
func CurrentUserSID() (string, error) {
	return "", errors.New("sandbox current user SID: windows only")
}
