package trust

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func sha256FileHex(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read temp file: %v", err)
	}
	sum := sha256.Sum256(b)
	return strings.ToUpper(hex.EncodeToString(sum[:]))
}

func TestVerifyTrustedExecutable_PathFormsRejected(t *testing.T) {
	cases := []string{
		"",
		"   ",
		"relative/srt-win-LEAK.exe",
		"relative\\srt-win-LEAK.exe",
		".\\srt-win-LEAK.exe",
		"\\\\server\\share\\srt-win-LEAK.exe",
		"//server/share/srt-win-LEAK.exe",
		"\\\\?\\C:\\secret-LEAK\\srt-win.exe",
		"\\\\.\\PhysicalDrive0",
		"\\Device\\HarddiskVolume1\\srt-win-LEAK.exe",
	}
	if runtime.GOOS == "windows" {
		cases = append(cases,
			`\srt-win-LEAK.exe`,
			`C:relative-LEAK.exe`,
			`C:\dir\srt-win.exe:ads-LEAK`,
		)
	} else {
		cases = append(cases, "/dev/srt-win-LEAK")
	}
	for _, p := range cases {
		t.Run(p, func(t *testing.T) {
			_, err := VerifyTrustedExecutable(p, []string{strings.Repeat("A", 64)})
			if err == nil {
				t.Fatalf("path %q accepted, want path invalid", p)
			}
			if got := ErrorCode(err); got != CodePathInvalid {
				t.Fatalf("code=%q want %q (err=%v)", got, CodePathInvalid, err)
			}
			if p != "" && strings.Contains(err.Error(), p) {
				t.Fatalf("error leaked path plaintext: %q", err.Error())
			}
			if strings.Contains(err.Error(), "LEAK") {
				t.Fatalf("error leaked path marker: %q", err.Error())
			}
		})
	}
}

func TestVerifyTrustedExecutable_HashAllowlistAndMismatch(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "srt-win-test.exe")
	if err := os.WriteFile(exe, []byte("trusted-test-binary"), 0o700); err != nil {
		t.Fatal(err)
	}
	sum := sha256FileHex(t, exe)
	v := &ExecVerifier{
		AllowedSHA256: []string{strings.ToLower(sum)},
		// Isolate hash/path logic from OS owner/DACL checks (covered by
		// platform-specific tests).
		securityCheck: func(string, string) error { return nil },
	}
	got, err := v.Verify(exe)
	if err != nil {
		t.Fatalf("allowed hash verify failed: %v", err)
	}
	if !strings.EqualFold(got.SHA256, sum) {
		t.Fatalf("sha256=%q want %q", got.SHA256, sum)
	}

	wrong := strings.Repeat("0", 64)
	bad := &ExecVerifier{
		AllowedSHA256: []string{wrong},
		securityCheck: func(string, string) error { return nil },
	}
	_, err = bad.Verify(exe)
	if err == nil || ErrorCode(err) != CodeHashMismatch {
		t.Fatalf("wrong hash: err=%v code=%q want %q", err, ErrorCode(err), CodeHashMismatch)
	}
	if strings.Contains(err.Error(), exe) || strings.Contains(err.Error(), dir) {
		t.Fatalf("hash mismatch error leaked path: %q", err.Error())
	}

	empty := &ExecVerifier{AllowedSHA256: []string{}, securityCheck: func(string, string) error { return nil }}
	if _, err := empty.Verify(exe); err == nil || ErrorCode(err) != CodeHashMismatch {
		t.Fatalf("empty allowlist must fail closed: err=%v code=%q", err, ErrorCode(err))
	}
}

func TestVerifyTrustedExecutable_MissingAndDirectoryRejected(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "missing-LEAK.exe")
	_, err := VerifyTrustedExecutable(missing, []string{strings.Repeat("A", 64)})
	if err == nil {
		t.Fatal("missing file accepted")
	}
	if code := ErrorCode(err); code != CodeReadFailed {
		t.Fatalf("missing file code=%q want %q (err=%v)", code, CodeReadFailed, err)
	}
	if strings.Contains(err.Error(), missing) || strings.Contains(err.Error(), "missing-LEAK") {
		t.Fatalf("missing error leaked path: %q", err.Error())
	}

	_, err = VerifyTrustedExecutable(dir, []string{strings.Repeat("A", 64)})
	if err == nil {
		t.Fatal("directory accepted as executable")
	}
	if code := ErrorCode(err); code != CodePathInvalid {
		t.Fatalf("directory code=%q want %q (err=%v)", code, CodePathInvalid, err)
	}
	if strings.Contains(err.Error(), dir) {
		t.Fatalf("directory error leaked path: %q", err.Error())
	}
}

func TestVerifyTrustedExecutable_SecurityCheckFailurePropagates(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "srt-win-test.exe")
	if err := os.WriteFile(exe, []byte("trusted-test-binary"), 0o700); err != nil {
		t.Fatal(err)
	}
	sum := sha256FileHex(t, exe)
	v := &ExecVerifier{
		AllowedSHA256: []string{sum},
		securityCheck: func(string, string) error {
			return &TrustError{Code: CodeACLInsecure, Reason: "injected acl failure"}
		},
	}
	_, err := v.Verify(exe)
	if err == nil || ErrorCode(err) != CodeACLInsecure {
		t.Fatalf("injected security failure: err=%v code=%q want %q", err, ErrorCode(err), CodeACLInsecure)
	}
	if strings.Contains(err.Error(), exe) {
		t.Fatalf("security error leaked path: %q", err.Error())
	}
}
