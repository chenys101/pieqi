package sandbox

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// srtWinStatefulRunner 模拟实测 srt-win 语义：同一 holder/path 的 stamp 只保留一个 deny ACE，
// mask 由最近一次 stamp 的 payload 决定（denyRead => read/N；仅 denyWrite => write）。
type srtWinStatefulRunner struct {
	modes map[string]string
}

func (r *srtWinStatefulRunner) Run(_ context.Context, _ string, args []string, stdin string, _ []string) (string, string, error) {
	if len(args) < 2 || args[0] != "acl" {
		return "", "", nil
	}
	switch args[1] {
	case "stamp":
		var payload struct {
			DenyRead  []string `json:"denyRead"`
			DenyWrite []string `json:"denyWrite"`
		}
		if err := json.Unmarshal([]byte(stdin), &payload); err != nil {
			return "", "bad payload: " + err.Error(), err
		}
		if r.modes == nil {
			r.modes = map[string]string{}
		}
		for _, p := range payload.DenyRead {
			r.modes[p] = "read"
		}
		for _, p := range payload.DenyWrite {
			if _, alreadyRead := r.modes[p]; !alreadyRead {
				r.modes[p] = "write"
			}
		}
	case "restore":
		r.modes = map[string]string{}
	}
	return "", "", nil
}

func TestSrtWinACLBackend_DenyReadWriteSamePathPreservesReadDeny(t *testing.T) {
	runner := &srtWinStatefulRunner{}
	ad := NewSrtWinACLBackend("srt-win.exe", "111", "S-1-test", runner)
	ad.DenyHolderPID = "222"
	path := `C:\secret\s.txt`
	if err := ad.GrantDenyRead("attempt:t1:1", path); err != nil {
		t.Fatal(err)
	}
	if err := ad.GrantDenyWrite("attempt:t1:1", path); err != nil {
		t.Fatal(err)
	}
	if got := runner.modes[path]; got != "read" {
		t.Fatalf("mode after read+write=%q, want read (N ACE denies both; must not downgrade to write-only)", got)
	}
	if err := ad.RevokeDenyWrite("attempt:t1:1", path); err != nil {
		t.Fatal(err)
	}
	if got := runner.modes[path]; got != "read" {
		t.Fatalf("mode after revoke-write while read held=%q, want read", got)
	}
	if err := ad.RevokeDenyRead("attempt:t1:1", path); err != nil {
		t.Fatal(err)
	}
	if got, ok := runner.modes[path]; ok {
		t.Fatalf("mode after all revoked=%q, want absent", got)
	}
	if err := ad.GrantDenyWrite("attempt:t1:1", path); err != nil {
		t.Fatal(err)
	}
	if err := ad.GrantDenyRead("attempt:t1:1", path); err != nil {
		t.Fatal(err)
	}
	if got := runner.modes[path]; got != "read" {
		t.Fatalf("mode after write+read=%q, want read", got)
	}
	if err := ad.RevokeDenyRead("attempt:t1:1", path); err != nil {
		t.Fatal(err)
	}
	if got := runner.modes[path]; got != "write" {
		t.Fatalf("mode after revoke-read while write held=%q, want write", got)
	}
	if err := ad.RevokeDenyWrite("attempt:t1:1", path); err != nil {
		t.Fatal(err)
	}
	if got, ok := runner.modes[path]; ok {
		t.Fatalf("mode after all revoked=%q, want absent", got)
	}
}

type srtWinDevicePrefixRunner struct {
	path string
}

func (r srtWinDevicePrefixRunner) Run(_ context.Context, _ string, args []string, _ string, _ []string) (string, string, error) {
	if len(args) >= 2 && args[0] == "acl" {
		switch args[1] {
		case "forget", "revoke":
			status := "removed"
			if args[1] == "revoke" {
				status = "revoked"
			}
			b, _ := json.Marshal([]map[string]string{{"path": `\\?\` + r.path, "status": status}})
			return string(b), "", nil
		}
	}
	return "", "", nil
}

func TestSrtWinACLBackend_DevicePrefixStatusMatches(t *testing.T) {
	if srtWinPathKey(`\\?\D:\Work\x`) != srtWinPathKey(`D:\Work\x`) {
		t.Fatalf("device prefix path key mismatch")
	}
	path := `D:\work`
	runner := srtWinDevicePrefixRunner{path: path}
	ad := NewSrtWinACLBackend("srt-win.exe", "111", "S-1-test", runner)
	if err := ad.GrantWrite("attempt:t1:1", path); err != nil {
		t.Fatal(err)
	}
	if err := ad.RevokeWrite("attempt:t1:1", path); err != nil {
		t.Fatalf("RevokeWrite with device-prefixed srt-win output failed: %v", err)
	}
	if err := ad.GrantRead("attempt:t1:1", path); err != nil {
		t.Fatal(err)
	}
	if err := ad.RevokeRead("attempt:t1:1", path); err != nil {
		t.Fatalf("RevokeRead with device-prefixed srt-win output failed: %v", err)
	}
	if !strings.Contains(srtWinPathKey(`\\?\d:\WORK\x`), "d:\\work") {
		t.Fatalf("path key normalize wrong: %q", srtWinPathKey(`\\?\d:\WORK\x`))
	}
}
