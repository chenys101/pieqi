package controlpipe

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/chenys101/pieqi/sandboxd/contract"
)

// SelfTestReport is the server-side provider result before the control-plane
// handler adds request correlation, validates capability backing, sanitizes
// strings and computes summary counts.
//
// Providers are trusted server code. The control-plane handler still sanitizes
// and bounds every field before it reaches the wire, and never accepts client
// supplied commands, paths or probe arguments.
type SelfTestReport struct {
	ReportVersion string
	Backend       string
	CheckedAt     string
	DurationMS    int64
	Items         []contract.SelfTestItem
	Capabilities  []contract.FeatureFlag
}

// SelfTestProvider is injected into Server.Config. Implementations must honor
// ctx cancellation/deadline and return bounded test results; the handler
// enforces timeouts, item/frame limits and sanitization defensively.
type SelfTestProvider interface {
	RunSelfTest(ctx context.Context, req contract.SelfTestRequest) (SelfTestReport, error)
}

type selfTestCallResult struct {
	rep SelfTestReport
	err error
}

// handleSelfTest serves contract.KindSelfTest after hello negotiation. It only
// calls the injected provider (no arbitrary execution/path/command input) and
// returns a structured contract.SelfTestResponse fail-closed on every error.
func (sess *session) handleSelfTest(msg contract.Message) error {
	fail := func(werr *contract.WireError) error {
		return sess.sendSelfTestResult(msg.RequestID,
			selfTestErrorResponse(msg.RequestID, sess.srv.cfg.ServerProfile.Backend, werr))
	}
	var req contract.SelfTestRequest
	if err := msg.DecodePayloadStrict(&req); err != nil {
		return fail(wireErrorOf(err, contract.CodeProtocolError))
	}
	if strings.TrimSpace(req.RequestID) == "" {
		req.RequestID = msg.RequestID
	} else if req.RequestID != msg.RequestID {
		return fail(contract.NewError(contract.CodeInvalidRequest,
			"selftest payload request_id does not match envelope request_id"))
	}
	if werr := contract.ValidateSelfTestRequest(req); werr != nil {
		return fail(werr)
	}
	provider := sess.srv.cfg.SelfTestProvider
	if provider == nil {
		return fail(contract.NewError(CodeSelfTestUnavailable, "selftest provider is not configured"))
	}

	timeout := sess.srv.cfg.SelfTestTimeout
	if timeout <= 0 {
		timeout = DefaultSelfTestTimeout
	}
	if req.TimeoutMS > 0 {
		if int64(req.TimeoutMS) < int64(timeout/time.Millisecond) {
			timeout = time.Duration(req.TimeoutMS) * time.Millisecond
		}
	}
	base := sess.srv.stopCtx
	if base == nil {
		base = context.Background()
	}
	ctx, cancel := context.WithTimeout(base, timeout)
	defer cancel()

	start := time.Now()
	ch := make(chan selfTestCallResult, 1)
	go func() {
		var out selfTestCallResult
		defer func() {
			if r := recover(); r != nil {
				out = selfTestCallResult{err: errors.New("selftest provider panic")}
			}
			ch <- out
		}()
		out.rep, out.err = provider.RunSelfTest(ctx, req)
	}()

	var res selfTestCallResult
	select {
	case res = <-ch:
		if ctx.Err() != nil {
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return fail(contract.NewError(CodeSelfTestTimeout, "selftest timed out"))
			}
			return fail(contract.NewError(CodeSelfTestCanceled, "selftest canceled"))
		}
		if res.err != nil {
			switch {
			case errors.Is(res.err, context.DeadlineExceeded):
				return fail(contract.NewError(CodeSelfTestTimeout, "selftest timed out"))
			case errors.Is(res.err, context.Canceled):
				return fail(contract.NewError(CodeSelfTestCanceled, "selftest canceled"))
			default:
				// Never echo provider error text: it may contain secrets/paths.
				return fail(contract.NewError(contract.CodeSelfTestFailed, "selftest provider failed"))
			}
		}
	case <-ctx.Done():
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return fail(contract.NewError(CodeSelfTestTimeout, "selftest timed out"))
		}
		return fail(contract.NewError(CodeSelfTestCanceled, "selftest canceled"))
	}

	elapsed := time.Since(start).Milliseconds()
	if elapsed < 0 {
		elapsed = 0
	}
	resp := buildSelfTestResponse(sess.srv.cfg, req, res.rep, elapsed)
	return sess.sendSelfTestResult(msg.RequestID, resp)
}

