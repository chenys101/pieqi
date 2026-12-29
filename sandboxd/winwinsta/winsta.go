// Package winwinsta runs sandbox broker processes on a private,
// non-interactive window station instead of the interactive WinSta0.
//
// Background: srt-win creates a fresh desktop (srt-sb-<pid>-<hex>) inside the
// caller's window station for every sandbox session. Endpoint screen-watermark
// software that watches desktops in the interactive window station (WinSta0)
// spawns one EndpointWaterMark.exe per such desktop and never reaps it when
// the sandbox session ends, leaking memory over time. Creating the desktop in
// a private non-interactive window station avoids that trigger entirely while
// keeping the srt-win isolation model (sandbox SID / restricted token / job /
// WFP / desktop isolation) unchanged.
package winwinsta

import (
	"path/filepath"
	"regexp"
	"strings"
)

// HelperSubcommand is the argv marker used to re-enter the current executable
// as the window-station launcher helper.
const HelperSubcommand = "sandbox-winsta-exec"

var sandboxSIDPattern = regexp.MustCompile(`^S-1-\d+(-\d+)+$`)

// ValidSandboxSID reports whether sid is a plain Windows SID string that can be
// embedded in an SDDL descriptor without escaping.
func ValidSandboxSID(sid string) bool {
	return sandboxSIDPattern.MatchString(strings.TrimSpace(sid))
}

// BuildHelperArgs builds helper argv (without argv[0]):
//
//	sandbox-winsta-exec --sandbox-sid <sid> -- <exe> [args...]
func BuildHelperArgs(sandboxSID, exe string, args []string) []string {
	out := make([]string, 0, len(args)+4)
	out = append(out, HelperSubcommand, "--sandbox-sid", strings.TrimSpace(sandboxSID), "--", exe)
	out = append(out, args...)
	return out
}

// IsTestExecutable reports whether path looks like a Go test binary, in which
// case helper re-entry is unavailable and callers should fall back to a direct
// launch.
func IsTestExecutable(path string) bool {
	base := strings.ToLower(filepath.Base(path))
	return strings.HasSuffix(base, ".test") || strings.HasSuffix(base, ".test.exe") || strings.Contains(base, ".test-")
}

func parseHelperArgs(args []string) (sandboxSID, exe string, exeArgs []string, ok bool) {
	if len(args) < 4 || args[0] != "--sandbox-sid" || args[2] != "--" {
		return "", "", nil, false
	}
	sid := strings.TrimSpace(args[1])
	if !ValidSandboxSID(sid) {
		return "", "", nil, false
	}
	return sid, args[3], args[4:], true
}
