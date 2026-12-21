//go:build windows

package sandbox

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chenys101/pieqi/sandboxd/trust"
)

func TestSrtWinResolver_RealReparseInstallPathRejected(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "real-install")
	if err := os.MkdirAll(target, 0o700); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(target, SrtExecutableName)
	if err := os.WriteFile(exe, []byte("trusted-test-binary"), 0o700); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(b)
	hash := strings.ToUpper(hex.EncodeToString(sum[:]))
	link := filepath.Join(root, "junction-install")
	if out, err := exec.Command("cmd.exe", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
		t.Skipf("cannot create junction on this host: %v (%s)", err, strings.TrimSpace(string(out)))
	}
	t.Cleanup(func() { _ = exec.Command("cmd.exe", "/c", "rmdir", link).Run() })

	c := validContract(link)
	c.ExeSHA256 = hash
	r := NewDefaultSrtWinResolver(SrtWinResolverOptions{
		Getenv:        mapGetenv(nil),
		Registry:      &fakeSrtRegistryReader{contract: c, found: true},
		TrustVerifier: trust.NewVerifier([]string{hash}),
	})
	_, err = r.Resolve()
	if err == nil {
		t.Fatal("junction install path accepted")
	}
	if code := ResolverErrorCode(err); code != TrustCodeReparseRejected {
		t.Fatalf("code=%q want %q (err=%v)", code, TrustCodeReparseRejected, err)
	}
	if strings.Contains(err.Error(), link) || strings.Contains(err.Error(), "junction-install") {
		t.Fatalf("error leaked path: %q", err.Error())
	}
}