func selfTestErrorResponse(requestID, backend string, werr *contract.WireError) contract.SelfTestResponse {
	return contract.SelfTestResponse{
		RequestID:       requestID,
		OK:              false,
		ContractVersion: contract.ContractVersion,
		Backend:         sanitizeSelfTestText(backend, MaxSelfTestFieldLen),
		Error:           sanitizeSelfTestWireError(werr),
	}
}

func buildSelfTestResponse(cfg Config, req contract.SelfTestRequest, rep SelfTestReport, elapsedMS int64) contract.SelfTestResponse {
	resp := contract.SelfTestResponse{
		RequestID:       req.RequestID,
		ContractVersion: contract.ContractVersion,
		Backend:         cfg.ServerProfile.Backend,
		ReportVersion:   sanitizeSelfTestText(rep.ReportVersion, MaxSelfTestFieldLen),
		CheckedAt:       normalizeSelfTestTime(rep.CheckedAt),
		DurationMS:      elapsedMS,
	}
	if resp.CheckedAt == "" {
		resp.CheckedAt = time.Now().UTC().Format(time.RFC3339Nano)
	}
	if b := sanitizeSelfTestText(rep.Backend, MaxSelfTestFieldLen); b != "" {
		resp.Backend = b
	}
	if len(rep.Items) > MaxSelfTestItems {
		resp.OK = false
		resp.Error = contract.NewError(CodeSelfTestResponseTooLarge, "selftest report has too many items")
		return resp
	}
	items := make([]contract.SelfTestItem, 0, len(rep.Items))
	for _, it := range rep.Items {
		if !req.IncludeOptional && !it.Required {
			continue
		}
		it.Name = sanitizeSelfTestText(it.Name, MaxSelfTestFieldLen)
		it.ReasonCode = sanitizeSelfTestText(it.ReasonCode, MaxSelfTestFieldLen)
		it.Evidence = sanitizeSelfTestText(it.Evidence, MaxSelfTestEvidenceLen)
		it.CheckedAt = normalizeSelfTestTime(it.CheckedAt)
		items = append(items, it)
	}
	resp.Items = items
	if len(items) == 0 {
		resp.OK = false
		resp.Error = contract.NewError(contract.CodeSelfTestFailed, "selftest produced no probe results")
		return resp
	}

	summary := &contract.SelfTestSummary{Total: len(items)}
	backed := make([]contract.FeatureFlag, 0)
	backedSeen := make(map[contract.FeatureFlag]struct{})
	for _, it := range items {
		switch it.Status {
		case contract.SelfTestPass:
			summary.Passed++
		case contract.SelfTestFail:
			summary.Failed++
		case contract.SelfTestSkipped:
			summary.Skipped++
		}
		if it.Required {
			summary.RequiredTotal++
			if it.Status != contract.SelfTestPass {
				summary.RequiredFailed++
			}
		}
		if it.Status == contract.SelfTestPass && strings.TrimSpace(it.Evidence) != "" && it.Capability != "" {
			if _, ok := backedSeen[it.Capability]; !ok {
				backedSeen[it.Capability] = struct{}{}
				backed = append(backed, it.Capability)
			}
		}
	}
	resp.Summary = summary

	switch {
	case len(req.Capabilities) > 0:
		resp.Capabilities = dedupFeatureFlags(req.Capabilities)
	case len(rep.Capabilities) > 0:
		resp.Capabilities = dedupFeatureFlags(rep.Capabilities)
	default:
		resp.Capabilities = backed
	}
	resp.OK = true
	if werr := contract.ValidateSelfTestResponse(resp); werr != nil {
		resp.OK = false
		resp.Capabilities = nil
		resp.Error = sanitizeSelfTestWireError(werr)
	}
	return resp
}

