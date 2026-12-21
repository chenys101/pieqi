package daemon

import (
	"context"
	"strings"
	"time"

	"github.com/chenys101/pieqi/sandboxd/contract"
	"github.com/chenys101/pieqi/sandboxd/controlpipe"
	"github.com/chenys101/pieqi/sandboxd/controlpipe/doctoradapter"
	"github.com/chenys101/pieqi/sandboxd/doctor"
	"github.com/chenys101/pieqi/sandboxd/lifecycle"
	"github.com/chenys101/pieqi/sandboxd/trust"
)

// Config configures the foreground sandboxd daemon host.
//
// The host is intentionally limited to a local foreground named-pipe server:
// it never installs anything, never registers login autostart, never invokes
// service control and never elevates. State lives only under StateDir
// (temporary/isolated directories in tests).
type Config struct {
	// StateDir is the isolated lifecycle state root (lock/state file).
	StateDir string
	// PipeName is the local control pipe name. When empty and Security.UserSID
	// is set, a unique per-user/session name is generated.
	PipeName string

	Security         controlpipe.SecurityConfig
	PeerPolicy       *controlpipe.PeerPolicy
	ServerProfile    contract.ServerProfile
	ForbiddenPaths   []string
	MaxConnections   int
	MaxFrameBytes    int
	HandshakeTimeout time.Duration
	ReadTimeout      time.Duration
	WriteTimeout     time.Duration
	MaxRequestIDs    int
	SelfTestTimeout  time.Duration

	// SelfTestProvider is the explicit selftest provider injection. When nil,
	// DoctorRunner/DoctorConfig/DoctorRegistry/DoctorProbes/RealProbeConfig are
	// considered; when all are absent the provider stays nil and selftest
	// fails closed with selftest_unavailable.
	SelfTestProvider controlpipe.SelfTestProvider
	// DoctorRunner injects a doctor report runner directly.
	DoctorRunner doctoradapter.DoctorRunner
	// DoctorConfig supplies doctor configuration (probes via Registry/DoctorProbes).
	DoctorConfig *doctor.Config
	// DoctorRegistry optionally supplies a prepared probe registry.
	DoctorRegistry *doctor.Registry
	// DoctorProbes are registered into the doctor registry before doctor.New.
	DoctorProbes []doctor.Probe
	// RealProbeConfig is an explicit opt-in for real Windows probes. Nil keeps
	// real srt-win/fs-helper/network probes disabled (fail-closed).
	RealProbeConfig *doctor.RealProbeConfig

	// PeerInspector optionally overrides peer token inspection (tests inject
	// fake identities; nil uses the controlpipe Windows token inspector).
	PeerInspector func(pid uint32) (controlpipe.PeerIdentity, error)

	// Lifecycle identity/probe/clock injection.
	Identity       *lifecycle.IdentityConfig
	Probe          lifecycle.SystemProbe
	ExecutablePath string
	Now            func() time.Time
}

