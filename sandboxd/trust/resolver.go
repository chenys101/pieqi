package trust

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// srt-win deployment contract (registry) and resolver constants.
const (
	// SrtRegistrySubkey is the machine-level contract key read with the
	// explicit 64-bit view (KEY_WOW64_64KEY) on Windows.
	SrtRegistrySubkey = `SOFTWARE\pieqi\srt`
	// SrtContractSchema is the only accepted contract schema version.
	SrtContractSchema uint32 = 1
	// SrtExecutableName is the fixed executable file name inside InstallPath.
	SrtExecutableName = "srt-win.exe"
	// DefaultLegacySrtWinPath is the migration-period legacy default location.
	DefaultLegacySrtWinPath = `C:\ProgramData\pqsrt\srt-win.exe`

	// EnvSrtWinPath is the legacy/override executable path environment variable.
	EnvSrtWinPath = "PIEQI_SANDBOX_SRTWIN_PATH"
	// EnvSrtWinOverride must be set to exactly "1" to explicitly enable
	// PIEQI_SANDBOX_SRTWIN_PATH as an operational override. Without it the env
	// path never overrides the registry contract authority.
	EnvSrtWinOverride = "PIEQI_SANDBOX_SRTWIN_OVERRIDE"
)

// Resolver structured failure reason codes (stable, sanitized).
const (
	ResolverCodeContractMissing     = "srt_contract_missing"
	ResolverCodeContractIncomplete  = "srt_contract_incomplete"
	ResolverCodeContractInvalid     = "srt_contract_invalid"
	ResolverCodeInstallPathInvalid  = "srt_install_path_invalid"
	ResolverCodeHashMismatch        = "srt_contract_hash_mismatch"
	ResolverCodeOverridePathMissing = "srt_override_path_missing"
	ResolverCodeRegistryReadFailed  = "srt_registry_read_failed"
)

// ResolverError carries a stable reason code and a sanitized reason. It never
// embeds path or SID plaintext.
type ResolverError struct {
	Code   string
	Reason string
	cause  error
}

func (e *ResolverError) Error() string {
	if e == nil {
		return "srt-win resolution failed"
	}
	if e.Reason == "" {
		return e.Code
	}
	return e.Code + ": " + e.Reason
}

func (e *ResolverError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.cause
}

// ResolverErrorCode returns the structured resolver/trust/SID failure code, or
// "" for unrelated errors.
func ResolverErrorCode(err error) string {
	var re *ResolverError
	if errors.As(err, &re) && re != nil {
		return re.Code
	}
	if code := ErrorCode(err); code != "" {
		return code
	}
	return SIDErrorCode(err)
}

// SrtContract mirrors HKLM\SOFTWARE\pieqi\srt. Complete must be written last by
// the installer and must equal 1 for the contract to be usable.
type SrtContract struct {
	Schema      uint32
	InstallPath string
	Version     string
	ExeSHA256   string
	Complete    uint32
}

// SrtRegistryReader reads the machine-level srt contract. found=false with a
// nil error means the contract key is absent (migration-period legacy fallback
// is allowed); found=true with an error means the key exists but could not be
// read safely (fail-closed).
type SrtRegistryReader interface {
	ReadSrtContract() (contract SrtContract, found bool, err error)
}

// SrtWinSource reports which authority produced the resolved executable.
type SrtWinSource string

const (
	SrtWinSourceRegistry SrtWinSource = "registry"
	SrtWinSourceLegacy   SrtWinSource = "legacy"
	SrtWinSourceOverride SrtWinSource = "override"
)

// ResolvedSrtWin is the trusted srt-win deployment identity. Path is excluded
// from JSON serialization/logging by convention; callers log Source only.
type ResolvedSrtWin struct {
	Path    string       `json:"-"`
	Source  SrtWinSource `json:"source"`
	Version string       `json:"version,omitempty"`
	SHA256  string       `json:"sha256,omitempty"`
	Warning string       `json:"warning,omitempty"`
}

// SrtWinResolver resolves the machine-level srt-win deployment (registry >
// legacy migration fallback > fail-closed; explicit override requires
// PIEQI_SANDBOX_SRTWIN_OVERRIDE=1).
type SrtWinResolver interface {
	Resolve() (ResolvedSrtWin, error)
}

// SrtWinResolverOptions injects all external dependencies (tests use a fake
// registry reader and fake verifier; no real HKLM access).
type SrtWinResolverOptions struct {
	Getenv func(string) string
	// Registry defaults to the platform machine registry reader on Windows
	// (absent on other platforms). Tests must inject a fake.
	Registry SrtRegistryReader
	// TrustVerifier defaults to the built-in release-manifest allowlist
	// verifier (path/reparse/handle/hash/owner+DACL).
	TrustVerifier Verifier
	// LegacyDefaultPath defaults to DefaultLegacySrtWinPath.
	LegacyDefaultPath string
	// DisableLegacyFallback forces fail-closed srt_contract_missing when the
	// registry key is absent instead of the migration-period legacy fallback.
	DisableLegacyFallback bool
}

