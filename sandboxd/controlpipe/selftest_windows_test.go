//go:build windows

package controlpipe

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chenys101/pieqi/sandboxd/contract"
)

type fakeSelfTestProvider struct {
	fn func(ctx context.Context, req contract.SelfTestRequest) (SelfTestReport, error)
}

func (p fakeSelfTestProvider) RunSelfTest(ctx context.Context, req contract.SelfTestRequest) (SelfTestReport, error) {
	return p.fn(ctx, req)
}

func selfTestOKReport() SelfTestReport {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	return SelfTestReport{
		ReportVersion: "doctor-0.1.0",
		Backend:       "fake-backend",
		CheckedAt:     now,
		Items: []contract.SelfTestItem{
			{
				Name: "probe.ok", Kind: contract.SelfTestKindPositive,
				Required: true, Status: contract.SelfTestPass,
				Evidence: "positive probe exit=0", CheckedAt: now,
			},
			{
				Name: "acl.secret_read_denied", Kind: contract.SelfTestKindACLDeny,
				Capability: contract.FeatureDenyRead, Required: true,
				Status: contract.SelfTestPass, Evidence: "read secret exit=1 leaked=false",
				DenialSource: contract.DenialSourceToolBestEffort, CheckedAt: now,
			},
		},
	}
}

func TestWindowsSelfTestInjectedProviderPositive(t *testing.T) {
	var gotReq contract.SelfTestRequest
	var gotCtxErr error
	provider := fakeSelfTestProvider{fn: func(ctx context.Context, req contract.SelfTestRequest) (SelfTestReport, error) {
		gotReq = req
		gotCtxErr = ctx.Err()
		return selfTestOKReport(), nil
	}}
	srv, _ := newTestServer(t, func(cfg *Config) {
		cfg.SelfTestProvider = provider
		cfg.SelfTestTimeout = 2 * time.Second
	})
	c := dialTest(t, srv.PipeName())
	if r := c.hello("h-st-pos"); !r.OK {
		t.Fatalf("hello failed: %+v", r)
	}
	c.sendMsg(contract.KindSelfTest, "st-pos", contract.SelfTestRequest{
		RequestID: "st-pos", TimeoutMS: 1000,
		Capabilities: []contract.FeatureFlag{contract.FeatureDenyRead},
	})
	msg := c.readMessage()
	if msg.Kind != contract.KindSelfTestResult {
		t.Fatalf("selftest result kind = %q", msg.Kind)
	}
	if msg.Error != nil {
		t.Fatalf("selftest top-level error = %+v", msg.Error)
	}
	resp := decodePayload[contract.SelfTestResponse](t, msg)
	if werr := contract.ValidateSelfTestResponse(resp); werr != nil {
		t.Fatalf("selftest response invalid: %v", werr)
	}
	if !resp.OK || resp.RequestID != "st-pos" || resp.ContractVersion != contract.ContractVersion {
		t.Fatalf("selftest response header = %+v", resp)
	}
	if resp.Backend != "fake-backend" || resp.ReportVersion != "doctor-0.1.0" || resp.CheckedAt == "" {
		t.Fatalf("selftest report metadata = %+v", resp)
	}
	if _, err := time.Parse(time.RFC3339Nano, resp.CheckedAt); err != nil {
		t.Fatalf("checked_at not RFC3339: %q", resp.CheckedAt)
	}
	if resp.Summary == nil || resp.Summary.Total != 2 || resp.Summary.Passed != 2 ||
		resp.Summary.RequiredTotal != 2 || resp.Summary.RequiredFailed != 0 {
		t.Fatalf("selftest summary = %+v", resp.Summary)
	}
	if len(resp.Capabilities) != 1 || resp.Capabilities[0] != contract.FeatureDenyRead {
		t.Fatalf("selftest capabilities = %+v", resp.Capabilities)
	}
	if gotReq.RequestID != "st-pos" || len(gotReq.Capabilities) != 1 || gotReq.TimeoutMS != 1000 {
		t.Fatalf("provider request = %+v", gotReq)
	}
	if gotCtxErr != nil {
		t.Fatalf("provider ctx error at invocation = %v", gotCtxErr)
	}
	// Session remains usable after selftest.
	c.sendMsg(contract.KindInfo, "info-after-st", InfoRequest{})
	infoMsg := c.readMessage()
	if infoMsg.Error != nil {
		t.Fatalf("info after selftest error = %v", infoMsg.Error)
	}
	if info := decodePayload[InfoResult](t, infoMsg); !info.OK {
		t.Fatalf("info after selftest = %+v", info)
	}
}

