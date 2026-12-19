package controlpipe

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/chenys101/pieqi/sandboxd/contract"
)

func TestBuildSelfTestResponsePositiveAndSanitization(t *testing.T) {
	now := time.Date(2026, 12, 16, 12, 0, 0, 123456789, time.UTC).Format(time.RFC3339Nano)
	cfg := Config{
		ServerProfile: contract.ServerProfile{Backend: "cfg-backend"},
		MaxFrameBytes: 64 * 1024,
	}
	req := contract.SelfTestRequest{
		RequestID: "st-1", TimeoutMS: 1000,
		Capabilities: []contract.FeatureFlag{contract.FeatureDenyRead},
	}
	rep := SelfTestReport{
		ReportVersion: "doctor-0.1.0 token=secretversion",
		Backend:       "fake Bearer backendsecret123",
		CheckedAt:     now,
		Items: []contract.SelfTestItem{
			{
				Name: "probe.ok", Kind: contract.SelfTestKindPositive, Required: true,
				Status: contract.SelfTestPass, CheckedAt: now,
				Evidence: `token=supersecret C:\Users\alice\secret PIEQI_TOKEN=xyz Bearer abcdef123456`,
			},
			{
				Name: "acl.secret_read_denied", Kind: contract.SelfTestKindACLDeny,
				Capability: contract.FeatureDenyRead, Required: true,
				Status: contract.SelfTestPass, Evidence: "read secret exit=1 leaked=false",
				DenialSource: contract.DenialSourceToolBestEffort, CheckedAt: now,
			},
		},
	}
	resp := buildSelfTestResponse(cfg, req, rep, 7)
	if werr := contract.ValidateSelfTestResponse(resp); werr != nil {
		t.Fatalf("valid built response rejected: %v", werr)
	}
	if !resp.OK || resp.RequestID != "st-1" || resp.ContractVersion != contract.ContractVersion {
		t.Fatalf("response header = %+v", resp)
	}
	if resp.Backend == "" || !strings.Contains(resp.Backend, "[REDACTED]") {
		t.Fatalf("backend not sanitized: %q", resp.Backend)
	}
	if !strings.Contains(resp.ReportVersion, "[REDACTED]") || strings.Contains(resp.ReportVersion, "secretversion") {
		t.Fatalf("report_version not sanitized: %q", resp.ReportVersion)
	}
	if resp.CheckedAt != now || resp.DurationMS != 7 {
		t.Fatalf("metadata checked_at=%q duration=%d", resp.CheckedAt, resp.DurationMS)
	}
	if resp.Summary == nil || resp.Summary.Total != 2 || resp.Summary.Passed != 2 ||
		resp.Summary.RequiredTotal != 2 || resp.Summary.RequiredFailed != 0 {
		t.Fatalf("summary = %+v", resp.Summary)
	}
	if len(resp.Capabilities) != 1 || resp.Capabilities[0] != contract.FeatureDenyRead {
		t.Fatalf("capabilities = %+v", resp.Capabilities)
	}
	ev := resp.Items[0].Evidence
	if strings.Contains(ev, "supersecret") || strings.Contains(ev, "PIEQI_TOKEN=xyz") ||
		strings.Contains(ev, "abcdef123456") || strings.Contains(ev, `C:\Users\alice`) {
		t.Fatalf("evidence leaked secret: %q", ev)
	}
	if !strings.Contains(ev, "%USERPROFILE%") || !strings.Contains(ev, "[REDACTED]") {
		t.Fatalf("evidence missing redaction markers: %q", ev)
	}
	raw, err := json.Marshal(resp)
	if err != nil {
		t.Fatalf("marshal response: %v", err)
	}
	for _, secret := range []string{"supersecret", "secretversion", "backendsecret123", "PIEQI_TOKEN=xyz", "alice"} {
		if strings.Contains(string(raw), secret) {
			t.Fatalf("encoded response leaked %q: %s", secret, raw)
		}
	}
}