// DefaultSrtWinResolver is the production srt-win deployment resolver.
type DefaultSrtWinResolver struct {
	opts SrtWinResolverOptions
}

// NewSrtWinResolver constructs an injectable resolver.
func NewSrtWinResolver(opts SrtWinResolverOptions) *DefaultSrtWinResolver {
	return &DefaultSrtWinResolver{opts: opts}
}

func (r *DefaultSrtWinResolver) getenv(key string) string {
	if r != nil && r.opts.Getenv != nil {
		return r.opts.Getenv(key)
	}
	return os.Getenv(key)
}

func (r *DefaultSrtWinResolver) verifier() Verifier {
	if r != nil && r.opts.TrustVerifier != nil {
		return r.opts.TrustVerifier
	}
	return NewVerifier(DefaultSrtWinSHA256)
}

func (r *DefaultSrtWinResolver) registry() SrtRegistryReader {
	if r != nil && r.opts.Registry != nil {
		return r.opts.Registry
	}
	return platformSrtRegistryReader{}
}

func (r *DefaultSrtWinResolver) legacyDefault() string {
	if r != nil && strings.TrimSpace(r.opts.LegacyDefaultPath) != "" {
		return strings.TrimSpace(r.opts.LegacyDefaultPath)
	}
	return DefaultLegacySrtWinPath
}

// Resolve applies the production priority:
//
//  1. Explicit operational override (PIEQI_SANDBOX_SRTWIN_OVERRIDE=1 +
//     PIEQI_SANDBOX_SRTWIN_PATH), still fully path/trust verified;
//  2. Machine registry contract HKLM\SOFTWARE\pieqi\srt (64-bit view);
//  3. Migration-period legacy fallback (env path if present, else
//     C:\ProgramData\pqsrt\srt-win.exe), with deprecation warning;
//  4. Fail-closed.
//
// When the registry key exists, PIEQI_SANDBOX_SRTWIN_PATH without the explicit
// override switch is ignored (warning recorded) and never overrides registry
// authority. Missing/incomplete/invalid registry contracts fail closed.
func (r *DefaultSrtWinResolver) Resolve() (ResolvedSrtWin, error) {
	getenv := r.getenv
	overrideSwitch := strings.TrimSpace(getenv(EnvSrtWinOverride))
	overridePath := strings.TrimSpace(getenv(EnvSrtWinPath))
	overrideEnabled := overrideSwitch == "1"

	if overrideEnabled {
		if overridePath == "" {
			return ResolvedSrtWin{}, &ResolverError{
				Code:   ResolverCodeOverridePathMissing,
				Reason: "explicit srt-win override is enabled but path is empty",
			}
		}
		return r.resolveStandalone(overridePath, SrtWinSourceOverride, "")
	}

	ignoredOverrideWarning := ""
	if overrideSwitch != "" && !overrideEnabled {
		ignoredOverrideWarning = "PIEQI_SANDBOX_SRTWIN_OVERRIDE must be exactly 1; override switch ignored"
	}

	contract, found, err := r.registry().ReadSrtContract()
	if err != nil {
		var re *ResolverError
		if errors.As(err, &re) && re != nil {
			return ResolvedSrtWin{}, re
		}
		return ResolvedSrtWin{}, &ResolverError{
			Code:   ResolverCodeRegistryReadFailed,
			Reason: "srt registry contract could not be read",
			cause:  err,
		}
	}
	if found {
		resolved, rerr := r.resolveContract(contract)
		if rerr != nil {
			return ResolvedSrtWin{}, rerr
		}
		if overridePath != "" {
			resolved.Warning = joinWarnings(resolved.Warning,
				"PIEQI_SANDBOX_SRTWIN_PATH ignored without PIEQI_SANDBOX_SRTWIN_OVERRIDE=1")
		}
		if ignoredOverrideWarning != "" {
			resolved.Warning = joinWarnings(resolved.Warning, ignoredOverrideWarning)
		}
		return resolved, nil
	}

	// Registry contract key is absent: migration-period legacy compatibility.
	if r != nil && r.opts.DisableLegacyFallback {
		return ResolvedSrtWin{}, &ResolverError{
			Code:   ResolverCodeContractMissing,
			Reason: "srt registry contract is missing",
		}
	}
	legacyPath := overridePath
	if legacyPath == "" {
		legacyPath = r.legacyDefault()
	}
	if strings.TrimSpace(legacyPath) == "" {
		return ResolvedSrtWin{}, &ResolverError{
			Code:   ResolverCodeContractMissing,
			Reason: "srt registry contract is missing and no legacy path is available",
		}
	}
	warn := "legacy srt-win path fallback (registry contract missing); migrate to HKLM\\SOFTWARE\\pieqi\\srt"
	if ignoredOverrideWarning != "" {
		warn = joinWarnings(warn, ignoredOverrideWarning)
	}
	return r.resolveStandalone(legacyPath, SrtWinSourceLegacy, warn)
}