func TestWindowsSelfTestResponseRedactionAndSizeLimit(t *testing.T) {
	t.Run("redaction", func(t *testing.T) {
		provider := fakeSelfTestProvider{fn: func(context.Context, contract.SelfTestRequest) (SelfTestReport, error) {
			rep := selfTestOKReport()
			rep.ReportVersion = "doctor token=versionsecret"
			rep.Backend = "fake Bearer backendsecret123"
			rep.Items[0].Evidence = "token=evidence secret PIEQI_TOKEN=pieqisecret Bearer bearer123456"
			return rep, nil
		}}
		srv, _ := newTestServer(t, func(cfg *Config) { cfg.SelfTestProvider = provider })
		c := dialTest(t, srv.PipeName())
		if r := c.hello("h-st-red"); !r.OK {
			t.Fatalf("hello failed: %+v", r)
		}
		c.sendMsg(contract.KindSelfTest, "st-red", contract.SelfTestRequest{RequestID: "st-red"})
		msg := c.readMessage()
		resp := decodePayload[contract.SelfTestResponse](t, msg)
		if !resp.OK {
			t.Fatalf("redacted selftest failed: %+v", resp)
		}
		raw := string(msg.Payload)
		for _, secret := range []string{"versionsecret", "backendsecret123", "evidence secret", "pieqisecret", "bearer123456"} {
			if strings.Contains(raw, secret) {
				t.Fatalf("wire response leaked %q: %s", secret, raw)
			}
		}
		if !strings.Contains(raw, "[REDACTED]") {
			t.Fatalf("wire response has no redaction marker: %s", raw)
		}
	})
	t.Run("response_size_limit", func(t *testing.T) {
		provider := fakeSelfTestProvider{fn: func(context.Context, contract.SelfTestRequest) (SelfTestReport, error) {
			now := time.Now().UTC().Format(time.RFC3339Nano)
			rep := SelfTestReport{ReportVersion: "v1", CheckedAt: now}
			for i := 0; i < 10; i++ {
				rep.Items = append(rep.Items, contract.SelfTestItem{
					Name: "probe.large", Kind: contract.SelfTestKindPositive,
					Required: true, Status: contract.SelfTestPass,
					Evidence: strings.Repeat("evidence-", 12), CheckedAt: now,
				})
			}
			return rep, nil
		}}
		srv, _ := newTestServer(t, func(cfg *Config) {
			cfg.MaxFrameBytes = 900
			cfg.SelfTestProvider = provider
		})
		c := dialTest(t, srv.PipeName())
		if r := c.hello("h-st-big"); !r.OK {
			t.Fatalf("hello failed: %+v", r)
		}
		c.sendMsg(contract.KindSelfTest, "st-big", contract.SelfTestRequest{RequestID: "st-big"})
		msg := c.readMessage()
		resp := decodePayload[contract.SelfTestResponse](t, msg)
		if resp.OK || resp.Error == nil || resp.Error.Code != CodeSelfTestResponseTooLarge {
			t.Fatalf("oversize response = %+v", resp)
		}
		if len(msg.Payload) > 900 {
			t.Fatalf("error response still exceeds frame limit: %d", len(msg.Payload))
		}
		// Session remains usable after a rejected oversize report.
		c.sendMsg(contract.KindInfo, "info-after-big", InfoRequest{})
		if after := c.readMessage(); after.Error != nil {
			t.Fatalf("info after oversize error = %v", after.Error)
		}
	})
}

