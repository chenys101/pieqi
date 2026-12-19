//go:build !windows

package sandbox

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// 非 Windows：硬链接枚举不可用 -> 多硬链接文件/目录子树内硬链接一律 fail-closed；
// 单链接文件/目录保持可用（由 stat nlink 确认）。
func TestSecretHardLink_NonWindowsBehavior(t *testing.T) {
	base := t.TempDir()
	single := filepath.Join(base, "single.txt")
	if err := os.WriteFile(single, []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	targets, err := NewSecretPolicy(DenySpec{Path: single, DenyRead: true}).ResolveTargets()
	if err != nil || len(targets) == 0 || targets[0].HardLinkCount != 1 {
		t.Fatalf("single-link non-Windows ResolveTargets targets=%+v err=%v", targets, err)
	}
	fake := NewFakeACLBackend()
	mgr := NewSecretDenyManager(fake)
	if _, err := mgr.AddHolder("task:single:1", DenySpec{Path: single, DenyRead: true}); err != nil {
		t.Fatalf("single-link AddHolder on non-Windows: %v", err)
	}
	if _, err := mgr.RemoveHolder("task:single:1"); err != nil {
		t.Fatal(err)
	}

	secretDir := filepath.Join(base, "secret")
	if err := os.MkdirAll(secretDir, 0o755); err != nil {
		t.Fatal(err)
	}
	orig := filepath.Join(secretDir, "secret.txt")
	if err := os.WriteFile(orig, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(base, "hard.txt")
	if err := os.Link(orig, outside); err != nil {
		t.Skipf("hardlink unavailable: %v", err)
	}
	for _, target := range []string{orig, outside, secretDir} {
		m2 := NewSecretDenyManager(NewFakeACLBackend())
		_, err := m2.AddHolder("task:hl:1", DenySpec{Path: target, DenyRead: true})
		if err == nil {
			t.Fatalf("non-Windows multi-hardlink AddHolder(%q) must fail-closed", target)
		}
		if ReasonCode(err) != ReasonHardLinkUnsupported && ReasonCode(err) != ReasonHardLinkEnumFailed && ReasonCode(err) != ReasonHardLinkDetected {
			t.Fatalf("unexpected error code for %q: %v code=%q", target, err, ReasonCode(err))
		}
		var hle *HardLinkError
		if !errors.As(err, &hle) {
			t.Fatalf("non-Windows error must be structured HardLinkError, got %T: %v", err, err)
		}
		if len(m2.Snapshot()) != 0 {
			t.Fatalf("failed non-Windows registration left state: %+v", m2.Snapshot())
		}
	}
}
