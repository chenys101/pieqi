// Package trust implements fail-closed executable trust verification for
// srt-win.exe (and, by policy, only the configured executable): local fixed
// path validation, ancestor reparse-point rejection, handle-based final path
// and file identity checks, SHA-256 allowlist matching, and owner/DACL
// validation. Error text never includes path or SID plaintext.
package trust

import (
	"errors"
	"path/filepath"
	"runtime"
	"strings"
)

// Trust failure reason codes (stable, sanitized).
const (
	CodePathInvalid        = "srt_win_path_invalid"
	CodeReparseRejected    = "srt_win_reparse_rejected"
	CodeHandlePathMismatch = "srt_win_handle_path_mismatch"
	CodeHashMismatch       = "srt_win_hash_mismatch"
	CodeACLInsecure        = "srt_win_acl_insecure"
	CodeOwnerUntrusted     = "srt_win_owner_untrusted"
	CodeReadFailed         = "srt_win_read_failed"
)

// DefaultSrtWinSHA256 is the minimal release-manifest placeholder allowlist.
//
// TODO(release-manifest): replace this in-memory list with the signed release
// manifest shipped by the trusted installer/release pipeline. Do not load the
// allowlist from a non-admin-writable location at runtime.
var DefaultSrtWinSHA256 = []string{
	// 2026-12-21 measured on the local build machine:
	// C:\ProgramData\pqsrt\srt-win.exe
	"3A24B3694322CDAD449844786B2D35576EBD17370AB3E09E27652CAB74C850DD",
}

// TrustedExec is the verified identity of an executable. Path is intentionally
// excluded from JSON/log serialization.
type TrustedExec struct {
	Path         string `json:"-"`
	SHA256       string `json:"sha256"`
	VolumeSerial uint64 `json:"volume_serial,omitempty"`
	FileID       uint64 `json:"file_id,omitempty"`
}

// TrustError carries a stable reason code and a sanitized human-readable
// reason. It never embeds a path or SID plaintext.
type TrustError struct {
	Code   string
	Reason string
}

func (e *TrustError) Error() string {
	if e == nil {
		return "trust verification failed"
	}
	if e.Reason == "" {
		return e.Code
	}
	return e.Code + ": " + e.Reason
}

// ErrorCode returns the structured trust failure code, or "" for non-trust
// errors.
func ErrorCode(err error) string {
	var te *TrustError
	if errors.As(err, &te) {
		return te.Code
	}
	return ""
}

// Verifier verifies an executable before first execution.
type Verifier interface {
	Verify(path string) (TrustedExec, error)
}

// VerifierFunc adapts a function to Verifier (useful for tests/fakes).
type VerifierFunc func(path string) (TrustedExec, error)

func (f VerifierFunc) Verify(path string) (TrustedExec, error) { return f(path) }

// ExecVerifier verifies an executable and returns its trusted identity.
type ExecVerifier struct {
	AllowedSHA256 []string

	// securityCheck overrides the platform owner/DACL verification when set.
	// Tests use it to isolate hash/path logic and to exercise the failure
	// branch without mutating real ACLs.
	securityCheck func(filePath, dirPath string) error

	platform verifierPlatform
}

// NewVerifier returns a verifier with the given SHA-256 allowlist.
func NewVerifier(allowlist []string) *ExecVerifier {
	return &ExecVerifier{AllowedSHA256: append([]string(nil), allowlist...)}
}

// VerifyTrustedExecutable verifies path against allowlist using the platform
// trust checks (fail-closed).
func VerifyTrustedExecutable(path string, allowlist []string) (TrustedExec, error) {
	return (&ExecVerifier{AllowedSHA256: allowlist}).Verify(path)
}

// VerifyWindowsSrtWinTrust verifies an srt-win executable against the built-in
// release-manifest placeholder allowlist.
func VerifyWindowsSrtWinTrust(path string) (TrustedExec, error) {
	return (&ExecVerifier{AllowedSHA256: DefaultSrtWinSHA256}).Verify(path)
}

// Verify performs the common path validation, builds the normalized allowlist
// and delegates the platform-specific inspection.
func (v *ExecVerifier) Verify(path string) (TrustedExec, error) {
	clean, err := validateTrustPath(path)
	if err != nil {
		return TrustedExec{}, err
	}
	allow := v.AllowedSHA256
	if allow == nil {
		allow = DefaultSrtWinSHA256
	}
	allowed := make(map[string]struct{}, len(allow))
	for _, h := range allow {
		h = strings.ToUpper(strings.TrimSpace(h))
		if len(h) == 64 {
			allowed[h] = struct{}{}
		}
	}
	return v.verifyPlatform(clean, allowed)
}

// ValidateTrustPath accepts only local absolute fixed paths and rejects empty,
// relative, UNC, device/extended-length and alternate-data-stream forms. It
// returns the cleaned path. Errors are sanitized (no path plaintext).
func ValidateTrustPath(path string) (string, error) {
	return validateTrustPath(path)
}

// validateTrustPath accepts only local absolute fixed paths and rejects empty,
// relative, UNC, device/extended-length and alternate-data-stream forms.
func validateTrustPath(path string) (string, error) {
	raw := strings.TrimSpace(path)
	if raw == "" {
		return "", &TrustError{Code: CodePathInvalid, Reason: "path is empty"}
	}
	if strings.ContainsRune(raw, 0) {
		return "", &TrustError{Code: CodePathInvalid, Reason: "path contains NUL"}
	}
	// Reject UNC, device (\\.\) and extended-length (\\?\) prefixes.
	if strings.HasPrefix(raw, `\\`) || strings.HasPrefix(raw, `//`) {
		return "", &TrustError{Code: CodePathInvalid, Reason: "UNC or device path is not allowed"}
	}
	lowerRaw := strings.ToLower(raw)
	if strings.HasPrefix(lowerRaw, `\device\`) || strings.HasPrefix(lowerRaw, `\\.\`) ||
		strings.HasPrefix(lowerRaw, `\\?\`) {
		return "", &TrustError{Code: CodePathInvalid, Reason: "device path is not allowed"}
	}
	if runtime.GOOS == "windows" {
		vol := filepath.VolumeName(raw)
		if len(vol) != 2 || vol[1] != ':' || !isASCIILetter(vol[0]) {
			return "", &TrustError{Code: CodePathInvalid, Reason: "path must be on a local fixed drive"}
		}
		rest := raw[2:]
		if len(rest) == 0 || (rest[0] != '\\' && rest[0] != '/') {
			return "", &TrustError{Code: CodePathInvalid, Reason: "path must be absolute"}
		}
		if strings.Contains(rest, ":") {
			return "", &TrustError{Code: CodePathInvalid, Reason: "alternate data stream path is not allowed"}
		}
		if !filepath.IsAbs(raw) {
			return "", &TrustError{Code: CodePathInvalid, Reason: "path must be absolute"}
		}
		return filepath.Clean(raw), nil
	}
	if strings.HasPrefix(raw, `\`) {
		return "", &TrustError{Code: CodePathInvalid, Reason: "path must be absolute"}
	}
	if !filepath.IsAbs(raw) {
		return "", &TrustError{Code: CodePathInvalid, Reason: "path must be absolute"}
	}
	slashed := strings.ToLower(filepath.ToSlash(raw))
	if strings.HasPrefix(slashed, "/dev/") || strings.HasPrefix(slashed, "/proc/") {
		return "", &TrustError{Code: CodePathInvalid, Reason: "device path is not allowed"}
	}
	return filepath.Clean(raw), nil
}

func isASCIILetter(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}
