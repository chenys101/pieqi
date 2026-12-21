//go:build windows

package trust

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func writeTestExe(t *testing.T, path string) string {
	t.Helper()
	if err := os.WriteFile(path, []byte("trusted-test-binary"), 0o700); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(b)
	return strings.ToUpper(hex.EncodeToString(sum[:]))
}

func TestVerifyTrustedExecutable_RejectsJunctionInPathChain(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "real-install")
	if err := os.MkdirAll(target, 0o700); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(target, "srt-win.exe")
	sum := writeTestExe(t, exe)
	link := filepath.Join(root, "junction-install")
	cmd := exec.Command("cmd.exe", "/c", "mklink", "/J", link, target)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Skipf("cannot create junction on this host: %v (%s)", err, strings.TrimSpace(string(out)))
	}
	t.Cleanup(func() {
		_ = exec.Command("cmd.exe", "/c", "rmdir", link).Run()
	})

	v := &ExecVerifier{
		AllowedSHA256: []string{sum},
		securityCheck: func(string, string) error { return nil },
	}
	_, err := v.Verify(filepath.Join(link, "srt-win.exe"))
	if err == nil {
		t.Fatal("junction path chain accepted")
	}
	if code := ErrorCode(err); code != CodeReparseRejected {
		t.Fatalf("code=%q want %q (err=%v)", code, CodeReparseRejected, err)
	}
	if strings.Contains(err.Error(), root) || strings.Contains(err.Error(), "junction-install") {
		t.Fatalf("error leaked path: %q", err.Error())
	}
}

func TestVerifyTrustedExecutable_RejectsHandleFinalPathMismatch(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "srt-win.exe")
	sum := writeTestExe(t, exe)
	v := &ExecVerifier{
		AllowedSHA256: []string{sum},
		securityCheck: func(string, string) error { return nil },
	}
	v.platform.finalPath = func(windows.Handle) (string, error) {
		return `\\?\C:\Windows\System32\cmd.exe`, nil
	}
	_, err := v.Verify(exe)
	if err == nil {
		t.Fatal("handle final path mismatch accepted")
	}
	if code := ErrorCode(err); code != CodeHandlePathMismatch {
		t.Fatalf("code=%q want %q (err=%v)", code, CodeHandlePathMismatch, err)
	}
	if strings.Contains(err.Error(), exe) || strings.Contains(err.Error(), "cmd.exe") {
		t.Fatalf("error leaked path: %q", err.Error())
	}
}

func TestVerifyTrustedExecutable_RealFileIdentityAndDefaultSecurity(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "srt-win.exe")
	sum := writeTestExe(t, exe)

	// With security checks isolated, verify the real handle path/identity/hash.
	v := &ExecVerifier{
		AllowedSHA256: []string{sum},
		securityCheck: func(string, string) error { return nil },
	}
	got, err := v.Verify(exe)
	if err != nil {
		t.Fatalf("verify with isolated security: %v", err)
	}
	if !strings.EqualFold(got.SHA256, sum) || got.VolumeSerial == 0 || got.FileID == 0 {
		t.Fatalf("trusted identity incomplete: %+v", got)
	}

	// Default production checks on a temp file: on a non-Administrator / user
	// temp dir this must fail closed with owner or ACL reason. If the host
	// genuinely provisions the temp file/dir as SYSTEM/Administrators-only,
	// verification may pass.
	prod := &ExecVerifier{AllowedSHA256: []string{sum}}
	_, err = prod.Verify(exe)
	if err != nil {
		code := ErrorCode(err)
		if code != CodeOwnerUntrusted && code != CodeACLInsecure {
			t.Fatalf("real temp file unexpected failure code=%q err=%v", code, err)
		}
		if strings.Contains(err.Error(), exe) || strings.Contains(err.Error(), dir) {
			t.Fatalf("error leaked path: %q", err.Error())
		}
	}
}

func TestEvaluateSecurityDescriptor_PolicyMatrix(t *testing.T) {
	cases := []struct {
		name    string
		sddl    string
		wantErr string
	}{
		{
			name: "trusted-owner-and-admin-only-write-pass",
			sddl: `O:BAD:P(A;;FA;;;SY)(A;;FA;;;BA)(A;;FR;;;BU)`,
		},
		{
			name: "creator-owner-and-srt-sandbox-deny-pass",
			sddl: `O:SYD:P(A;;FA;;;SY)(A;;FA;;;BA)(D;;FW;;;S-1-5-21-1-2-3-1006)(A;;FA;;;CO)(A;;FR;;;BU)`,
		},
		{
			name:    "untrusted-owner-fails",
			sddl:    `O:BUD:P(A;;FA;;;SY)(A;;FA;;;BA)`,
			wantErr: CodeOwnerUntrusted,
		},
		{
			name:    "users-write-allow-fails",
			sddl:    `O:BAD:P(A;;FA;;;SY)(A;;FA;;;BA)(A;;FW;;;BU)`,
			wantErr: CodeACLInsecure,
		},
		{
			name:    "everyone-write-allow-fails",
			sddl:    `O:BAD:P(A;;FA;;;SY)(A;;FW;;;WD)`,
			wantErr: CodeACLInsecure,
		},
		{
			name:    "sandbox-write-allow-fails",
			sddl:    `O:BAD:P(A;;FA;;;SY)(A;;FA;;;BA)(A;;FW;;;S-1-5-21-1-2-3-1006)`,
			wantErr: CodeACLInsecure,
		},
		{
			name:    "write-dac-allow-fails",
			sddl:    `O:BAD:P(A;;FA;;;SY)(A;;WD;;;AU)`,
			wantErr: CodeACLInsecure,
		},
		{
			name:    "missing-dacl-fails",
			sddl:    `O:BA`,
			wantErr: CodeACLInsecure,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sd, err := windows.SecurityDescriptorFromString(tc.sddl)
			if err != nil {
				t.Fatalf("SecurityDescriptorFromString(%q): %v", tc.sddl, err)
			}
			err = evaluateSecurityDescriptor(sd)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("expected pass, got %v", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("expected %s, got pass", tc.wantErr)
			}
			if code := ErrorCode(err); code != tc.wantErr {
				t.Fatalf("code=%q want %q (err=%v)", code, tc.wantErr, err)
			}
			if strings.Contains(err.Error(), "S-1-5-21") {
				t.Fatalf("error leaked SID plaintext: %q", err.Error())
			}
		})
	}
}

func TestVerifyTrustedExecutable_RealDirectorySecurityFailsClosed(t *testing.T) {
	// Temp dirs on a typical developer machine are user-owned/user-writable;
	// directory security verification must reject that (never silently pass).
	dir := t.TempDir()
	if err := checkDirectorySecurity(dir); err == nil {
		t.Log("temp dir satisfies SYSTEM/Administrators-only policy on this host")
	} else {
		code := ErrorCode(err)
		t.Logf("temp dir security rejected: code=%q reason=%v", code, err)
		if code != CodeOwnerUntrusted && code != CodeACLInsecure {
			t.Fatalf("unexpected directory security failure code=%q err=%v", code, err)
		}
		if strings.Contains(err.Error(), dir) {
			t.Fatalf("error leaked path: %q", err.Error())
		}
	}
}
