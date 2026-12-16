package controlpipe

import (
	"context"
	"errors"
	"time"

	"github.com/chenys101/pieqi/sandboxd/contract"
	"github.com/chenys101/pieqi/sandboxd/doctor"
)

// DoctorRunner runs a doctor report (live or cached) for the adapter. Tests
// and callers inject fake/memory reports; constructing the adapter performs no
// probes and executes no commands.
type DoctorRunner interface {
	Run(ctx context.Context) (doctor.Report, error)
}

// DoctorRunnerFunc adapts a function to DoctorRunner.
type DoctorRunnerFunc func(ctx context.Context) (doctor.Report, error)

// Run implements DoctorRunner.
func (f DoctorRunnerFunc) Run(ctx context.Context) (doctor.Report, error) { return f(ctx) }

// DoctorSelfTestProvider maps a doctor.Report into SelfTestReport without
// modifying doctor semantics or files. Production assembly (actually wiring a
// doctor.Doctor with real probes into the control plane) remains an explicit
// caller decision; default tests use fake providers/in-memory reports.
type DoctorSelfTestProvider struct {
	Runner DoctorRunner
}

// NewDoctorSelfTestProvider constructs an adapter around runner.
func NewDoctorSelfTestProvider(runner DoctorRunner) *DoctorSelfTestProvider {
	return &DoctorSelfTestProvider{Runner: runner}
}

// RunSelfTest executes Runner.Run(ctx) and maps checks to contract SelfTest
// items. The control-plane handler sanitizes/validates all fields afterward.
func (p *DoctorSelfTestProvider) RunSelfTest(ctx context.Context, _ contract.SelfTestRequest) (SelfTestReport, error) {
	if p == nil || p.Runner == nil {
		return SelfTestReport{}, errors.New("controlpipe: doctor selftest provider is not configured")
	}
	rep, err := p.Runner.Run(ctx)
	if err != nil {
		return SelfTestReport{}, err
	}
	out := SelfTestReport{
		ReportVersion: rep.DoctorVersion,
		Backend:       rep.Backend,
		DurationMS:    rep.DurationMS,
	}
	if !rep.CheckedAt.IsZero() {
		out.CheckedAt = rep.CheckedAt.UTC().Format(time.RFC3339Nano)
	}
	for _, c := range rep.Checks {
		item := contract.SelfTestItem{
			Name:         c.Name,
			Kind:         c.Kind,
			Capability:   c.Capability,
			Required:     c.Required,
			Status:       c.Status,
			Evidence:     c.Evidence,
			ReasonCode:   c.ReasonCode,
			DenialSource: c.DenialSource,
		}
		if !c.CheckedAt.IsZero() {
			item.CheckedAt = c.CheckedAt.UTC().Format(time.RFC3339Nano)
		}
		out.Items = append(out.Items, item)
	}
	return out, nil
}
