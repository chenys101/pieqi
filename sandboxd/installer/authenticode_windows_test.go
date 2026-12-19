//go:build windows

package installer

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unsafe"
)

func TestRealAuthenticodeVerifierRejectsInvalidInputs(t *testing.T) {
	ctx := context.Background()
	real := RealAuthenticodeVerifier{}
	dir := t.TempDir()
	missing := filepath.Join(dir, "does-not-exist.exe")
	for _, tc := range []struct {
		name string
		path string
	}{
		{name: "empty path", path: ""},
		{name: "missing file", path: missing},
		{name: "directory", path: dir},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := real.Verify(ctx, tc.path)
			if !errors.Is(err, ErrInvalidSignature) {
				t.Fatalf("err = %v, want ErrInvalidSignature", err)
			}
			if got := CodeOf(err); got != "invalid_signature" {
				t.Fatalf("code = %q, want invalid_signature", got)
			}
			if strings.Contains(err.Error(), dir) {
				t.Fatalf("error leaks full temp path: %v", err)
			}
		})
	}
}

func TestRealAuthenticodeVerifierCanceledContext(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "unsigned.exe")
	if err := os.WriteFile(p, []byte("MZ"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := (RealAuthenticodeVerifier{}).Verify(ctx, p); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled ctx err = %v, want context.Canceled", err)
	}
}

func TestRealAuthenticodeVerifierUnsignedAndMalformedFiles(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	real := RealAuthenticodeVerifier{}
	dir := t.TempDir()

	// Minimal plausible PE header truncated right after the COFF header.
	truncatedPE := make([]byte, 0x44)
	copy(truncatedPE[0:], []byte("MZ"))
	truncatedPE[0x3c] = 0x40
	copy(truncatedPE[0x40:], []byte("PE\x00\x00"))

	cases := []struct {
		name string
		data []byte
	}{
		{name: "not pe text", data: []byte("definitely not a PE file")},
		{name: "mz stub", data: []byte("MZ this is not a valid PE")},
		{name: "truncated pe", data: truncatedPE},
		{name: "empty file", data: []byte{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(dir, strings.ReplaceAll(tc.name, " ", "_")+".exe")
			if err := os.WriteFile(p, tc.data, 0o600); err != nil {
				t.Fatalf("write temp file: %v", err)
			}
			info, err := real.Verify(ctx, p)
			if err == nil {
				if info.Signed && strings.EqualFold(info.Status, "Valid") {
					t.Fatalf("unsigned/malformed file reported valid: %+v", info)
				}
				policy := SigningPolicy{PinnedPublishers: []string{"CN=Anything"}}
				_, verr := VerifySignature(ctx, real, p, policy)
				if verr == nil {
					t.Fatalf("VerifySignature accepted unsigned/malformed file")
				}
				if !errors.Is(verr, ErrNoSignature) && !errors.Is(verr, ErrInvalidSignature) {
					t.Fatalf("VerifySignature err = %v, want no_signature/invalid_signature", verr)
				}
			} else if !errors.Is(err, ErrInvalidSignature) && !errors.Is(err, ErrNoSignature) {
				t.Fatalf("verify err = %v, want fail-closed invalid/unsigned", err)
			}
		})
	}
}

