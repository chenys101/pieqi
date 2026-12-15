//go:build !windows

package agent

import "path/filepath"

func resolveExistingRealPath(p string) (string, error) {
	return filepath.EvalSymlinks(p)
}
