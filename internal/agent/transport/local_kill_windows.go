//go:build windows

package transport

import (
	"errors"
	"os"
	"syscall"
)

// benignKillError treats Kill errors caused by an already-exited process as
// success: os.ErrProcessDone plus Windows ERROR_ACCESS_DENIED from
// TerminateProcess racing with concurrent Wait/Close.
func benignKillError(err error) bool {
	return errors.Is(err, os.ErrProcessDone) || errors.Is(err, syscall.ERROR_ACCESS_DENIED)
}
