package sandbox

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadE2EBrowserManifest_Pinned(t *testing.T) {
	m, err := LoadE2EBrowserManifest()
	if err != nil {
		t.Fatal(err)
	}
	if m.Name != "chromium-headless-shell" || m.Exe != "chrome-headless-shell.exe" {
		t.Fatalf("unexpected manifest identity: %+v", m)
	}
	if len(m.SHA256) != 64 {
		t.Fatalf("sha256 must be 64 hex chars, got %q", m.SHA256)
	}
	if m.Revision == "" || m.Version == "" {
		t.Fatalf("manifest missing revision/version: %+v", m)
	}
}

func TestCheckE2EBrowserDir_EmptyAndMissing(t *testing.T) {
	st := CheckE2EBrowserDir("")
	if st.Exists || st.HashOK || st.Error != "" {
		t.Fatalf("empty dir must be unconfigured without error: %+v", st)
	}
	st = CheckE2EBrowserDir(filepath.Join(t.TempDir(), "absent"))
	if st.Exists || st.HashOK || st.Error == "" {
		t.Fatalf("missing dir must report exists=false with reason: %+v", st)
	}
}

func TestCheckE2EBrowserDir_HashMismatchFailsClosed(t *testing.T) {
	dir := t.TempDir()
	m, err := LoadE2EBrowserManifest()
	if err != nil {
		t.Fatal(err)
	}
	// 伪造一个同名但内容不同的二进制：哈希必须不符（路径可改 ≠ 可执行任意代码）。
	if err := os.WriteFile(filepath.Join(dir, m.Exe), []byte("not the pinned browser"), 0o755); err != nil {
		t.Fatal(err)
	}
	st := CheckE2EBrowserDir(dir)
	if !st.Exists || st.HashOK || st.Error == "" || !strings.Contains(st.Error, "mismatch") {
		t.Fatalf("tampered binary must fail hash check: %+v", st)
	}
}