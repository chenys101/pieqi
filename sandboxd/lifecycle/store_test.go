package lifecycle

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestStoreRoundTripAtomicAndPermissions(t *testing.T) {
	root := t.TempDir()
	store, err := NewStore(root)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	st, err := store.Load()
	if err != nil {
		t.Fatalf("Load missing: %v", err)
	}
	if st.State != StateNotInstalled || st.SchemaVersion != SchemaVersion || st.Consent != nil {
		t.Fatalf("default state = %+v", st)
	}

	want := NewDefaultState()
	want.State = StateStopped
	want.InstalledVersion = "0.1.0"
	want.ContractVersion = 1
	want.Consent = &ConsentRecord{Version: ConsentVersion, User: "tester", GrantedAt: time.Date(2026, 12, 16, 11, 0, 0, 0, time.UTC)}
	if err := store.Save(want); err != nil {
		t.Fatalf("Save: %v", err)
	}
	got, err := store.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got.State != StateStopped || got.InstalledVersion != "0.1.0" || got.ContractVersion != 1 || got.Consent == nil || got.Consent.User != "tester" {
		t.Fatalf("roundtrip state = %+v", got)
	}
	if _, err := os.Stat(store.StatePath()); err != nil {
		t.Fatalf("state file missing: %v", err)
	}
	if entries, err := os.ReadDir(root); err != nil {
		t.Fatalf("readdir: %v", err)
	} else {
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), ".tmp-") || strings.HasPrefix(e.Name(), ".lock-") {
				t.Fatalf("temp file left behind: %s", e.Name())
			}
		}
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(store.StatePath())
		if err != nil {
			t.Fatalf("stat state: %v", err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("state mode = %o, want 600", info.Mode().Perm())
		}
	}

	// 覆盖写（原子替换）后读到新内容。
	want.State = StateInstalled
	want.LastError = "updated"
	if err := store.Save(want); err != nil {
		t.Fatalf("Save overwrite: %v", err)
	}
	got, err = store.Load()
	if err != nil {
		t.Fatalf("Load overwrite: %v", err)
	}
	if got.State != StateInstalled || got.LastError != "updated" {
		t.Fatalf("overwrite state = %+v", got)
	}

	if !PrivateModeOK(0o600) || !PrivateModeOK(0o700) || !PrivateModeOK(0o400) {
		t.Fatal("private modes should be accepted")
	}
	for _, m := range []os.FileMode{0o644, 0o666, 0o640, 0o604, 0o777} {
		if PrivateModeOK(m) {
			t.Fatalf("mode %o should not be private", m)
		}
	}
}

func TestStoreCorruptionRecovery(t *testing.T) {
	root := t.TempDir()
	store, err := NewStore(root)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	if err := os.WriteFile(store.StatePath(), []byte("{not-json"), 0o600); err != nil {
		t.Fatalf("write corrupt: %v", err)
	}
	got, err := store.Load()
	if !errors.Is(err, ErrStateCorrupt) {
		t.Fatalf("Load corrupt err=%v, want ErrStateCorrupt", err)
	}
	if got.State != StateNotInstalled || got.Consent != nil {
		t.Fatalf("recovered state = %+v", got)
	}
	matches, _ := filepath.Glob(store.StatePath() + ".corrupt.*")
	if len(matches) != 1 {
		t.Fatalf("quarantine files = %v, want 1", matches)
	}
	got, err = store.Load()
	if err != nil || got.State != StateNotInstalled {
		t.Fatalf("second Load = %+v err=%v", got, err)
	}

	for _, payload := range []string{
		`{"schema_version":99,"state":"not_installed"}`,
		`{"schema_version":1,"state":"bogus"}`,
		`{"schema_version":1,"state":"installed","installed_version":"0.1.0","contract_version":0}`,
	} {
		if err := os.WriteFile(store.StatePath(), []byte(payload), 0o600); err != nil {
			t.Fatalf("write bad payload: %v", err)
		}
		if _, err := store.Load(); !errors.Is(err, ErrStateCorrupt) {
			t.Fatalf("Load(%s) err=%v, want ErrStateCorrupt", payload, err)
		}
	}
	matches, _ = filepath.Glob(store.StatePath() + ".corrupt.*")
	if len(matches) != 4 {
		t.Fatalf("quarantine files after 4 corruptions = %v", matches)
	}

	// 载荷 manifest 写入/清理幂等（仅 RootDir/payload）。
	v := VersionInfo{Version: "0.1.0", ContractVersion: 1}
	if err := store.WritePayloadManifest(v, "tester"); err != nil {
		t.Fatalf("WritePayloadManifest: %v", err)
	}
	if _, err := os.Stat(filepath.Join(store.PayloadDir(), "manifest.json")); err != nil {
		t.Fatalf("manifest missing: %v", err)
	}
	if err := store.RemovePayload(); err != nil {
		t.Fatalf("RemovePayload: %v", err)
	}
	if err := store.RemovePayload(); err != nil {
		t.Fatalf("RemovePayload idempotent: %v", err)
	}
	if _, err := os.Stat(store.PayloadDir()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("payload dir should be gone, err=%v", err)
	}
}

func TestStoreConcurrentSaveAtomic(t *testing.T) {
	root := t.TempDir()
	store, err := NewStore(root)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			st := NewDefaultState()
			st.State = StateInstalled
			st.InstalledVersion = "0.1.0"
			st.ContractVersion = 1
			st.LastError = strings.Repeat("x", i%5)
			if err := store.Save(st); err != nil {
				t.Errorf("concurrent save: %v", err)
			}
		}(i)
	}
	wg.Wait()
	got, err := store.Load()
	if err != nil {
		t.Fatalf("Load after concurrent saves: %v", err)
	}
	if got.State != StateInstalled || got.InstalledVersion != "0.1.0" {
		t.Fatalf("state after concurrent saves = %+v", got)
	}
	entries, _ := os.ReadDir(root)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".tmp-") {
			t.Fatalf("temp file left after concurrent saves: %s", e.Name())
		}
	}
}
