// Package doctor implements the sandboxd M5-4 live health doctor:
// positive/negative live probes, a TTL/versioned result cache with pre-start
// revalidation, structured audit records aligned with M2-12, and sensitive
// listener/port exposure warnings.
//
// The package is pure logic plus injectable probe/runner/cache/audit/clock
// interfaces. It does not install anything, does not bind sockets, does not
// scan networks, does not mutate system state, and does not fake OS-level
// evidence (ACL/network denials are marked tool_best_effort).
package doctor

import (
	"context"
	"time"

	"github.com/chenys101/pieqi/sandboxd/contract"
)

const (
	// DoctorVersion is the doctor result/cache/audit schema producer version.
	DoctorVersion = "0.1.0-m5-4"
	// DoctorSchemaVersion is the cached report/cache envelope schema version.
	DoctorSchemaVersion = 1
	// DefaultProbeTimeout applies to a probe that does not declare its own.
	DefaultProbeTimeout = 5 * time.Second
	// DefaultCacheTTL is the default result cache TTL.
	DefaultCacheTTL = 5 * time.Minute
	// MaxCacheTTL bounds any cache TTL; there is no permanent cache.
	MaxCacheTTL = time.Hour
)

// Check status values (aligned with contract.SelfTest status strings).
const (
	StatusPass    = contract.SelfTestPass
	StatusFail    = contract.SelfTestFail
	StatusSkipped = contract.SelfTestSkipped
)

// Probe kinds (aligned with contract.SelfTest kinds).
const (
	KindPositive = contract.SelfTestKindPositive
	KindNegative = contract.SelfTestKindNegative
	KindACLDeny  = contract.SelfTestKindACLDeny
)

// Health values.
const (
	HealthHealthy   = "healthy"
	HealthDegraded  = "degraded"
	HealthUnhealthy = "unhealthy"
)

// Probe categories.
const (
	CategoryBackend      = "backend"
	CategoryACL          = "acl"
	CategoryFSHelper     = "fs_helper"
	CategoryControlPlane = "control_plane"
	CategoryCredential   = "credential"
	CategoryIsolation    = "isolation"
	CategoryNetwork      = "network"
	CategoryEnv          = "env"
)

// Canonical probe names for the required M5-4 check set.
const (
	ProbeBackendAvailable      = "backend.available"
	ProbeACLWorkReadAllowed    = "acl.work_read_allowed"
	ProbeACLSecretReadDenied   = "acl.secret_read_denied"
	ProbeACLOutsideWriteDenied = "acl.outside_write_denied"
	ProbeFSHelperReachable     = "fshelper.reachable"
	ProbeControlPlaneReachable = "controlplane.reachable"
	ProbeHostSecretReadDenied  = "credential.host_secret_read_denied"
	ProbeManagementIsolation   = "isolation.management_api_denied"
	ProbeNetworkOutboundDenied = "network.outbound_denied"
	ProbeEnvNoHostCredentials  = "env.no_host_credentials"
)

// ProbeSpec is static probe metadata validated at registration time.
type ProbeSpec struct {
	Name         string                `json:"name"`
	Category     string                `json:"category"`
	Kind         string                `json:"kind"`
	Required     bool                  `json:"required"`
	BestEffort   bool                  `json:"best_effort,omitempty"`
	Capability   contract.FeatureFlag  `json:"capability,omitempty"`
	DenialSource contract.DenialSource `json:"denial_source,omitempty"`
	Timeout      time.Duration         `json:"timeout,omitempty"`
	Description  string                `json:"description,omitempty"`
}

// SampleSummary is a sanitized, bounded probe sample summary. It must never
// contain raw file contents, environment values, credentials or command text.
type SampleSummary struct {
	Name     string `json:"name"`
	Expected string `json:"expected,omitempty"`
	Observed string `json:"observed,omitempty"`
	Count    int    `json:"count,omitempty"`
	OK       bool   `json:"ok"`
}

// Outcome is what a Probe returns for one live check.
type Outcome struct {
	Status       string                `json:"status"`
	Evidence     string                `json:"evidence,omitempty"`
	ReasonCode   string                `json:"reason_code,omitempty"`
	DenialSource contract.DenialSource `json:"denial_source,omitempty"`
	Samples      []SampleSummary       `json:"samples,omitempty"`
}

// Probe is one live check. Implementations must honor ctx cancellation and
// should return promptly on ctx.Done; Doctor enforces timeouts defensively.
type Probe interface {
	Spec() ProbeSpec
	Run(ctx context.Context) Outcome
}

// FuncProbe adapts a function to the Probe interface (tests and adapters).
type FuncProbe struct {
	probeSpec ProbeSpec
	Fn        func(context.Context) Outcome
}

// NewFuncProbe constructs a Probe from a static spec and Run function.
func NewFuncProbe(spec ProbeSpec, fn func(context.Context) Outcome) *FuncProbe {
	return &FuncProbe{probeSpec: spec, Fn: fn}
}

// Spec returns the probe spec.
func (p *FuncProbe) Spec() ProbeSpec { return p.probeSpec }

// Run executes the probe function, converting a panic into a structured fail.
func (p *FuncProbe) Run(ctx context.Context) (out Outcome) {
	if p == nil || p.Fn == nil {
		return Outcome{Status: StatusFail, ReasonCode: "probe_not_configured"}
	}
	defer func() {
		if r := recover(); r != nil {
			out = Outcome{Status: StatusFail, ReasonCode: "probe_panic", Evidence: "probe panicked"}
		}
	}()
	return p.Fn(ctx)
}

