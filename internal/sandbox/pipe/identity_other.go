//go:build !windows

package pipe

import "errors"

// NewProcessSnapshot is unavailable outside Windows.
func NewProcessSnapshot() (ProcessSnapshot, error) {
	return nil, errors.New("pipe: process snapshot is only supported on Windows")
}
