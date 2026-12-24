package doctor

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/chenys101/pieqi/sandboxd/exechide"
)

// M5-4 real reachability probe: fshelper.reachable.
//
// Fail-closed: unconfigured/missing/start-failed/handshake-failed/timeout all
// return a structured fail outcome. It never installs or starts a service. It
// checks the configured executable and performs a local framed protocol
// handshake with the spawned helper process (or calls an injected
// Reachability function). No PIEQI_* host env is passed to the helper.

const (
	fsHelperHandshakeMaxFrameBytes = 1 << 20
	fsHelperHandshakeRequestID     = "doctor-fshelper-probe"
)

var fsHelperProbeEnvAllowlist = []string{
	"SystemRoot", "WINDIR", "ComSpec", "PATHEXT", "OS", "SystemDrive",
	"NUMBER_OF_PROCESSORS", "PROCESSOR_ARCHITECTURE",
}

func fsHelperProbeEnvironment() []string {
	allowed := make(map[string]struct{}, len(fsHelperProbeEnvAllowlist))
	for _, k := range fsHelperProbeEnvAllowlist {
		allowed[strings.ToLower(k)] = struct{}{}
	}
	seen := make(map[string]struct{}, len(fsHelperProbeEnvAllowlist))
	out := make([]string, 0, len(fsHelperProbeEnvAllowlist))
	for _, kv := range os.Environ() {
		i := strings.IndexByte(kv, '=')
		if i <= 0 {
			continue
		}
		key := kv[:i]
		lk := strings.ToLower(key)
		if _, ok := allowed[lk]; !ok {
			continue
		}
		if strings.HasPrefix(strings.ToUpper(key), "PIEQI_") {
			continue
		}
		if _, dup := seen[lk]; dup {
			continue
		}
		seen[lk] = struct{}{}
		out = append(out, kv)
	}
	return out
}

type fsHelperHandshakeResponse struct {
	ID              string `json:"id,omitempty"`
	ProtocolVersion int    `json:"protocol_version"`
	OK              bool   `json:"ok"`
	Op              string `json:"op,omitempty"`
	Rejection       *struct {
		Code   string `json:"code"`
		Detail string `json:"detail"`
	} `json:"rejection,omitempty"`
}

func (st *realState) probeFSHelperReachable(ctx context.Context) Outcome {
	if st.cfg.FSHelperReachability != nil {
		if err := ctx.Err(); err != nil {
			return fsHelperCtxOutcome(err)
		}
		done := make(chan error, 1)
		go func() { done <- st.cfg.FSHelperReachability(ctx) }()
		select {
		case err := <-done:
			if err != nil {
				if errors.Is(err, context.DeadlineExceeded) {
					return Outcome{
						Status: StatusFail, ReasonCode: "fshelper_timeout",
						Evidence: sanitizeText("fs-helper reachability timed out", maxEvidenceRunes),
					}
				}
				if errors.Is(err, context.Canceled) {
					return fsHelperCtxOutcome(err)
				}
				return Outcome{
					Status:     StatusFail,
					ReasonCode: "fshelper_unreachable",
					Evidence:   sanitizeText("fs-helper reachability failed: "+err.Error(), maxEvidenceRunes),
					Samples: []SampleSummary{{
						Name: "fshelper_reachability", Expected: "reachable",
						Observed: "failed", Count: 1, OK: false,
					}},
				}
			}
			return fsHelperPassOutcome("injected reachability ok")
		case <-ctx.Done():
			return fsHelperCtxOutcome(ctx.Err())
		}
	}
	exe := strings.TrimSpace(st.cfg.FSHelperExe)
	if exe == "" {
		return Outcome{
			Status:     StatusFail,
			ReasonCode: "fshelper_not_configured",
			Evidence:   "fs-helper executable is not configured",
			Samples: []SampleSummary{{
				Name: "fshelper_config", Expected: "configured executable",
				Observed: "missing", Count: 1, OK: false,
			}},
		}
	}
	info, err := os.Stat(exe)
	if err != nil {
		return Outcome{
			Status:     StatusFail,
			ReasonCode: "fshelper_missing",
			Evidence:   sanitizeText("fs-helper executable missing: "+err.Error(), maxEvidenceRunes),
			Samples: []SampleSummary{{
				Name: "fshelper_config", Expected: "executable exists",
				Observed: "missing", Count: 1, OK: false,
			}},
		}
	}
	if info.IsDir() {
		return Outcome{
			Status:     StatusFail,
			ReasonCode: "fshelper_invalid",
			Evidence:   "fs-helper path is a directory",
			Samples: []SampleSummary{{
				Name: "fshelper_config", Expected: "executable file",
				Observed: "directory", Count: 1, OK: false,
			}},
		}
	}
	abs, err := filepath.Abs(exe)
	if err != nil {
		abs = exe
	}
	return st.runFSHelperHandshake(ctx, abs, st.cfg.FSHelperArgs)
}

func fsHelperCtxOutcome(err error) Outcome {
	reason := "fshelper_canceled"
	if errors.Is(err, context.DeadlineExceeded) {
		reason = "fshelper_timeout"
	}
	return Outcome{
		Status: StatusFail, ReasonCode: reason,
		Evidence: sanitizeText("fs-helper handshake context ended: "+err.Error(), maxEvidenceRunes),
	}
}