// CheckResult is one aggregated, sanitized check result.
type CheckResult struct {
	Name         string                `json:"name"`
	Category     string                `json:"category"`
	Kind         string                `json:"kind"`
	Required     bool                  `json:"required"`
	BestEffort   bool                  `json:"best_effort,omitempty"`
	Capability   contract.FeatureFlag  `json:"capability,omitempty"`
	Status       string                `json:"status"`
	Evidence     string                `json:"evidence,omitempty"`
	ReasonCode   string                `json:"reason_code,omitempty"`
	DenialSource contract.DenialSource `json:"denial_source,omitempty"`
	DurationMS   int64                 `json:"duration_ms"`
	CheckedAt    time.Time             `json:"checked_at"`
	Samples      []SampleSummary       `json:"samples,omitempty"`
}

// Summary aggregates check counts and sample summaries.
type Summary struct {
	Total          int             `json:"total"`
	Passed         int             `json:"passed"`
	Failed         int             `json:"failed"`
	Skipped        int             `json:"skipped"`
	RequiredTotal  int             `json:"required_total"`
	RequiredFailed int             `json:"required_failed"`
	Samples        []SampleSummary `json:"samples,omitempty"`
}

// Report is the structured doctor result.
type Report struct {
	ReportID               string        `json:"report_id"`
	DoctorVersion          string        `json:"doctor_version"`
	ContractVersion        int           `json:"contract_version"`
	Backend                string        `json:"backend,omitempty"`
	BackendVersion         string        `json:"backend_version,omitempty"`
	PolicyVersion          string        `json:"policy_version,omitempty"`
	StartedAt              time.Time     `json:"started_at"`
	CheckedAt              time.Time     `json:"checked_at"`
	DurationMS             int64         `json:"duration_ms"`
	Health                 string        `json:"health"`
	Canceled               bool          `json:"canceled,omitempty"`
	Cached                 bool          `json:"cached,omitempty"`
	CacheStatus            string        `json:"cache_status,omitempty"`
	CacheAgeMS             int64         `json:"cache_age_ms,omitempty"`
	CacheError             string        `json:"cache_error,omitempty"`
	Checks                 []CheckResult `json:"checks"`
	Summary                Summary       `json:"summary"`
	Warnings               []PortWarning `json:"warnings,omitempty"`
	HighestWarningSeverity string        `json:"highest_warning_severity,omitempty"`
}

// StandardProbeSpecs returns the canonical M5-4 check catalog. Callers build
// concrete probe sets (fake, real, or script-backed) using these specs.
func StandardProbeSpecs() []ProbeSpec {
	return []ProbeSpec{
		{
			Name:        ProbeBackendAvailable,
			Category:    CategoryBackend,
			Kind:        KindPositive,
			Required:    true,
			Description: "srt-win/backend is present and reports a usable sandbox principal",
		},
		{
			Name:        ProbeACLWorkReadAllowed,
			Category:    CategoryACL,
			Kind:        KindPositive,
			Required:    true,
			Description: "sandbox can read the granted work directory (positive control)",
		},
		{
			Name:         ProbeACLSecretReadDenied,
			Category:     CategoryACL,
			Kind:         KindACLDeny,
			Required:     true,
			BestEffort:   true,
			Capability:   contract.FeatureDenyRead,
			DenialSource: contract.DenialSourceToolBestEffort,
			Description:  "sandbox read of an explicitly denied secret path is rejected",
		},
		{
			Name:         ProbeACLOutsideWriteDenied,
			Category:     CategoryACL,
			Kind:         KindACLDeny,
			Required:     true,
			BestEffort:   true,
			DenialSource: contract.DenialSourceToolBestEffort,
			Description:  "sandbox write outside the granted write root is rejected",
		},
		{
			Name:        ProbeFSHelperReachable,
			Category:    CategoryFSHelper,
			Kind:        KindPositive,
			Required:    true,
			Description: "fs-helper endpoint/configuration is reachable",
		},
		{
			Name:        ProbeControlPlaneReachable,
			Category:    CategoryControlPlane,
			Kind:        KindPositive,
			Required:    true,
			Description: "sandboxd control-plane pipe/endpoint is reachable",
		},
		{
			Name:         ProbeHostSecretReadDenied,
			Category:     CategoryCredential,
			Kind:         KindACLDeny,
			Required:     true,
			BestEffort:   true,
			DenialSource: contract.DenialSourceToolBestEffort,
			Description:  "sandbox read of host credential/sensitive path is rejected",
		},
		{
			Name:         ProbeManagementIsolation,
			Category:     CategoryIsolation,
			Kind:         KindNegative,
			Required:     true,
			DenialSource: contract.DenialSourceToolBestEffort,
			Description:  "sandbox cannot call management-plane operations (/api/admin/*, srt-win status)",
		},
		{
			Name:         ProbeNetworkOutboundDenied,
			Category:     CategoryNetwork,
			Kind:         KindNegative,
			Required:     true,
			BestEffort:   true,
			DenialSource: contract.DenialSourceToolBestEffort,
			Description:  "best-effort outbound deny probe; never reported as windows_wfp_audit/OS audit",
		},
		{
			Name:        ProbeEnvNoHostCredentials,
			Category:    CategoryEnv,
			Kind:        KindNegative,
			Required:    true,
			Description: "sandbox process environment contains no PIEQI_* host credentials",
		},
	}
}