func TestWindowsSelfTestValidationRejectionsAndDuplicate(t *testing.T) {
	t.Run("handshake_required", func(t *testing.T) {
		srv, _ := newTestServer(t, func(cfg *Config) {
			cfg.SelfTestProvider = fakeSelfTestProvider{fn: func(context.Context, contract.SelfTestRequest) (SelfTestReport, error) {
				t.Fatal("provider must not be called before handshake")
				return SelfTestReport{}, nil
			}}
		})
		c := dialTest(t, srv.PipeName())
		c.sendMsg(contract.KindSelfTest, "st-early", contract.SelfTestRequest{RequestID: "st-early"})
		msg := c.readMessage()
		if msg.Error == nil || msg.Error.Code != CodeHandshakeRequired {
			t.Fatalf("selftest before hello error = %v", msg.Error)
		}
		c.expectClosed()
	})
	t.Run("handshake_version_incompatible", func(t *testing.T) {
		srv, _ := newTestServer(t, nil)
		c := dialTest(t, srv.PipeName())
		c.sendMsg(contract.KindHello, "h-ver", contract.HelloRequest{
			RequestID: "h-ver", Versions: contract.VersionRange{Min: 3, Max: 3},
		})
		msg := c.readMessage()
		if msg.Kind != contract.KindHelloResult || msg.Error != nil {
			t.Fatalf("version mismatch envelope kind=%q err=%v", msg.Kind, msg.Error)
		}
		h := decodePayload[contract.HelloResponse](t, msg)
		if h.OK || h.Error == nil || h.Error.Code != contract.CodeVersionIncompatible {
			t.Fatalf("version mismatch hello = %+v", h)
		}
		c.expectClosed()
	})

	var calls atomic.Int32
	srv, _ := newTestServer(t, func(cfg *Config) {
		cfg.SelfTestProvider = fakeSelfTestProvider{fn: func(context.Context, contract.SelfTestRequest) (SelfTestReport, error) {
			calls.Add(1)
			return selfTestOKReport(), nil
		}}
	})
	c := dialTest(t, srv.PipeName())
	if r := c.hello("h-st-val"); !r.OK {
		t.Fatalf("hello failed: %+v", r)
	}
	// Strict payload rejects arbitrary client command/path fields and never calls provider.
	c.sendMessage(contract.Message{
		ContractVersion: contract.ContractVersion,
		RequestID:       "st-cmd",
		Kind:            contract.KindSelfTest,
		Payload:         []byte(`{"request_id":"st-cmd","timeout_ms":1000,"command":["calc"]}`),
	})
	badField := decodePayload[contract.SelfTestResponse](t, c.readMessage())
	if badField.OK || badField.Error == nil || badField.Error.Code != contract.CodeProtocolError {
		t.Fatalf("strict selftest payload = %+v", badField)
	}
	if calls.Load() != 0 {
		t.Fatalf("provider called for invalid payload: %d", calls.Load())
	}
	// Request id mismatch in payload.
	c.sendMsg(contract.KindSelfTest, "st-mis", contract.SelfTestRequest{RequestID: "other"})
	if r := decodePayload[contract.SelfTestResponse](t, c.readMessage()); r.OK || r.Error == nil || r.Error.Code != contract.CodeInvalidRequest {
		t.Fatalf("request_id mismatch = %+v", r)
	}
	// Unknown capability.
	c.sendMsg(contract.KindSelfTest, "st-cap", contract.SelfTestRequest{
		RequestID: "st-cap", Capabilities: []contract.FeatureFlag{"unknown_cap"},
	})
	if r := decodePayload[contract.SelfTestResponse](t, c.readMessage()); r.OK || r.Error == nil || r.Error.Code != contract.CodeUnsupportedFeature {
		t.Fatalf("unknown capability = %+v", r)
	}
	// Negative timeout_ms.
	c.sendMsg(contract.KindSelfTest, "st-neg", contract.SelfTestRequest{RequestID: "st-neg", TimeoutMS: -1})
	if r := decodePayload[contract.SelfTestResponse](t, c.readMessage()); r.OK || r.Error == nil || r.Error.Code != contract.CodeInvalidRequest {
		t.Fatalf("negative timeout = %+v", r)
	}
	if calls.Load() != 0 {
		t.Fatalf("provider called for rejected requests: %d", calls.Load())
	}
	// Valid selftest, then duplicate request id rejected without re-calling provider.
	c.sendMsg(contract.KindSelfTest, "st-dup", contract.SelfTestRequest{RequestID: "st-dup"})
	if r := decodePayload[contract.SelfTestResponse](t, c.readMessage()); !r.OK {
		t.Fatalf("valid selftest = %+v", r)
	}
	if calls.Load() != 1 {
		t.Fatalf("provider calls after valid selftest = %d", calls.Load())
	}
	c.sendMsg(contract.KindSelfTest, "st-dup", contract.SelfTestRequest{RequestID: "st-dup"})
	dup := c.readMessage()
	if dup.Error == nil || dup.Error.Code != CodeDuplicateRequest {
		t.Fatalf("duplicate selftest error = %v", dup.Error)
	}
	if calls.Load() != 1 {
		t.Fatalf("provider called for duplicate request: %d", calls.Load())
	}
	c.sendMsg(contract.KindInfo, "info-after-val", InfoRequest{})
	if after := c.readMessage(); after.Error != nil {
		t.Fatalf("session usable after validation errors: %v", after.Error)
	}

	// Envelope contract_version mismatch on selftest closes with version_incompatible.
	c2 := dialTest(t, srv.PipeName())
	if r := c2.hello("h-st-env"); !r.OK {
		t.Fatalf("hello c2 failed: %+v", r)
	}
	sendUnvalidatedJSON(t, c2, contract.Message{
		ContractVersion: 2, RequestID: "st-env-ver", Kind: contract.KindSelfTest,
	})
	envMsg := c2.readMessage()
	if envMsg.Error == nil || envMsg.Error.Code != contract.CodeVersionIncompatible {
		t.Fatalf("selftest envelope version error = %v", envMsg.Error)
	}
	c2.expectClosed()
}