func (r *DefaultSrtWinResolver) resolveContract(c SrtContract) (ResolvedSrtWin, error) {
	if c.Complete != 1 {
		return ResolvedSrtWin{}, &ResolverError{
			Code:   ResolverCodeContractIncomplete,
			Reason: "srt registry contract is incomplete",
		}
	}
	if c.Schema != SrtContractSchema {
		return ResolvedSrtWin{}, &ResolverError{
			Code:   ResolverCodeContractInvalid,
			Reason: "srt registry contract schema is invalid",
		}
	}
	installRaw := strings.TrimSpace(c.InstallPath)
	if installRaw == "" || hasControlRune(installRaw) {
		return ResolvedSrtWin{}, &ResolverError{
			Code:   ResolverCodeContractInvalid,
			Reason: "srt registry install path is invalid",
		}
	}
	version := strings.TrimSpace(c.Version)
	if version == "" || hasControlRune(version) {
		return ResolvedSrtWin{}, &ResolverError{
			Code:   ResolverCodeContractInvalid,
			Reason: "srt registry version is invalid",
		}
	}
	expectedHash := strings.TrimSpace(c.ExeSHA256)
	if !isHexSHA256(expectedHash) {
		return ResolvedSrtWin{}, &ResolverError{
			Code:   ResolverCodeContractInvalid,
			Reason: "srt registry executable hash is invalid",
		}
	}
	cleanInstall, err := validateTrustPath(installRaw)
	if err != nil {
		return ResolvedSrtWin{}, &ResolverError{
			Code:   ResolverCodeContractInvalid,
			Reason: "srt registry install path is not a local absolute path",
			cause:  err,
		}
	}
	if isVolumeRoot(cleanInstall) {
		return ResolvedSrtWin{}, &ResolverError{
			Code:   ResolverCodeContractInvalid,
			Reason: "srt registry install path must not be a volume root",
		}
	}
	exe := filepath.Join(cleanInstall, SrtExecutableName)
	trusted, err := r.verifier().Verify(exe)
	if err != nil {
		return ResolvedSrtWin{}, err
	}
	if !strings.EqualFold(strings.TrimSpace(trusted.SHA256), expectedHash) {
		return ResolvedSrtWin{}, &ResolverError{
			Code:   ResolverCodeHashMismatch,
			Reason: "verified executable hash does not match registry contract",
		}
	}
	return ResolvedSrtWin{
		Path:    exe,
		Source:  SrtWinSourceRegistry,
		Version: version,
		SHA256:  trusted.SHA256,
	}, nil
}

func (r *DefaultSrtWinResolver) resolveStandalone(path string, source SrtWinSource, warning string) (ResolvedSrtWin, error) {
	raw := strings.TrimSpace(path)
	if raw == "" || hasControlRune(raw) {
		if source == SrtWinSourceOverride {
			return ResolvedSrtWin{}, &ResolverError{
				Code:   ResolverCodeOverridePathMissing,
				Reason: "explicit srt-win override path is empty or invalid",
			}
		}
		return ResolvedSrtWin{}, &ResolverError{
			Code:   ResolverCodeInstallPathInvalid,
			Reason: "srt-win executable path is empty or invalid",
		}
	}
	clean, err := validateTrustPath(raw)
	if err != nil {
		return ResolvedSrtWin{}, err
	}
	trusted, err := r.verifier().Verify(clean)
	if err != nil {
		return ResolvedSrtWin{}, err
	}
	return ResolvedSrtWin{
		Path:    clean,
		Source:  source,
		SHA256:  trusted.SHA256,
		Warning: warning,
	}, nil
}

func isHexSHA256(s string) bool {
	if len(s) != 64 {
		return false
	}
	for _, c := range s {
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

func hasControlRune(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

func isVolumeRoot(clean string) bool {
	if clean == "" {
		return false
	}
	vol := filepath.VolumeName(clean)
	if vol != "" {
		rest := strings.TrimPrefix(clean, vol)
		rest = strings.Trim(rest, `\/`)
		return rest == ""
	}
	return clean == string(filepath.Separator)
}

func joinWarnings(a, b string) string {
	switch {
	case strings.TrimSpace(a) == "":
		return b
	case strings.TrimSpace(b) == "":
		return a
	default:
		return a + "; " + b
	}
}
