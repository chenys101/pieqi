package installer

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"testing"
	"time"

	"github.com/chenys101/pieqi/sandboxd/lifecycle"
	"github.com/chenys101/pieqi/sandboxd/version"
)

const (
	testUser      = "test-user"
	testPublisher = "CN=Pieqi Sandbox Test"
	testThumb     = "AABBCCDDEEFF00112233445566778899AABBCCDD"
)

var fixedNow = time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)

func validSignatureInfo() SignatureInfo {
	return SignatureInfo{
		Signed:            true,
		Status:            "Valid",
		Publisher:         testPublisher,
		Thumbprint:        testThumb,
		ChainTrusted:      true,
		NotBefore:         fixedNow.Add(-24 * time.Hour),
		NotAfter:          fixedNow.Add(24 * time.Hour),
		RevocationChecked: true,
	}
}

func defaultSigningPolicy() SigningPolicy {
	return SigningPolicy{
		RequireSignature:       true,
		PinnedPublishers:       []string{testPublisher},
		PinnedThumbprints:      []string{testThumb},
		RequireChainTrust:      true,
		RequireRevocationCheck: true,
		Now:                    func() time.Time { return fixedNow },
	}
}

func personalSigningPolicy() SigningPolicy {
	return SigningPolicy{
		RequireSignature: false,
		Now:              func() time.Time { return fixedNow },
	}
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func writeBundle(t *testing.T, dir, ver string, contract int, publisher string, files map[string][]byte) string {
	t.Helper()
	if dir == "" {
		dir = t.TempDir()
	}
	if files == nil {
		files = map[string][]byte{"sandboxd.exe": []byte("sandboxd-binary-" + ver)}
	}
	paths := make([]string, 0, len(files))
	for p := range files {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	manifest := Manifest{
		SchemaVersion:   BundleSchemaVersion,
		Version:         ver,
		ContractVersion: contract,
		Publisher:       publisher,
		EntryPoint:      "sandboxd.exe",
	}
	for _, p := range paths {
		full := filepath.Join(dir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatalf("mkdir bundle file dir: %v", err)
		}
		if err := os.WriteFile(full, files[p], 0o600); err != nil {
			t.Fatalf("write bundle file: %v", err)
		}
		manifest.Files = append(manifest.Files, ManifestFile{Path: p, Size: int64(len(files[p])), SHA256: sha256Hex(files[p])})
	}
	data, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		t.Fatalf("marshal manifest: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, manifestFileName), data, 0o600); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	return dir
}

type harness struct {
	lifecycleRoot string
	installRoot   string
	manager       *lifecycle.Manager
	proc          *lifecycle.FakeProcessController
	autostart     *lifecycle.MemoryAutostartProvider
	os            *FakeOSAdapter
	verifier      *FakeAuthenticodeVerifier
	elevation     *FakeElevationChecker
	audit         *MemoryAuditSink
	engine        *Engine
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	h := &harness{
		lifecycleRoot: t.TempDir(),
		installRoot:   filepath.Join(t.TempDir(), "install-root"),
		proc:          lifecycle.NewFakeProcessController(),
		autostart:     lifecycle.NewMemoryAutostartProvider(lifecycle.RecommendedAutostartMechanism, testUser, func() time.Time { return fixedNow }),
		os:            NewFakeOSAdapter(),
		verifier:      &FakeAuthenticodeVerifier{Info: validSignatureInfo()},
		elevation:     &FakeElevationChecker{Status: ElevationStatus{Elevated: true, UserConfirmed: true}},
		audit:         &MemoryAuditSink{},
	}
	probe := &lifecycle.FakeProbe{User: testUser, PID: 4242, Alive: map[int]bool{4242: true}}
	mgr, err := lifecycle.NewManager(lifecycle.Options{
		RootDir:   h.lifecycleRoot,
		Probe:     probe,
		Process:   h.proc,
		Autostart: h.autostart,
		Now:       func() time.Time { return fixedNow },
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	h.manager = mgr
	t.Cleanup(func() { _ = mgr.Close() })
	eng, err := NewEngine(Options{
		Lifecycle:     mgr,
		OS:            h.os,
		Elevation:     h.elevation,
		Verifier:      h.verifier,
		SigningPolicy: defaultSigningPolicy(),
		InstallRoot:   h.installRoot,
		User:          testUser,
		Now:           func() time.Time { return fixedNow },
		Audit:         h.audit,
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	h.engine = eng
	return h
}

func newHarnessWithSigning(t *testing.T, policy SigningPolicy, verifier AuthenticodeVerifier, confirm UnsignedConfirmation) *harness {
	t.Helper()
	h := newHarness(t)
	eng, err := NewEngine(Options{
		Lifecycle:       h.manager,
		OS:              h.os,
		Elevation:       h.elevation,
		Verifier:        verifier,
		SigningPolicy:   policy,
		UnsignedConfirm: confirm,
		InstallRoot:     h.installRoot,
		User:            testUser,
		Now:             func() time.Time { return fixedNow },
		Audit:           h.audit,
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	h.engine = eng
	return h
}

func newPersonalHarness(t *testing.T, verifier AuthenticodeVerifier, confirm UnsignedConfirmation) *harness {
	t.Helper()
	return newHarnessWithSigning(t, personalSigningPolicy(), verifier, confirm)
}

func (h *harness) grantConsent(t *testing.T) {
	t.Helper()
	if err := h.manager.GrantConsent(lifecycle.ConsentVersion, fixedNow); err != nil {
		t.Fatalf("GrantConsent: %v", err)
	}
}

func (h *harness) installAndConsent(t *testing.T, bundleDir string) {
	t.Helper()
	if err := h.engine.Install(context.Background(), bundleDir); err != nil {
		t.Fatalf("Install: %v", err)
	}
	h.grantConsent(t)
}

func (h *harness) state(t *testing.T) InstallerStateRecord {
	t.Helper()
	st, err := loadState(h.os, h.installRoot)
	if err != nil {
		t.Fatalf("loadState: %v", err)
	}
	return st
}

func (h *harness) recordBytes(t *testing.T, rec *VersionRecord, rel string) ([]byte, bool) {
	t.Helper()
	return h.os.FileBytes(recordPath(h.installRoot, rec, rel))
}

func initialBundle(t *testing.T) string {
	t.Helper()
	return writeBundle(t, "", version.Version, version.ContractVersion(), testPublisher, nil)
}

func upgradeBundle(t *testing.T, ver string) string {
	t.Helper()
	return writeBundle(t, "", ver, version.ContractVersion(), testPublisher, map[string][]byte{
		"sandboxd.exe": []byte("sandboxd-binary-" + ver),
		"helper.txt":   []byte("helper-" + ver),
	})
}
