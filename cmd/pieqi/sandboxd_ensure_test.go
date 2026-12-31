package main

import (
	"os"
	"path/filepath"
	"testing"
)

// sandboxd 自愈接线的最小单测：空管道名禁用；可执行文件优先取 pieqi 同目录。
func TestSandboxdEnsureWiring_Helpers(t *testing.T) {
	if newSandboxdControlPlaneProbe("") != nil {
		t.Fatal("empty pipe must disable probe")
	}
	if newSandboxdControlPlaneProbe("   ") != nil {
		t.Fatal("blank pipe must disable probe")
	}
	if newSandboxdEnsurer(t.TempDir(), "", "", nil) != nil {
		t.Fatal("empty pipe must disable ensurer")
	}
	dir := t.TempDir()
	exe := filepath.Join(dir, "pieqi.exe")
	if err := os.WriteFile(exe, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	// 同目录缺少 sandboxd.exe 时 resolve 不应命中 pieqi.exe。
	if _, err := resolveSandboxdExecutable(exe); err == nil {
		t.Log("host PATH contains sandboxd.exe; skip missing-binary assertion")
	}
	sbx := filepath.Join(dir, "sandboxd.exe")
	if err := os.WriteFile(sbx, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	got, err := resolveSandboxdExecutable(exe)
	if err != nil || got != sbx {
		t.Fatalf("resolve=%q err=%v want %q", got, err, sbx)
	}
}
