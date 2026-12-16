package installer

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chenys101/pieqi/sandboxd/version"
)

func TestVerifyBundleValidAndTamperFailClosed(t *testing.T) {
	ctx := context.Background()
	policy := defaultSigningPolicy()
	dir := writeBundle(t, "", version.Version, version.ContractVersion(), testPublisher, map[string][]byte{
		"sandboxd.exe": []byte("binary-v1"),
		"lib/data.txt": []byte("data-v1"),
	})
	v := &FakeAuthenticodeVerifier{Info: validSignatureInfo()}
	vb, err := VerifyBundle(ctx, dir, v, policy)
	if err != nil {
		t.Fatalf("VerifyBundle valid: %v", err)
	}
	if string(vb.Files["sandboxd.exe"]) != "binary-v1" || string(vb.Files["lib/data.txt"]) != "data-v1" {
		t.Fatalf("verified files mismatch: %+v", vb.Files)
	}
	if len(v.Calls()) != 1 || !strings.HasSuffix(v.Calls()[0], "sandboxd.exe") {
		t.Fatalf("verifier calls = %v", v.Calls())
	}

	// Tampered payload hash.
	tampered := writeBundle(t, "", version.Version, version.ContractVersion(), testPublisher, nil)
	if err := os.WriteFile(filepath.Join(tampered, "sandboxd.exe"), []byte("tampered-binary"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyBundle(ctx, tampered, &FakeAuthenticodeVerifier{Info: validSignatureInfo()}, policy); !errors.Is(err, ErrHashMismatch) || CodeOf(err) != "hash_mismatch" {
		t.Fatalf("tampered bundle err = %v (code=%q)", err, CodeOf(err))
	}

	// Missing payload file.
	missing := writeBundle(t, "", version.Version, version.ContractVersion(), testPublisher, nil)
	if err := os.Remove(filepath.Join(missing, "sandboxd.exe")); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyBundle(ctx, missing, &FakeAuthenticodeVerifier{Info: validSignatureInfo()}, policy); !errors.Is(err, ErrHashMismatch) {
		t.Fatalf("missing payload err = %v", err)
	}
}

func TestVerifyBundleManifestAndSignatureFailures(t *testing.T) {
	ctx := context.Background()
	policy := defaultSigningPolicy()

	t.Run("missing manifest", func(t *testing.T) {
		if _, err := VerifyBundle(ctx, t.TempDir(), &FakeAuthenticodeVerifier{Info: validSignatureInfo()}, policy); !errors.Is(err, ErrBundleInvalid) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("bad json", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, manifestFileName), []byte("{bad"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := VerifyBundle(ctx, dir, &FakeAuthenticodeVerifier{Info: validSignatureInfo()}, policy); !errors.Is(err, ErrBundleInvalid) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("invalid manifest fields", func(t *testing.T) {
		base := Manifest{SchemaVersion: 1, Version: version.Version, ContractVersion: version.ContractVersion(), Publisher: testPublisher, EntryPoint: "sandboxd.exe",
			Files: []ManifestFile{{Path: "sandboxd.exe", Size: 1, SHA256: strings.Repeat("a", 64)}}}
		cases := map[string]func(*Manifest){
			"schema":         func(m *Manifest) { m.SchemaVersion = 2 },
			"version":        func(m *Manifest) { m.Version = "not-semver" },
			"contract":       func(m *Manifest) { m.ContractVersion = 0 },
			"publisher":      func(m *Manifest) { m.Publisher = "" },
			"entry missing":  func(m *Manifest) { m.EntryPoint = "missing.exe" },
			"empty files":    func(m *Manifest) { m.Files = nil },
			"traversal":      func(m *Manifest) { m.Files[0].Path = "../evil.exe"; m.EntryPoint = "../evil.exe" },
			"absolute path":  func(m *Manifest) { m.Files[0].Path = "/abs.exe"; m.EntryPoint = "/abs.exe" },
			"backslash path": func(m *Manifest) { m.Files[0].Path = `a\b.exe`; m.EntryPoint = `a\b.exe` },
			"duplicate": func(m *Manifest) {
				m.Files = append(m.Files, m.Files[0])
			},
			"bad sha": func(m *Manifest) { m.Files[0].SHA256 = "zz" },
		}
		for name, mutate := range cases {
			t.Run(name, func(t *testing.T) {
				m := base
				m.Files = append([]ManifestFile(nil), base.Files...)
				mutate(&m)
				dir := t.TempDir()
				data, _ := json.Marshal(m)
				if err := os.WriteFile(filepath.Join(dir, manifestFileName), data, 0o600); err != nil {
					t.Fatal(err)
				}
				if _, err := VerifyBundle(ctx, dir, &FakeAuthenticodeVerifier{Info: validSignatureInfo()}, policy); !errors.Is(err, ErrBundleInvalid) {
					t.Fatalf("err = %v, want ErrBundleInvalid", err)
				}
			})
		}
	})
	t.Run("missing signature", func(t *testing.T) {
		dir := writeBundle(t, "", version.Version, version.ContractVersion(), testPublisher, nil)
		info := validSignatureInfo()
		info.Signed = false
		if _, err := VerifyBundle(ctx, dir, &FakeAuthenticodeVerifier{Info: info}, policy); !errors.Is(err, ErrNoSignature) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("manifest publisher mismatch", func(t *testing.T) {
		dir := writeBundle(t, "", version.Version, version.ContractVersion(), testPublisher, nil)
		info := validSignatureInfo()
		info.Publisher = "CN=Other"
		if _, err := VerifyBundle(ctx, dir, &FakeAuthenticodeVerifier{Info: info}, policy); !errors.Is(err, ErrPublisherMismatch) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("manifest publisher not pinned", func(t *testing.T) {
		dir := writeBundle(t, "", version.Version, version.ContractVersion(), "CN=Unknown", nil)
		if _, err := VerifyBundle(ctx, dir, &FakeAuthenticodeVerifier{Info: validSignatureInfo()}, policy); !errors.Is(err, ErrPublisherMismatch) {
			t.Fatalf("err = %v", err)
		}
	})
}
