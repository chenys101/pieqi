//go:build !windows

package sandbox

import (
	"os"
	"path/filepath"
)

func detectLink(_ string, fi os.FileInfo) (isJunction, isSymlink bool) {
	if fi != nil && fi.Mode()&os.ModeSymlink != 0 {
		return false, true
	}
	return false, false
}

func resolveExistingRealPath(p string) (string, error) {
	return filepath.EvalSymlinks(p)
}