func TestRealAuthenticodeVerifierSignedPE(t *testing.T) {
	// Probe read-only for a PE with an embedded Authenticode signature.
	// C:\Windows\System32\notepad.exe on current Windows is catalog-signed
	// only (no embedded signature) and is expected to report unsigned/fail-closed.
	candidates := []string{`C:\Windows\System32\notepad.exe`}
	for _, name := range []string{"node", "git"} {
		if p, err := exec.LookPath(name); err == nil {
			candidates = append(candidates, p)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	real := RealAuthenticodeVerifier{}
	var (
		path string
		info SignatureInfo
	)
	for _, cand := range candidates {
		if st, err := os.Stat(cand); err != nil || !st.Mode().IsRegular() {
			continue
		}
		got, err := real.Verify(ctx, cand)
		if err != nil || !got.Signed {
			continue
		}
		path, info = cand, got
		break
	}
	if path == "" {
		t.Skip("no embedded-signed PE available for read-only verification")
	}
	t.Logf("verified embedded-signed PE %s status=%s publisher=%s thumb=%s chain=%v revChecked=%v", filepath.Base(path), info.Status, info.Publisher, info.Thumbprint, info.ChainTrusted, info.RevocationChecked)
	if info.Status != "Valid" {
		// Offline cache-only revocation may legitimately fail closed.
		t.Logf("signed PE %s status=%s detail=%s", path, info.Status, info.Detail)
	}
	if info.Publisher == "" {
		t.Fatalf("expected signer publisher/subject to be extracted: %+v", info)
	}
	if len(info.Thumbprint) != 40 || strings.ToUpper(info.Thumbprint) != info.Thumbprint {
		t.Fatalf("thumbprint = %q, want 40-char uppercase sha1", info.Thumbprint)
	}
	if info.NotBefore.IsZero() || info.NotAfter.IsZero() {
		t.Fatalf("expected certificate validity window: %+v", info)
	}
	// Wrong publisher pin must be rejected (not used as publisher-match proof).
	policy := SigningPolicy{
		PinnedPublishers: []string{"CN=Definitely Not The System Publisher"},
		Now:              time.Now,
	}
	if _, err := VerifySignature(ctx, real, path, policy); err == nil {
		t.Fatalf("wrong publisher pin accepted for signed PE")
	} else if !errors.Is(err, ErrPublisherMismatch) && !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("wrong publisher err = %v, want publisher_mismatch/invalid_signature", err)
	}
}

func TestClassifyTrustResultMappings(t *testing.T) {
	cases := []struct {
		code       uint32
		status     string
		revoked    bool
		revChecked bool
	}{
		{code: certErrExpired, status: "Expired"},
		{code: certErrUntrustedRoot, status: "UntrustedRoot"},
		{code: certErrChaining, status: "UntrustedChain"},
		{code: certErrRevoked, status: "Revoked", revoked: true, revChecked: true},
		{code: cryptErrRevoked, status: "Revoked", revoked: true, revChecked: true},
		{code: certErrRevocationFailure, status: "RevocationCheckFailed"},
		{code: cryptErrRevocationOffln, status: "RevocationCheckFailed"},
		{code: trustErrBadDigest, status: "HashMismatch"},
		{code: 0x800B0100, status: "Invalid"},
	}
	for _, tc := range cases {
		status, revoked, revChecked, detail := classifyTrustResult(tc.code)
		if status != tc.status || revoked != tc.revoked || revChecked != tc.revChecked {
			t.Fatalf("classify(0x%08X) = %s/%v/%v, want %s/%v/%v", tc.code, status, revoked, revChecked, tc.status, tc.revoked, tc.revChecked)
		}
		if detail == "" {
			t.Fatalf("classify(0x%08X) empty detail", tc.code)
		}
	}
}

func TestFiletimeToTime(t *testing.T) {
	if got := filetimeToTime(fileTime{}); !got.IsZero() {
		t.Fatalf("zero filetime = %v", got)
	}
	// 116444736000000000 ticks = 1970-01-01T00:00:00Z
	epoch := uint64(116444736000000000)
	got := filetimeToTime(fileTime{low: uint32(epoch), high: uint32(epoch >> 32)})
	if !got.Equal(time.Unix(0, 0).UTC()) {
		t.Fatalf("unix epoch filetime = %v", got)
	}
	plus := epoch + 10000000*61
	got = filetimeToTime(fileTime{low: uint32(plus), high: uint32(plus >> 32)})
	if !got.Equal(time.Unix(61, 0).UTC()) {
		t.Fatalf("epoch+61s filetime = %v", got)
	}
}

func TestWindowsNativeStructLayout(t *testing.T) {
	if unsafe.Sizeof(uintptr(0)) == 8 {
		if unsafe.Sizeof(winTrustData{}) != 88 {
			t.Fatalf("winTrustData size = %d, want 88", unsafe.Sizeof(winTrustData{}))
		}
		if unsafe.Sizeof(winTrustFileInfo{}) != 32 {
			t.Fatalf("winTrustFileInfo size = %d, want 32", unsafe.Sizeof(winTrustFileInfo{}))
		}
		if unsafe.Offsetof(cryptProviderCert{}.pCert) != 8 {
			t.Fatalf("cryptProviderCert.pCert offset = %d, want 8", unsafe.Offsetof(cryptProviderCert{}.pCert))
		}
		if unsafe.Offsetof(certContext{}.pCertInfo) != 24 {
			t.Fatalf("certContext.pCertInfo offset = %d, want 24", unsafe.Offsetof(certContext{}.pCertInfo))
		}
		if unsafe.Offsetof(certInfo{}.notBefore) != 64 || unsafe.Offsetof(certInfo{}.notAfter) != 72 || unsafe.Offsetof(certInfo{}.subject) != 80 {
			t.Fatalf("certInfo offsets notBefore=%d notAfter=%d subject=%d, want 64/72/80",
				unsafe.Offsetof(certInfo{}.notBefore), unsafe.Offsetof(certInfo{}.notAfter), unsafe.Offsetof(certInfo{}.subject))
		}
	}
}
