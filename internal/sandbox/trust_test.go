package sandbox

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTrust_RejectsInvalidPathsAndLeaksNothing(t *testing.T) {
	cases := []string{
		"",
		"relative\\srt-win-LEAK.exe",
		"\\\\server\\share\\srt-win-LEAK.exe",
		"//server/share/srt-win-LEAK.exe",
		"\\\\?\\C:\\secret-LEAK\\srt-win.exe",
		"\\\\.\\PhysicalDrive0",
	}
	for _, p := range cases {
		_, err := VerifyTrustedExecutable(p, []string{strings.Repeat("A", 64)})
		if err == nil {
			t.Fatalf("path %q accepted", p)
		}
		if code := TrustErrorCode(err); code != TrustCodePathInvalid {
			t.Fatalf("path %q code=%q want %q (err=%v)", p, code, TrustCodePathInvalid, err)
		}
		if strings.Contains(err.Error(), "LEAK") || (p != "" && strings.Contains(err.Error(), p)) {
			t.Fatalf("error leaked path: %q", err.Error())
		}
	}
}

func TestTrust_MissingFileAndHashMismatchSanitized(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "missing-LEAK.exe")
	_, err := VerifyTrustedExecutable(missing, []string{strings.Repeat("A", 64)})
	if err == nil || TrustErrorCode(err) != TrustCodeReadFailed {
		t.Fatalf("missing file: err=%v code=%q", err, TrustErrorCode(err))
	}
	if strings.Contains(err.Error(), missing) || strings.Contains(err.Error(), "missing-LEAK") {
		t.Fatalf("error leaked path: %q", err.Error())
	}

	exe := filepath.Join(dir, "srt-win.exe")
	if werr := os.WriteFile(exe, []byte("not-the-trusted-binary"), 0o700); werr != nil {
		t.Fatal(werr)
	}
	_, err = VerifyTrustedExecutable(exe, []string{strings.Repeat("0", 64)})
	if err == nil || TrustErrorCode(err) != TrustCodeHashMismatch {
		t.Fatalf("hash mismatch: err=%v code=%q", err, TrustErrorCode(err))
	}
	if strings.Contains(err.Error(), exe) {
		t.Fatalf("error leaked path: %q", err.Error())
	}
}

func TestTrust_DefaultAllowlistShape(t *testing.T) {
	if len(trustedSrtWinSHA256) == 0 {
		t.Fatal("default srt-win allowlist must not be empty")
	}
	for _, h := range trustedSrtWinSHA256 {
		if len(h) != 64 {
			t.Fatalf("allowlist entry length=%d want 64", len(h))
		}
		for _, c := range h {
			if !((c >= '0' && c <= '9') || (c >= 'A' && c <= 'F') || (c >= 'a' && c <= 'f')) {
				t.Fatalf("allowlist entry contains non-hex character")
			}
		}
	}
}
