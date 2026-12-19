//go:build !windows

package transport

import (
	"errors"
	"os"
)

func benignKillError(err error) bool {
	return errors.Is(err, os.ErrProcessDone)
}