// New validates the configuration, resolves the pipe name and returns a
// non-started foreground daemon. It performs no filesystem or pipe I/O.
func New(cfg Config) (*Daemon, error) {
	if strings.TrimSpace(cfg.StateDir) == "" {
		return nil, newError(CodeInvalidConfig, "state directory is required", nil)
	}
	if cfg.SelfTestTimeout < 0 {
		return nil, newError(CodeInvalidConfig, "self-test timeout must not be negative", nil)
	}
	if cfg.HandshakeTimeout < 0 || cfg.ReadTimeout < 0 || cfg.WriteTimeout < 0 {
		return nil, newError(CodeInvalidConfig, "control pipe timeouts must not be negative", nil)
	}
	if len(cfg.Security.SandboxSIDs) == 0 && len(cfg.Security.SandboxAccounts) == 0 {
		return nil, newError(CodeInvalidConfig, "at least one sandbox SID or sandbox account is required", nil)
	}
	userSID := strings.TrimSpace(cfg.Security.UserSID)
	if userSID != "" {
		if err := trust.ValidateSandboxSID(userSID); err != nil {
			if trust.SIDErrorCode(err) == trust.CodeSIDBroadRejected {
				return nil, newError(CodeInvalidConfig, "user SID must not be a broad or system principal", err)
			}
			return nil, newError(CodeInvalidConfig, "user SID is invalid", err)
		}
	}
	for _, raw := range cfg.Security.SandboxSIDs {
		sid := strings.TrimSpace(raw)
		if err := trust.ValidateSandboxSID(sid); err != nil {
			if trust.SIDErrorCode(err) == trust.CodeSIDBroadRejected {
				return nil, newError(CodeInvalidConfig, "sandbox SID must not be a broad or system principal", err)
			}
			return nil, newError(CodeInvalidConfig, "sandbox SID is invalid", err)
		}
	}
	if userSID != "" {
		if err := controlpipe.ValidateSecurityConfig(cfg.Security); err != nil {
			return nil, newError(CodeInvalidConfig, "control pipe security configuration is invalid", err)
		}
	}

	pipeName := strings.TrimSpace(cfg.PipeName)
	if pipeName == "" {
		if userSID == "" {
			return nil, newError(CodeInvalidConfig, "pipe name is required when user SID is empty", nil)
		}
		generated, err := controlpipe.GenerateDefaultPipeName(userSID)
		if err != nil {
			return nil, newError(CodeInvalidConfig, "could not generate a per-user/session pipe name", err)
		}
		pipeName = generated
	}
	if err := controlpipe.ValidatePipeName(pipeName); err != nil {
		return nil, newError(CodeInvalidConfig, "pipe name is invalid", err)
	}

	probe := cfg.Probe
	if probe == nil {
		probe = lifecycle.OSProbe{}
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	return &Daemon{
		cfg:      cfg,
		now:      now,
		probe:    probe,
		pipeName: pipeName,
	}, nil
}

// buildSelfTestProvider resolves the injected selftest provider following the
// precedence: explicit provider > explicit doctor runner > doctor.Doctor
// assembled from DoctorConfig/Registry/Probes > nil (fail-closed).
func buildSelfTestProvider(cfg Config) (controlpipe.SelfTestProvider, error) {
	if cfg.SelfTestProvider != nil {
		return cfg.SelfTestProvider, nil
	}
	if cfg.DoctorRunner != nil {
		return doctoradapter.NewDoctorSelfTestProvider(cfg.DoctorRunner), nil
	}
	if cfg.DoctorConfig == nil && cfg.DoctorRegistry == nil &&
		len(cfg.DoctorProbes) == 0 && cfg.RealProbeConfig == nil {
		return nil, nil
	}
	var reg *doctor.Registry
	switch {
	case cfg.DoctorRegistry != nil:
		reg = cfg.DoctorRegistry
	case cfg.DoctorConfig != nil && cfg.DoctorConfig.Registry != nil:
		reg = cfg.DoctorConfig.Registry
	default:
		reg = doctor.NewRegistry()
	}
	for _, p := range cfg.DoctorProbes {
		if p == nil {
			return nil, newError(CodeDoctorConfigInvalid, "doctor probe is nil", nil)
		}
		if err := reg.Register(p); err != nil {
			return nil, newError(CodeDoctorConfigInvalid, "doctor probe registration failed", err)
		}
	}
	if cfg.RealProbeConfig != nil {
		realProbes, err := doctor.RealWindowsProbes(*cfg.RealProbeConfig)
		if err != nil {
			return nil, newError(CodeDoctorConfigInvalid, "real doctor probes are invalid", err)
		}
		for _, p := range realProbes {
			if err := reg.Register(p); err != nil {
				return nil, newError(CodeDoctorConfigInvalid, "real doctor probe registration failed", err)
			}
		}
	}
	var dcfg doctor.Config
	if cfg.DoctorConfig != nil {
		dcfg = *cfg.DoctorConfig
	}
	dcfg.Registry = reg
	if dcfg.Now == nil && cfg.Now != nil {
		dcfg.Now = cfg.Now
	}
	doc, err := doctor.New(dcfg)
	if err != nil {
		return nil, newError(CodeDoctorConfigInvalid, "doctor configuration is invalid", err)
	}
	return doctoradapter.NewDoctorSelfTestProvider(doc), nil
}

func buildServerProfile(in contract.ServerProfile) contract.ServerProfile {
	if in.Versions.Min == 0 && in.Versions.Max == 0 && in.Backend == "" && len(in.Features) == 0 {
		return contract.ServerProfile{
			Versions: contract.VersionRange{Min: contract.ContractVersion, Max: contract.ContractVersion},
			Features: []contract.FeatureFlag{contract.FeatureLoopbackNamedPipe},
			Backend:  "sandboxd-foreground",
		}
	}
	if strings.TrimSpace(in.Backend) == "" {
		in.Backend = "sandboxd-foreground"
	}
	return in
}

// selfProcessController drives the lifecycle state transition without
// spawning or stopping any real process: the foreground daemon reports its
// own current PID and shutdown is performed by the daemon host itself.
type selfProcessController struct {
	probe lifecycle.SystemProbe
}

func (c selfProcessController) Start(ctx context.Context, _ lifecycle.ProcessSpec) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	pid := c.probe.CurrentPID()
	if pid <= 0 {
		return 0, errInvalidCurrentPID
	}
	return pid, nil
}

func (c selfProcessController) Drain(ctx context.Context, _ int, _ time.Duration) error {
	return ctx.Err()
}

func (c selfProcessController) Stop(ctx context.Context, _ int) error {
	return ctx.Err()
}

func (c selfProcessController) Alive(pid int) bool {
	return c.probe.ProcessAlive(pid)
}
