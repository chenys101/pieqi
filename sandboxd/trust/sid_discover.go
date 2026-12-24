package trust

import (
	"context"
	"os/exec"
	"strings"
	"time"

	"github.com/chenys101/pieqi/sandboxd/exechide"
)

// DiscoverStatusSID runs `srt-win status` only after the executable passes the
// default trust verification, then resolves the sandbox principal SID with the
// shared status parser (marker_user_sid vs user.user.sid conflict fails closed).
// Errors never include path or SID plaintext.
func DiscoverStatusSID(srtWinPath string, timeout time.Duration) (string, error) {
	exe := strings.TrimSpace(srtWinPath)
	if exe == "" {
		return "", &SIDError{Code: CodeSIDNotConfigured, Reason: "srt-win path is empty"}
	}
	if _, err := VerifyTrustedExecutable(exe, DefaultSrtWinSHA256); err != nil {
		return "", err
	}
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "status")
	exechide.Command(cmd)
	out, err := cmd.Output()
	if err != nil {
		return "", &SIDError{Code: CodeSIDDiscoveryFailed, Reason: "srt-win status failed"}
	}
	return ParseStatusSIDJSON(out)
}
