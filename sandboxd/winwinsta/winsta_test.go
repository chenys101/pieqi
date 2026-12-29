package winwinsta

import (
	"reflect"
	"testing"
)

func TestValidSandboxSID(t *testing.T) {
	cases := map[string]bool{
		"S-1-5-21-3224280523-1243716240-1132066497-1007": true,
		" S-1-5-18 ":                    true,
		"":                              false,
		"S-1-5-21":                      true,
		"S-1-5-21-x":                    false,
		"S-1-5-21-1)(A;;GA;;;BA":        false,
		"S-1-5-21-1)(A;;GA;;;BA)(A;;GA": false,
		"D:(A;;GA;;;BA)":                false,
	}
	for in, want := range cases {
		if got := ValidSandboxSID(in); got != want {
			t.Errorf("ValidSandboxSID(%q)=%v want %v", in, got, want)
		}
	}
}

func TestBuildHelperArgsAndParse(t *testing.T) {
	sid := "S-1-5-21-1-2-3-1007"
	args := BuildHelperArgs(sid, `C:\ProgramData\claude-sandboxd-rt\srt-win.exe`, []string{"exec", "--quiet", "--", "cmd.exe", "/c", "echo hi"})
	want := []string{HelperSubcommand, "--sandbox-sid", sid, "--", `C:\ProgramData\claude-sandboxd-rt\srt-win.exe`, "exec", "--quiet", "--", "cmd.exe", "/c", "echo hi"}
	if !reflect.DeepEqual(args, want) {
		t.Fatalf("BuildHelperArgs=%v want %v", args, want)
	}
	gotSID, gotExe, gotArgs, ok := parseHelperArgs(args[1:])
	if !ok || gotSID != sid || gotExe != want[4] || !reflect.DeepEqual(gotArgs, want[5:]) {
		t.Fatalf("parseHelperArgs=(%q,%q,%v,%v)", gotSID, gotExe, gotArgs, ok)
	}
}

func TestParseHelperArgsRejectsBadInput(t *testing.T) {
	bad := [][]string{
		nil,
		{"--sandbox-sid", "--", "x.exe"},
		{"--sandbox-sid", "not-a-sid", "--", "x.exe"},
		{"--sandbox-sid", "S-1-5-18", "--"},
		{"--sandbox-sid", "S-1-5-18)(A;;GA;;;BA", "--", "x.exe"},
	}
	for _, in := range bad {
		if _, _, _, ok := parseHelperArgs(in); ok {
			t.Errorf("parseHelperArgs(%v) accepted", in)
		}
	}
}

func TestIsTestExecutable(t *testing.T) {
	if !IsTestExecutable(`C:\tmp\pipe.test.exe`) {
		t.Error("pipe.test.exe should be test binary")
	}
	if !IsTestExecutable(`/tmp/foo.test`) {
		t.Error("foo.test should be test binary")
	}
	if IsTestExecutable(`C:\Users\Administrator\.pieqi\bin\pieqi.exe`) {
		t.Error("pieqi.exe is not a test binary")
	}
}