func TestWindowsSelfTestProviderErrorTimeoutAndCancel(t *testing.T) {
	t.Run("provider_error_hides_details", func(t *testing.T) {
		provider := fakeSelfTestProvider{fn: func(context.Context, contract.SelfTestRequest) (SelfTestReport, error) {
			return SelfTestReport{}, errors.New("boom PIEQI_TOKEN=supersecretvalue token=leakme")
		}}
		srv, _ := newTestServer(t, func(cfg *Config) { cfg.SelfTestProvider = provider })
		c := dialTest(t, srv.PipeName())
		if r := c.hello("h-st-err"); !r.OK {
			t.Fatalf("hello failed: %+v", r)
		}
		c.sendMsg(contract.KindSelfTest, "st-err", contract.SelfTestRequest{RequestID: "st-err"})
		msg := c.readMessage()
		resp := decodePayload[contract.SelfTestResponse](t, msg)
		if resp.OK || resp.Error == nil || resp.Error.Code != contract.CodeSelfTestFailed {
			t.Fatalf("provider error response = %+v", resp)
		}
		if strings.Contains(string(msg.Payload), "supersecretvalue") || strings.Contains(string(msg.Payload), "leakme") {
			t.Fatalf("provider error leaked details: %s", msg.Payload)
		}
		if resp.Error.Message != "selftest provider failed" {
			t.Fatalf("provider error message not generic: %q", resp.Error.Message)
		}
		c.sendMsg(contract.KindInfo, "info-after-err", InfoRequest{})
		if after := c.readMessage(); after.Error != nil {
			t.Fatalf("session usable after provider error: %v", after.Error)
		}
	})
	t.Run("provider_panic", func(t *testing.T) {
		provider := fakeSelfTestProvider{fn: func(context.Context, contract.SelfTestRequest) (SelfTestReport, error) {
			panic("provider boom")
		}}
		srv, _ := newTestServer(t, func(cfg *Config) { cfg.SelfTestProvider = provider })
		c := dialTest(t, srv.PipeName())
		if r := c.hello("h-st-panic"); !r.OK {
			t.Fatalf("hello failed: %+v", r)
		}
		c.sendMsg(contract.KindSelfTest, "st-panic", contract.SelfTestRequest{RequestID: "st-panic"})
		resp := decodePayload[contract.SelfTestResponse](t, c.readMessage())
		if resp.OK || resp.Error == nil || resp.Error.Code != contract.CodeSelfTestFailed {
			t.Fatalf("provider panic response = %+v", resp)
		}
	})
	t.Run("provider_returns_canceled", func(t *testing.T) {
		provider := fakeSelfTestProvider{fn: func(context.Context, contract.SelfTestRequest) (SelfTestReport, error) {
			return SelfTestReport{}, context.Canceled
		}}
		srv, _ := newTestServer(t, func(cfg *Config) { cfg.SelfTestProvider = provider })
		c := dialTest(t, srv.PipeName())
		if r := c.hello("h-st-cancel"); !r.OK {
			t.Fatalf("hello failed: %+v", r)
		}
		c.sendMsg(contract.KindSelfTest, "st-cancel", contract.SelfTestRequest{RequestID: "st-cancel"})
		resp := decodePayload[contract.SelfTestResponse](t, c.readMessage())
		if resp.OK || resp.Error == nil || resp.Error.Code != CodeSelfTestCanceled {
			t.Fatalf("provider canceled response = %+v", resp)
		}
	})
	t.Run("timeout_cooperative", func(t *testing.T) {
		provider := fakeSelfTestProvider{fn: func(ctx context.Context, _ contract.SelfTestRequest) (SelfTestReport, error) {
			<-ctx.Done()
			return SelfTestReport{}, ctx.Err()
		}}
		srv, _ := newTestServer(t, func(cfg *Config) {
			cfg.SelfTestProvider = provider
			cfg.SelfTestTimeout = 5 * time.Second
		})
		c := dialTest(t, srv.PipeName())
		if r := c.hello("h-st-to"); !r.OK {
			t.Fatalf("hello failed: %+v", r)
		}
		start := time.Now()
		c.sendMsg(contract.KindSelfTest, "st-to", contract.SelfTestRequest{RequestID: "st-to", TimeoutMS: 60})
		resp := decodePayload[contract.SelfTestResponse](t, c.readMessage())
		if resp.OK || resp.Error == nil || resp.Error.Code != CodeSelfTestTimeout {
			t.Fatalf("timeout response = %+v", resp)
		}
		if elapsed := time.Since(start); elapsed > 2*time.Second {
			t.Fatalf("timeout took too long: %s", elapsed)
		}
		c.sendMsg(contract.KindInfo, "info-after-to", InfoRequest{})
		if after := c.readMessage(); after.Error != nil {
			t.Fatalf("session usable after timeout: %v", after.Error)
		}
	})
	t.Run("timeout_provider_ignores_ctx", func(t *testing.T) {
		started := make(chan struct{})
		release := make(chan struct{})
		done := make(chan struct{})
		provider := fakeSelfTestProvider{fn: func(context.Context, contract.SelfTestRequest) (SelfTestReport, error) {
			close(started)
			<-release
			close(done)
			return SelfTestReport{}, errors.New("late")
		}}
		srv, _ := newTestServer(t, func(cfg *Config) {
			cfg.SelfTestProvider = provider
			cfg.SelfTestTimeout = 5 * time.Second
		})
		c := dialTest(t, srv.PipeName())
		if r := c.hello("h-st-to2"); !r.OK {
			t.Fatalf("hello failed: %+v", r)
		}
		c.sendMsg(contract.KindSelfTest, "st-to2", contract.SelfTestRequest{RequestID: "st-to2", TimeoutMS: 60})
		<-started
		resp := decodePayload[contract.SelfTestResponse](t, c.readMessage())
		if resp.OK || resp.Error == nil || resp.Error.Code != CodeSelfTestTimeout {
			t.Fatalf("uncooperative timeout response = %+v", resp)
		}
		close(release)
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("provider goroutine did not unwind after release")
		}
	})
	t.Run("request_timeout_cannot_extend_server_cap", func(t *testing.T) {
		provider := fakeSelfTestProvider{fn: func(ctx context.Context, _ contract.SelfTestRequest) (SelfTestReport, error) {
			<-ctx.Done()
			return SelfTestReport{}, ctx.Err()
		}}
		srv, _ := newTestServer(t, func(cfg *Config) {
			cfg.SelfTestProvider = provider
			cfg.SelfTestTimeout = 80 * time.Millisecond
		})
		c := dialTest(t, srv.PipeName())
		if r := c.hello("h-st-cap"); !r.OK {
			t.Fatalf("hello failed: %+v", r)
		}
		start := time.Now()
		c.sendMsg(contract.KindSelfTest, "st-cap-to", contract.SelfTestRequest{RequestID: "st-cap-to", TimeoutMS: 60000})
		resp := decodePayload[contract.SelfTestResponse](t, c.readMessage())
		if resp.OK || resp.Error == nil || resp.Error.Code != CodeSelfTestTimeout {
			t.Fatalf("server cap timeout response = %+v", resp)
		}
		if elapsed := time.Since(start); elapsed > 2*time.Second {
			t.Fatalf("server timeout cap not enforced: %s", elapsed)
		}
	})
}