func dedupFeatureFlags(in []contract.FeatureFlag) []contract.FeatureFlag {
	out := make([]contract.FeatureFlag, 0, len(in))
	seen := make(map[contract.FeatureFlag]struct{}, len(in))
	for _, f := range in {
		if _, ok := seen[f]; ok {
			continue
		}
		seen[f] = struct{}{}
		out = append(out, f)
	}
	return out
}

func normalizeSelfTestTime(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

func sanitizeSelfTestWireError(werr *contract.WireError) *contract.WireError {
	if werr == nil {
		return nil
	}
	cp := *werr
	cp.Message = sanitizeSelfTestText(cp.Message, MaxSelfTestEvidenceLen)
	if cp.Details != nil {
		details := make(map[string]string, len(cp.Details))
		for k, v := range cp.Details {
			details[sanitizeSelfTestText(k, MaxSelfTestFieldLen)] = sanitizeSelfTestText(v, MaxSelfTestEvidenceLen)
		}
		cp.Details = details
	}
	return &cp
}

var selfTestRedactors = []struct {
	re   *regexp.Regexp
	repl string
}{
	{regexp.MustCompile(`(?i)\b(bearer|basic)\s+[A-Za-z0-9._~+/=-]{6,}`), `${1} [REDACTED]`},
	{regexp.MustCompile(`(?i)\b(PIEQI_[A-Z0-9_]+)\s*[=:]\s*[^\s,;]+`), `${1}=[REDACTED]`},
	{regexp.MustCompile(`(?i)\b(token|secret|password|passwd|credential|api[_-]?key|authorization|cookie)\s*[=:]\s*[^\s,;]+`), `${1}=[REDACTED]`},
	{regexp.MustCompile(`\bghp_[A-Za-z0-9]{8,}\b`), `[REDACTED]`},
	{regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{8,}\b`), `[REDACTED]`},
	{regexp.MustCompile(`\bxox[baprs]-[A-Za-z0-9-]{8,}\b`), `[REDACTED]`},
	{regexp.MustCompile(`\beyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\b`), `[REDACTED]`},
	{regexp.MustCompile(`(?i)\b[A-Za-z]:\\Users\\[^\\\s]+`), `%USERPROFILE%`},
	{regexp.MustCompile(`(?i)(/home/|/Users/)[^/\s]+`), `~`},
}

func sanitizeSelfTestText(s string, maxRunes int) string {
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\t", " ")
	for _, r := range selfTestRedactors {
		s = r.re.ReplaceAllString(s, r.repl)
	}
	var b strings.Builder
	lastSpace := false
	count := 0
	truncated := false
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			r = ' '
		}
		if r == ' ' {
			if lastSpace {
				continue
			}
			lastSpace = true
		} else {
			lastSpace = false
		}
		if maxRunes > 0 && count >= maxRunes {
			truncated = true
			break
		}
		b.WriteRune(r)
		count++
	}
	out := strings.TrimSpace(b.String())
	if truncated {
		out += "..."
	}
	return out
}

// sendSelfTestResult enforces the configured response frame size limit. If the
// report does not fit, it is replaced with a small structured error (never a
// truncated/partial success).
func (sess *session) sendSelfTestResult(requestID string, res contract.SelfTestResponse) error {
	msg, err := contract.NewMessage(contract.KindSelfTestResult, requestID, res)
	if err != nil {
		return err
	}
	b, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	if len(b) > sess.srv.cfg.MaxFrameBytes {
		res = selfTestErrorResponse(requestID, sess.srv.cfg.ServerProfile.Backend,
			contract.NewError(CodeSelfTestResponseTooLarge, "selftest response exceeds frame limit"))
		msg, err = contract.NewMessage(contract.KindSelfTestResult, requestID, res)
		if err != nil {
			return err
		}
		b, err = json.Marshal(msg)
		if err != nil {
			return err
		}
	}
	_ = sess.stream.SetWriteDeadline(time.Now().Add(sess.srv.cfg.WriteTimeout))
	return contract.WriteFrame(sess.stream, b)
}
