//go:build windows

package sandbox

import (
	"fmt"

	"golang.org/x/sys/windows"
)

// CurrentUserSID returns the current process token user SID (host user).
// Used to build the Named Pipe DACL (host full access ACE) for sandbox ACP transport.
func CurrentUserSID() (string, error) {
	tok := windows.GetCurrentProcessToken()
	user, err := tok.GetTokenUser()
	if err != nil || user == nil || user.User.Sid == nil {
		return "", fmt.Errorf("sandbox current user SID: %w", err)
	}
	return user.User.Sid.String(), nil
}