func fsHelperPassOutcome(detail string) Outcome {
	return Outcome{
		Status:   StatusPass,
		Evidence: sanitizeText("fs-helper reachable: "+detail, maxEvidenceRunes),
		Samples: []SampleSummary{{
			Name: "fshelper_handshake", Expected: "protocol response",
			Observed: "ok", Count: 1, OK: true,
		}},
	}
}

func (st *realState) runFSHelperHandshake(ctx context.Context, exe string, args []string) Outcome {
	cmd := exec.CommandContext(ctx, exe, args...)
	exechide.Command(cmd)
	cmd.Env = fsHelperProbeEnvironment()
	cmd.Stderr = io.Discard
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return Outcome{
			Status: StatusFail, ReasonCode: "fshelper_start_failed",
			Evidence: sanitizeText("fs-helper stdin pipe failed: "+err.Error(), maxEvidenceRunes),
		}
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return Outcome{
			Status: StatusFail, ReasonCode: "fshelper_start_failed",
			Evidence: sanitizeText("fs-helper stdout pipe failed: "+err.Error(), maxEvidenceRunes),
		}
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return Outcome{
			Status:     StatusFail,
			ReasonCode: "fshelper_start_failed",
			Evidence:   sanitizeText("fs-helper start failed: "+err.Error(), maxEvidenceRunes),
			Samples: []SampleSummary{{
				Name: "fshelper_start", Expected: "process started",
				Observed: "failed", Count: 1, OK: false,
			}},
		}
	}
	defer func() {
		_ = stdin.Close()
		_ = stdout.Close()
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		waited := make(chan struct{}, 1)
		go func() {
			_ = cmd.Wait()
			waited <- struct{}{}
		}()
		select {
		case <-waited:
		case <-time.After(2 * time.Second):
		}
	}()

	type hsResult struct {
		resp  fsHelperHandshakeResponse
		stage string
		err   error
	}
	resCh := make(chan hsResult, 1)
	go func() {
		req := map[string]any{
			"id":             fsHelperHandshakeRequestID,
			"op":             "validate_write",
			"lease_id":       "",
			"operation":      "",
			"requested_path": "",
		}
		payload, merr := json.Marshal(req)
		if merr != nil {
			resCh <- hsResult{stage: "encode", err: merr}
			return
		}
		var hdr [4]byte
		binary.BigEndian.PutUint32(hdr[:], uint32(len(payload)))
		frame := append(hdr[:], payload...)
		if _, werr := stdin.Write(frame); werr != nil {
			resCh <- hsResult{stage: "write", err: werr}
			return
		}
		if _, rerr := io.ReadFull(stdout, hdr[:]); rerr != nil {
			resCh <- hsResult{stage: "read_header", err: rerr}
			return
		}
		n := binary.BigEndian.Uint32(hdr[:])
		if n == 0 || n > fsHelperHandshakeMaxFrameBytes {
			resCh <- hsResult{stage: "read_header", err: fmt.Errorf("invalid frame length %d", n)}
			return
		}
		buf := make([]byte, n)
		if _, rerr := io.ReadFull(stdout, buf); rerr != nil {
			resCh <- hsResult{stage: "read_body", err: rerr}
			return
		}
		var resp fsHelperHandshakeResponse
		if jerr := json.Unmarshal(buf, &resp); jerr != nil {
			resCh <- hsResult{stage: "decode", err: jerr}
			return
		}
		resCh <- hsResult{resp: resp, stage: "done"}
	}()

	select {
	case r := <-resCh:
		if r.stage != "done" {
			if ctx.Err() != nil {
				return fsHelperCtxOutcome(ctx.Err())
			}
			return Outcome{
				Status:     StatusFail,
				ReasonCode: "fshelper_handshake_failed",
				Evidence:   sanitizeText("fs-helper protocol handshake failed at "+r.stage+": "+r.err.Error(), maxEvidenceRunes),
				Samples: []SampleSummary{{
					Name: "fshelper_handshake", Expected: "framed protocol response",
					Observed: "failed", Count: 1, OK: false,
				}},
			}
		}
		if r.resp.ProtocolVersion != 1 {
			return Outcome{
				Status:     StatusFail,
				ReasonCode: "fshelper_protocol_mismatch",
				Evidence:   fmt.Sprintf("fs-helper protocol_version=%d unsupported", r.resp.ProtocolVersion),
				Samples: []SampleSummary{{
					Name: "fshelper_handshake", Expected: "protocol_version=1",
					Observed: fmt.Sprintf("protocol_version=%d", r.resp.ProtocolVersion),
					Count:    1, OK: false,
				}},
			}
		}
		rej := ""
		if r.resp.Rejection != nil {
			rej = strings.TrimSpace(r.resp.Rejection.Code)
		}
		return Outcome{
			Status:   StatusPass,
			Evidence: "fs-helper handshake ok protocol_version=1 (local process; no service started)",
			Samples: []SampleSummary{{
				Name: "fshelper_handshake", Expected: "protocol_version=1 framed response",
				Observed: fmt.Sprintf("protocol_version=1 ok=%v rejection=%s", r.resp.OK, rej),
				Count:    1, OK: true,
			}},
		}
	case <-ctx.Done():
		return fsHelperCtxOutcome(ctx.Err())
	}
}
