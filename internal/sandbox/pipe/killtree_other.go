//go:build !windows

package pipe

import "errors"

func killProcessTree(rootPID int) error {
	return errors.New("pipe: kill process tree is only supported on Windows")
}