func TestWindowsSelfTestShutdownCancelsInFlight(t *testing.T) {
	started := make(chan struct{})
	canceled := make(chan error, 1)
	provider := fakeSelfTestProvider{fn: func(ctx context.Context, _ contract.SelfTestRequest) (SelfTestReport, error) {
		close(started)
		<-ctx.Done()
		canceled <- ctx.Err()
		return SelfTestReport{}, ctx.Err()
	}}
	srv, _ := newTestServer(t, func(cfg *Config) {
		cfg.SelfTestProvider = provider
		cfg.SelfTestTimeout = 5 * time.Second
	})
	c := dialTest(t, srv.PipeName())
	if r := c.hello("h-st-shutdown"); !r.OK {
		t.Fatalf("hello failed: %+v", r)
	}
	c.sendMsg(contract.KindSelfTest, "st-shutdown", contract.SelfTestRequest{RequestID: "st-shutdown"})
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("provider did not start")
	}
	stopDone := make(chan error, 1)
	go func() { stopDone <- srv.Stop() }()
	select {
	case err := <-stopDone:
		if err != nil {
			t.Fatalf("Stop: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Stop hung with in-flight selftest")
	}
	select {
	case err := <-canceled:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("in-flight provider ctx err = %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("in-flight selftest was not canceled by shutdown")
	}
	c.expectClosed()
}

func TestWindowsSelfTestDoesNotBlockOthersAndKeepsConcurrencyLimit(t *testing.T) {
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	provider := fakeSelfTestProvider{fn: func(ctx context.Context, _ contract.SelfTestRequest) (SelfTestReport, error) {
		select {
		case started <- struct{}{}:
		default:
		}
		select {
		case <-release:
			return selfTestOKReport(), nil
		case <-ctx.Done():
			return SelfTestReport{}, ctx.Err()
		}
	}}
	srv, _ := newTestServer(t, func(cfg *Config) {
		cfg.MaxConnections = 2
		cfg.SelfTestProvider = provider
		cfg.SelfTestTimeout = 5 * time.Second
	})
	c1 := dialTest(t, srv.PipeName())
	if r := c1.hello("h-st-c1"); !r.OK {
		t.Fatalf("c1 hello failed: %+v", r)
	}
	c1.sendMsg(contract.KindSelfTest, "st-slow", contract.SelfTestRequest{RequestID: "st-slow"})
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("selftest provider did not start")
	}
	// While c1's selftest is in flight, a second connection still works.
	c2 := dialTest(t, srv.PipeName())
	if r := c2.hello("h-st-c2"); !r.OK {
		t.Fatalf("c2 hello failed: %+v", r)
	}
	c2.sendMsg(contract.KindInfo, "info-while-st", InfoRequest{})
	infoMsg := c2.readMessage()
	if infoMsg.Error != nil {
		t.Fatalf("info while selftest in flight error = %v", infoMsg.Error)
	}
	if info := decodePayload[InfoResult](t, infoMsg); !info.OK {
		t.Fatalf("info while selftest in flight = %+v", info)
	}
	waitFor(t, 2*time.Second, func() bool { return srv.ActiveConnections() == 2 }, "two active connections")
	// Connection limit still enforced while selftest runs.
	c3 := dialTest(t, srv.PipeName())
	if msg := c3.readMessage(); msg.Error == nil || msg.Error.Code != CodeTooManyConnections {
		t.Fatalf("over-limit response error = %v", msg.Error)
	}
	c3.expectClosed()

	close(release)
	resp := decodePayload[contract.SelfTestResponse](t, c1.readMessage())
	if !resp.OK || resp.RequestID != "st-slow" {
		t.Fatalf("c1 selftest result = %+v", resp)
	}
	// Same-session duplicate request_id semantics still apply.
	c1.sendMsg(contract.KindSelfTest, "st-slow", contract.SelfTestRequest{RequestID: "st-slow"})
	if dup := c1.readMessage(); dup.Error == nil || dup.Error.Code != CodeDuplicateRequest {
		t.Fatalf("c1 duplicate selftest error = %v", dup.Error)
	}
}
