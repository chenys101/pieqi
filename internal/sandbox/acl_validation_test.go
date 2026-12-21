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
		"s-1-5-21-3623811015-3361044348-30300820-1013",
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
		if SIDErrorCode(err) != SIDCodeInvalid {
			t.Fatalf("invalid SID %q code=%q want %q", sid, SIDErrorCode(err), SIDCodeInvalid)
		}
		if sid != "" && strings.Contains(err.Error(), sid) {
			t.Fatalf("validation error leaked SID %q: %q", sid, err.Error())
		}
	}
	// Broad/system principals must be rejected by the shared rule (same as sandboxd).
	broad := []string{
		"S-1-5-18",     // SYSTEM
		"S-1-5-32-544", // Administrators
		"S-1-1-0",      // Everyone
		"S-1-5-32-545", // Users
		"S-1-5-11",     // Authenticated Users
		"S-1-5-32-546", // Guests
		"S-1-5-7",      // Anonymous
		"s-1-5-18",
	}
	for _, sid := range broad {
		err := ValidateSandboxSID(sid)
		if err == nil {
			t.Fatalf("broad/system SID %q accepted", sid)
		}
		if SIDErrorCode(err) != SIDCodeBroadRejected {
			t.Fatalf("broad SID %q code=%q want %q", sid, SIDErrorCode(err), SIDCodeBroadRejected)
		}
		if strings.Contains(err.Error(), sid) {
			t.Fatalf("broad rejection leaked SID %q: %q", sid, err.Error())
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
