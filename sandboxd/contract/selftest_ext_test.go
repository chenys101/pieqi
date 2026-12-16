package contract

import (
	"encoding/json"
	"testing"
	"time"
)

func TestSelfTestResponseMetadataRoundTripAndValidation(t *testing.T) {
	now := time.Date(2026, 12, 16, 12, 0, 0, 123456789, time.UTC)
	resp := SelfTestResponse{
		RequestID: "st-meta", OK: true, ContractVersion: ContractVersion, Backend: "fake",
		ReportVersion: "doctor-0.1.0", CheckedAt: now.Format(time.RFC3339Nano), DurationMS: 12,
		Summary: &SelfTestSummary{Total: 1, Passed: 1, RequiredTotal: 1},
		Items: []SelfTestItem{{
			Name: "probe.ok", Kind: SelfTestKindPositive, Required: true,
			Status: SelfTestPass, Evidence: "ok",
		}},
	}
	if werr := ValidateSelfTestResponse(resp); werr != nil {
		t.Fatalf("valid response with metadata rejected: %v", werr)
	}
	raw, err := json.Marshal(resp)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var decoded SelfTestResponse
	if err := DecodeStrictJSON(raw, &decoded); err != nil {
		t.Fatalf("strict decode with metadata: %v", err)
	}
	if decoded.ReportVersion != "doctor-0.1.0" || decoded.Summary == nil || decoded.Summary.Passed != 1 {
		t.Fatalf("metadata lost: %+v", decoded)
	}
	bad := resp
	bad.CheckedAt = "not-a-time"
	if werr := ValidateSelfTestResponse(bad); werr == nil || werr.Code != CodeInvalidRequest {
		t.Fatalf("bad checked_at = %v", werr)
	}
	badSummary := resp
	badSummary.Summary = &SelfTestSummary{Total: 2, Passed: 1, RequiredTotal: 1}
	if werr := ValidateSelfTestResponse(badSummary); werr == nil || werr.Code != CodeInvalidRequest {
		t.Fatalf("bad summary = %v", werr)
	}
	negDuration := resp
	negDuration.DurationMS = -1
	if werr := ValidateSelfTestResponse(negDuration); werr == nil || werr.Code != CodeInvalidRequest {
		t.Fatalf("negative duration = %v", werr)
	}
}
