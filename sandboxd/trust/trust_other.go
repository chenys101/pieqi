//go:build !windows

package trust

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"strings"
)

type verifierPlatform struct{}

func (v *ExecVerifier) verifyPlatform(clean string, allowed map[string]struct{}) (TrustedExec, error) {
	if err := checkNoReparseOther(clean); err != nil {
		return TrustedExec{}, err
	}
	fi, err := os.Lstat(clean)
	if err != nil {
		return TrustedExec{}, &TrustError{Code: CodeReadFailed, Reason: "cannot stat executable"}
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return TrustedExec{}, &TrustError{Code: CodeReparseRejected, Reason: "executable is a symbolic link"}
	}
	if fi.IsDir() {
		return TrustedExec{}, &TrustError{Code: CodePathInvalid, Reason: "path is a directory"}
	}
	f, err := os.Open(clean)
	if err != nil {
		return TrustedExec{}, &TrustError{Code: CodeReadFailed, Reason: "cannot open executable"}
	}
	defer f.Close()
	hasher := sha256.New()
	if _, err := io.Copy(hasher, f); err != nil {
		return TrustedExec{}, &TrustError{Code: CodeReadFailed, Reason: "cannot read executable content"}
	}
	sum := strings.ToUpper(hex.EncodeToString(hasher.Sum(nil)))
	if _, ok := allowed[sum]; !ok {
		return TrustedExec{}, &TrustError{Code: CodeHashMismatch, Reason: "executable hash is not in allowlist"}
	}
	dir := filepath.Dir(clean)
	if v.securityCheck != nil {
		if err := v.securityCheck(clean, dir); err != nil {
			return TrustedExec{}, err
		}
	}
	return TrustedExec{Path: clean, SHA256: sum}, nil
}

// CheckPathNoReparse rejects the path or any ancestor that is a symbolic link.
func CheckPathNoReparse(path string) error { return checkNoReparseOther(path) }

func checkNoReparseOther(path string) error {
	cur := filepath.Clean(path)
	for {
		fi, err := os.Lstat(cur)
		if err != nil {
			return &TrustError{Code: CodeReadFailed, Reason: "path is missing or inaccessible"}
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			return &TrustError{Code: CodeReparseRejected, Reason: "symlink in path chain is not allowed"}
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	return nil
}
