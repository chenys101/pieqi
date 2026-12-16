package controlpipe

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/chenys101/pieqi/sandboxd/contract"
	"github.com/chenys101/pieqi/sandboxd/doctor"
)

func TestDoctorSelfTestProviderMapsMemoryReport(t *testing.T) {
	now := time.Date(2026, 12, 16, 13, 0, 0, 5, time.UTC)
	called := false
	runner := DoctorRunnerFunc(func(_ context.Context) (doctor.Report, error) {
		called = true
		return doctor.Report{
			DoctorVersion:   doctor.DoctorVersion,
			ContractVersion: contract.ContractVersion,
			Backend:         "srt-win",
			CheckedAt:       now,
			DurationMS:      42,
			Health:          doctor.HealthHealthy,
			Checks: []doctor.CheckResult{
				{
					Name: doctor.ProbeBackendAvailable, Kind: doctor.KindPositive,
					Required: true, Status: doctor.StatusPass,
					Evidence: "backend_status exit=0 principal=present", CheckedAt: now,
				},
				{
					Name: doctor.ProbeACLSecretReadDenied, Kind: doctor.KindACLDeny,
					Required: true, Capability: contract.FeatureDenyRead,
					Status: doctor.StatusPass, Evidence: "sandbox_read_secret exit=1 leaked=false",
					DenialSource: contract.DenialSourceToolBestEffort, CheckedAt: now,
				},
			},
		}, nil
	})
	p := NewDoctorSelfTestProvider(runner)
	req := contract.SelfTestRequest{RequestID: "st-adapter", TimeoutMS: 1000}
	rep, err := p.RunSelfTest(context.Background(), req)
	if err != nil {
		t.Fatalf("RunSelfTest: %v", err)
	}
	if !called {
		t.Fatal("fake doctor runner was not invoked")
	}
	if rep.ReportVersion != doctor.DoctorVersion || rep.Backend != "srt-win" ||
		rep.CheckedAt != now.Format(time.RFC3339Nano) || len(rep.Items) != 2 {
		t.Fatalf("mapped report = %+v", rep)
	}
	if rep.Items[1].Capability != contract.FeatureDenyRead ||
		rep.Items[1].DenialSource != contract.DenialSourceToolBestEffort ||
		rep.Items[1].Kind != contract.SelfTestKindACLDeny {
		t.Fatalf("mapped ACL item = %+v", rep.Items[1])
	}
	cfg := Config{
		ServerProfile: contract.ServerProfile{Backend: "controlpipe-test"},
		MaxFrameBytes: 64 * 1024,
	}
	resp := buildSelfTestResponse(cfg, req, rep, 9)
	if werr := contract.ValidateSelfTestResponse(resp); werr != nil {
		t.Fatalf("mapped response rejected: %v", werr)
	}
	if !resp.OK || resp.ReportVersion != doctor.DoctorVersion || resp.Backend != "srt-win" {
		t.Fatalf("mapped response = %+v", resp)
	}
	if len(resp.Capabilities) != 1 || resp.Capabilities[0] != contract.FeatureDenyRead {
		t.Fatalf("derived capabilities = %+v", resp.Capabilities)
	}
	if resp.Summary == nil || resp.Summary.Total != 2 || resp.Summary.Passed != 2 {
		t.Fatalf("mapped summary = %+v", resp.Summary)
	}
}

func TestDoctorSelfTestProviderUnavailableAndError(t *testing.T) {
	if _, err := NewDoctorSelfTestProvider(nil).RunSelfTest(context.Background(), contract.SelfTestRequest{RequestID: "x"}); err == nil {
		t.Fatal("nil doctor runner must fail")
	}
	sentinel := errors.New("runner failed token=secretvalue")
	p := NewDoctorSelfTestProvider(DoctorRunnerFunc(func(context.Context) (doctor.Report, error) {
		return doctor.Report{}, sentinel
	}))
	if _, err := p.RunSelfTest(context.Background(), contract.SelfTestRequest{RequestID: "x"}); !errors.Is(err, sentinel) {
		t.Fatalf("runner error = %v", err)
	}
}