func TestBuildSelfTestResponseFailClosedCases(t *testing.T) {
	cfg := Config{
		ServerProfile: contract.ServerProfile{Backend: "cfg-backend"},
		MaxFrameBytes: 64 * 1024,
	}
	baseItem := contract.SelfTestItem{
		Name: "probe.ok", Kind: contract.SelfTestKindPositive, Required: true,
		Status: contract.SelfTestPass, Evidence: "ok",
	}
	t.Run("required_fail", func(t *testing.T) {
		failed := baseItem
		failed.Status = contract.SelfTestFail
		resp := buildSelfTestResponse(cfg, contract.SelfTestRequest{RequestID: "st-f"}, SelfTestReport{
			CheckedAt: time.Now().UTC().Format(time.RFC3339Nano),
			Items:     []contract.SelfTestItem{failed},
		}, 1)
		if resp.OK || resp.Error == nil || resp.Error.Code != contract.CodeSelfTestFailed {
			t.Fatalf("required fail response = %+v", resp)
		}
		if len(resp.Items) != 1 || resp.Summary == nil || resp.Summary.RequiredFailed != 1 {
			t.Fatalf("required fail items/summary = %+v %+v", resp.Items, resp.Summary)
		}
		if len(resp.Capabilities) != 0 {
			t.Fatalf("failed response must not claim capabilities: %+v", resp.Capabilities)
		}
	})
	t.Run("empty_report", func(t *testing.T) {
		resp := buildSelfTestResponse(cfg, contract.SelfTestRequest{RequestID: "st-e"}, SelfTestReport{}, 0)
		if resp.OK || resp.Error == nil || resp.Error.Code != contract.CodeSelfTestFailed {
			t.Fatalf("empty report response = %+v", resp)
		}
		if resp.CheckedAt == "" {
			t.Fatal("empty report must still carry a checked_at timestamp")
		}
	})
	t.Run("capability_unbacked", func(t *testing.T) {
		req := contract.SelfTestRequest{
			RequestID: "st-cap", Capabilities: []contract.FeatureFlag{contract.FeatureExecStreaming},
		}
		resp := buildSelfTestResponse(cfg, req, SelfTestReport{
			CheckedAt: time.Now().UTC().Format(time.RFC3339Nano),
			Items:     []contract.SelfTestItem{baseItem},
		}, 1)
		if resp.OK || resp.Error == nil || resp.Error.Code != contract.CodeCapabilityUnverified {
			t.Fatalf("unbacked capability response = %+v", resp)
		}
		if len(resp.Capabilities) != 0 {
			t.Fatalf("unbacked capability leaked into response: %+v", resp.Capabilities)
		}
	})
	t.Run("acl_denial_fake_os_source", func(t *testing.T) {
		bad := baseItem
		bad.Kind = contract.SelfTestKindACLDeny
		bad.DenialSource = contract.DenialSourceWindowsAudit
		resp := buildSelfTestResponse(cfg, contract.SelfTestRequest{RequestID: "st-acl"}, SelfTestReport{
			CheckedAt: time.Now().UTC().Format(time.RFC3339Nano),
			Items:     []contract.SelfTestItem{bad},
		}, 1)
		if resp.OK || resp.Error == nil || resp.Error.Code != contract.CodeInvalidDenialSource {
			t.Fatalf("fake OS source response = %+v", resp)
		}
	})
	t.Run("too_many_items", func(t *testing.T) {
		items := make([]contract.SelfTestItem, MaxSelfTestItems+1)
		for i := range items {
			items[i] = baseItem
		}
		resp := buildSelfTestResponse(cfg, contract.SelfTestRequest{RequestID: "st-many"}, SelfTestReport{
			CheckedAt: time.Now().UTC().Format(time.RFC3339Nano),
			Items:     items,
		}, 1)
		if resp.OK || resp.Error == nil || resp.Error.Code != CodeSelfTestResponseTooLarge {
			t.Fatalf("too many items response = %+v", resp)
		}
	})
	t.Run("optional_filtered_by_default", func(t *testing.T) {
		optional := baseItem
		optional.Name = "optional.probe"
		optional.Required = false
		resp := buildSelfTestResponse(cfg, contract.SelfTestRequest{RequestID: "st-opt"}, SelfTestReport{
			CheckedAt: time.Now().UTC().Format(time.RFC3339Nano),
			Items:     []contract.SelfTestItem{optional},
		}, 1)
		if resp.OK || resp.Error == nil || resp.Error.Code != contract.CodeSelfTestFailed {
			t.Fatalf("only optional item without include_optional = %+v", resp)
		}
		resp = buildSelfTestResponse(cfg, contract.SelfTestRequest{RequestID: "st-opt", IncludeOptional: true}, SelfTestReport{
			CheckedAt: time.Now().UTC().Format(time.RFC3339Nano),
			Items:     []contract.SelfTestItem{optional},
		}, 1)
		if !resp.OK || len(resp.Items) != 1 || resp.Summary == nil || resp.Summary.Total != 1 {
			t.Fatalf("include_optional response = %+v", resp)
		}
	})
	t.Run("invalid_timestamp_and_unknown_capability", func(t *testing.T) {
		bad := baseItem
		bad.Capability = contract.FeatureFlag("unknown_cap token=leak")
		resp := buildSelfTestResponse(cfg, contract.SelfTestRequest{RequestID: "st-badcap"}, SelfTestReport{
			CheckedAt: "not-a-time",
			Items:     []contract.SelfTestItem{bad},
		}, 1)
		if resp.OK || resp.Error == nil || resp.Error.Code != contract.CodeUnsupportedFeature {
			t.Fatalf("unknown capability response = %+v", resp)
		}
		if strings.Contains(resp.Error.Message, "token=leak") {
			t.Fatalf("error message leaked capability text: %q", resp.Error.Message)
		}
		if _, err := time.Parse(time.RFC3339Nano, resp.CheckedAt); err != nil {
			t.Fatalf("invalid provider timestamp not replaced: %q", resp.CheckedAt)
		}
	})
}
