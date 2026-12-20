package sandbox

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestValidateSandboxSID(t *testing.T) {
	valid := []string{
		"S-1-5-21-1-2-3-1001",
		"S-1-5-18",
		"s-1-5-21-3623811015-3361044348-30300820-1013",
		"S-1-0-0",
	}
	for _, sid := range valid {
		if err := ValidateSandboxSID(sid); err != nil {
			t.Fatalf("valid SID %q rejected: %v", sid, err)
		}
	}
	invalid := []string{
		"",
		"   ",
		"S-1-5",
		"S-1-5-21-abc",
		"S-2-5-18",
		"X-1-5-18",
		"S-1-5-21--1",
		"S-1-5-21-1-2-3-1001 extra",
		"S-1-5-999999999999999999999",
		strings.Repeat("9", 300),
	}
	for _, sid := range invalid {
		err := ValidateSandboxSID(sid)
		if err == nil {
			t.Fatalf("invalid SID %q accepted", sid)
		}
		if sid != "" && strings.Contains(err.Error(), sid) {
			t.Fatalf("validation error leaked SID %q: %q", sid, err.Error())
		}
	}
}

func TestValidateExecutable(t *testing.T) {
	tmp := t.TempDir()
	exe := filepath.Join(tmp, "helper.exe")
	if err := os.WriteFile(exe, []byte("placeholder"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := ValidateExecutable(exe); err != nil {
		t.Fatalf("existing executable rejected: %v", err)
	}
	missing := filepath.Join(tmp, "missing.exe")
	if err := ValidateExecutable(missing); err == nil || strings.Contains(err.Error(), missing) {
		t.Fatalf("missing executable err=%v must fail and redact path", err)
	}
	if err := ValidateExecutable(tmp); err == nil || strings.Contains(err.Error(), tmp) {
		t.Fatalf("directory err=%v must fail and redact path", err)
	}
	if err := ValidateExecutable("  "); err == nil {
		t.Fatal("empty executable path must fail")
	}
	if runtime.GOOS != "windows" {
		nonExec := filepath.Join(tmp, "not-exec.sh")
		if err := os.WriteFile(nonExec, []byte("#!/bin/sh\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := ValidateExecutable(nonExec); err == nil || strings.Contains(err.Error(), nonExec) {
			t.Fatalf("non-executable err=%v must fail and redact path", err)
		}
	}
}
