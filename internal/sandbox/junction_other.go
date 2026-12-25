//go:build !windows

package sandbox

import (
	"errors"
	"os"
)

func ensureDirJunction(link, target string) error {
	if _, err := os.Stat(target); err != nil {
		return errors.New("sandbox junction: target directory unavailable")
	}
	if _, err := os.Lstat(link); err == nil {
		realLink, lerr := ResolveHostRealPath(link)
		realTarget, terr := ResolveHostRealPath(target)
		if lerr == nil && terr == nil && sameResolvedPath(realLink, realTarget) {
			return nil
		}
		return errors.New("sandbox junction: existing link points elsewhere")
	}
	if err := os.MkdirAll(linkParent(link), 0o700); err != nil {
		return err
	}
	return os.Symlink(target, link)
}

func linkParent(p string) string {
	for i := len(p) - 1; i >= 0; i-- {
		if p[i] == '/' || p[i] == '\\' {
			return p[:i]
		}
	}
	return "."
}

func removeDirJunction(link string) error {
	if err := os.Remove(link); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}
