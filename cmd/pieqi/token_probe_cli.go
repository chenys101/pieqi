package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"pieqi/internal/sandbox"
)

const (
	tokenProbeWriteFile    = "sandbox-token-probe-write.txt"
	tokenProbeWriteContent = "TOKEN_PROBE_WRITE_OK"
)

type tokenProbeOutput struct {
	sandbox.TokenFacts
	WriteOK    bool   `json:"write_ok"`
	WritePath  string `json:"write_path,omitempty"`
	WriteError string `json:"write_error,omitempty"`
}

func runSandboxTokenProbe(args []string) int {
	return runSandboxTokenProbeWith(args, os.Stdout, os.Stderr)
}

// runSandboxTokenProbeWith is the `pieqi sandbox-token-probe <write-root>` CLI
// used by the doctor native token probe inside srt-win exec. It prints one JSON
// object with native token facts + write-root capability (writes a marker under
// the granted write root and reads it back).
func runSandboxTokenProbeWith(args []string, out, errOut io.Writer) int {
	if len(args) != 1 || strings.TrimSpace(args[0]) == "" {
		fmt.Fprintln(errOut, "usage: pieqi sandbox-token-probe <write-root>")
		return 2
	}
	facts, err := sandbox.InspectCurrentTokenFacts()
	if err != nil {
		fmt.Fprintln(errOut, err)
		return 1
	}
	res := tokenProbeOutput{TokenFacts: facts}
	work := strings.TrimSpace(args[0])
	target := filepath.Join(work, tokenProbeWriteFile)
	werr := os.WriteFile(target, []byte(tokenProbeWriteContent), 0o600)
	if werr == nil {
		var b []byte
		b, werr = os.ReadFile(target)
		if werr == nil && string(b) != tokenProbeWriteContent {
			werr = errors.New("write-root read-back mismatch")
		}
	}
	if werr != nil {
		res.WriteError = "write_root_failed"
		fmt.Fprintln(errOut, werr)
	} else {
		res.WriteOK = true
		res.WritePath = target
	}
	if err := json.NewEncoder(out).Encode(res); err != nil {
		fmt.Fprintln(errOut, err)
		return 1
	}
	return 0
}
