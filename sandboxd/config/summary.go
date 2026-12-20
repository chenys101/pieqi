package config

import (
	"time"

	"github.com/chenys101/pieqi/sandboxd/doctor"
)

// Summary is a redacted, read-only validation summary. It never includes
// state_dir/paths, pipe names, SIDs/accounts or credential values.
type Summary struct {
	OK                  bool              `json:"ok"`
	SchemaVersion       int               `json:"schema_version"`
	StateDirConfigured  bool              `json:"state_dir_configured"`
	StateDirSource      string            `json:"state_dir_source"`
	PipeNameConfigured  bool              `json:"pipe_name_configured"`
	PipeNameSource      string            `json:"pipe_name_source"`
	UserSIDConfigured   bool              `json:"user_sid_configured"`
	SandboxSIDCount     int               `json:"sandbox_sid_count"`
	SandboxAccountCount int               `json:"sandbox_account_count"`
	SelfTestTimeout     string            `json:"self_test_timeout"`
	Doctor              *DoctorSummary    `json:"doctor,omitempty"`
	Lifecycle           *LifecycleSummary `json:"lifecycle,omitempty"`
}

// DoctorSummary is the redacted doctor configuration summary.
type DoctorSummary struct {
	Enabled              bool             `json:"enabled"`
	AllowRealProbes      bool             `json:"allow_real_probes"`
	CacheEnabled         bool             `json:"cache_enabled"`
	CacheTTL             string           `json:"cache_ttl"`
	ProbeTimeout         string           `json:"probe_timeout"`
	RealProbesConfigured bool             `json:"real_probes_configured"`
	RealProbeFields      *RealProbeFields `json:"real_probe_fields,omitempty"`
}

// LifecycleSummary is the read-only lifecycle/consent expectation summary.
type LifecycleSummary struct {
	Configured           bool `json:"configured"`
	ExpectSchemaVersion  int  `json:"expect_schema_version"`
	ExpectConsentVersion int  `json:"expect_consent_version"`
	RequireConsent       bool `json:"require_consent"`
}

// Summary returns the redacted summary of a validated resolved config.
func (r *Resolved) Summary() Summary {
	if r == nil {
		return Summary{}
	}
	s := Summary{
		OK:                  true,
		SchemaVersion:       r.SchemaVersion,
		StateDirConfigured:  r.StateDir != "",
		StateDirSource:      r.StateDirSource,
		PipeNameConfigured:  r.PipeName != "",
		PipeNameSource:      r.PipeNameSource,
		UserSIDConfigured:   r.UserSID != "",
		SandboxSIDCount:     len(r.SandboxSIDs),
		SandboxAccountCount: len(r.SandboxAccounts),
		SelfTestTimeout:     r.SelfTestTimeout.String(),
	}
	lc := r.Lifecycle
	s.Lifecycle = &LifecycleSummary{
		Configured:           lc.Configured,
		ExpectSchemaVersion:  lc.ExpectSchemaVersion,
		ExpectConsentVersion: lc.ExpectConsentVersion,
		RequireConsent:       lc.RequireConsent,
	}
	if r.Doctor != nil {
		ds := &DoctorSummary{
			Enabled:              r.Doctor.Enabled,
			AllowRealProbes:      r.Doctor.AllowRealProbes,
			CacheEnabled:         r.Doctor.CacheEnabled,
			CacheTTL:             durationOrDefault(r.Doctor.CacheTTL, doctor.DefaultCacheTTL),
			ProbeTimeout:         durationOrDefault(r.Doctor.ProbeTimeout, doctor.DefaultProbeTimeout),
			RealProbesConfigured: r.Doctor.RealProbesConfigured,
		}
		if r.Doctor.RealProbesConfigured {
			fields := r.Doctor.RealProbeFields
			ds.RealProbeFields = &fields
		}
		s.Doctor = ds
	}
	return s
}

func durationOrDefault(d, def time.Duration) string {
	if d <= 0 {
		d = def
	}
	return d.String()
}
