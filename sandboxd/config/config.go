// Package config implements the sandboxd CLI/daemon configuration file
// surface: strict JSON schema parsing, resolution with CLI > config > default
// precedence, fail-closed validation and mapping onto daemon/doctor configs.
//
// The schema intentionally has no credential fields. Unknown fields, wrong
// types and trailing data are rejected. Parsing/validation never creates
// directories, never registers/starts services and never executes probes.
package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/chenys101/pieqi/sandboxd/controlpipe"
	"github.com/chenys101/pieqi/sandboxd/daemon"
	"github.com/chenys101/pieqi/sandboxd/doctor"
	"github.com/chenys101/pieqi/sandboxd/lifecycle"
	"github.com/chenys101/pieqi/sandboxd/trust"
)

const (
	// SchemaVersion is the only accepted configuration schema version.
	SchemaVersion = 1
	// MaxConfigFileBytes bounds configuration input size.
	MaxConfigFileBytes = 1 << 20
)

// Structured configuration error codes. All are treated as exit code 2 by the
// CLI. Error() never includes raw paths, pipe names, SIDs or field values.
const (
	CodeConfigUnavailable = "config_unavailable"
	CodeConfigParseError  = "config_parse_error"
	CodeInvalidConfig     = "invalid_config"
)

// Error is a sanitized structured configuration error.
type Error struct {
	Code    string
	Message string
	cause   error
}

func (e *Error) Error() string {
	if e == nil {
		return "<nil>"
	}
	if e.Message == "" {
		return "config: " + e.Code
	}
	return fmt.Sprintf("config: %s: %s", e.Code, e.Message)
}

func (e *Error) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.cause
}

func newError(code, message string, cause error) *Error {
	return &Error{Code: code, Message: message, cause: cause}
}

// CodeOf returns the structured configuration error code, or "".
func CodeOf(err error) string {
	var ce *Error
	if errors.As(err, &ce) && ce != nil {
		return ce.Code
	}
	return ""
}

// File is the strict on-disk configuration schema.
type File struct {
	SchemaVersion   int            `json:"schema_version"`
	StateDir        string         `json:"state_dir,omitempty"`
	PipeName        string         `json:"pipe_name,omitempty"`
	UserSID         string         `json:"user_sid,omitempty"`
	User            string         `json:"user,omitempty"`
	SandboxSIDs     []string       `json:"sandbox_sids,omitempty"`
	SandboxAccounts []string       `json:"sandbox_accounts,omitempty"`
	SelfTestTimeout string         `json:"self_test_timeout,omitempty"`
	Doctor          *DoctorFile    `json:"doctor,omitempty"`
	Lifecycle       *LifecycleFile `json:"lifecycle,omitempty"`
}

// DoctorFile is the doctor/probe configuration section.
type DoctorFile struct {
	Enabled         *bool           `json:"enabled,omitempty"`
	ProbeTimeout    string          `json:"probe_timeout,omitempty"`
	CacheEnabled    bool            `json:"cache_enabled,omitempty"`
	CacheTTL        string          `json:"cache_ttl,omitempty"`
	AllowRealProbes bool            `json:"allow_real_probes,omitempty"`
	RealProbes      *RealProbesFile `json:"real_probes,omitempty"`
}

// RealProbesFile mirrors the explicit doctor.RealProbeConfig fields. It is
// only accepted when allow_real_probes is true; a non-empty block with the
// gate off fails closed. It contains no runner/dial/injected callbacks.
type RealProbesFile struct {
	FSHelperExe             string   `json:"fs_helper_exe,omitempty"`
	FSHelperArgs            []string `json:"fs_helper_args,omitempty"`
	ControlPlanePipeName    string   `json:"control_plane_pipe_name,omitempty"`
	SrtWinPath              string   `json:"srt_win_path,omitempty"`
	SandboxSID              string   `json:"sandbox_sid,omitempty"`
	HolderPID               int      `json:"holder_pid,omitempty"`
	TempRoot                string   `json:"temp_root,omitempty"`
	HostSecretPath          string   `json:"host_secret_path,omitempty"`
	Timeout                 string   `json:"timeout,omitempty"`
	ControlPlaneTimeout     string   `json:"control_plane_timeout,omitempty"`
	NetworkConnectTimeoutMS int      `json:"network_connect_timeout_ms,omitempty"`
	NetworkCurlMaxTimeSec   int      `json:"network_curl_max_time_sec,omitempty"`
}

// LifecycleFile is read-only lifecycle/consent expectation configuration. It
// never grants consent or mutates lifecycle state.
type LifecycleFile struct {
	ExpectSchemaVersion  int   `json:"expect_schema_version,omitempty"`
	ExpectConsentVersion int   `json:"expect_consent_version,omitempty"`
	RequireConsent       *bool `json:"require_consent,omitempty"`
}

// LoadFile reads and strictly decodes a configuration file. Errors are
// sanitized and never include the file path or file contents.
func LoadFile(path string) (*File, error) {
	data, err := readLimitedFile(path)
	if err != nil {
		return nil, err
	}
	var f File
	if err := decodeStrictJSON(data, &f); err != nil {
		return nil, newError(CodeConfigParseError, err.Error(), nil)
	}
	return &f, nil
}

// LoadDoctorFile reads and strictly decodes a standalone doctor config file
// (the same object accepted under the "doctor" key of the main config).
func LoadDoctorFile(path string) (*DoctorFile, error) {
	data, err := readLimitedFile(path)
	if err != nil {
		return nil, err
	}
	var d DoctorFile
	if err := decodeStrictJSON(data, &d); err != nil {
		return nil, newError(CodeConfigParseError, err.Error(), nil)
	}
	return &d, nil
}

func readLimitedFile(path string) ([]byte, error) {
	p := strings.TrimSpace(path)
	if p == "" {
		return nil, newError(CodeConfigUnavailable, "configuration file path is required", nil)
	}
	f, err := os.Open(p)
	if err != nil {
		return nil, newError(CodeConfigUnavailable, "configuration file could not be read", err)
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, MaxConfigFileBytes+1))
	if err != nil {
		return nil, newError(CodeConfigUnavailable, "configuration file could not be read", err)
	}
	if len(data) > MaxConfigFileBytes {
		return nil, newError(CodeConfigParseError, "configuration file exceeds size limit", nil)
	}
	return data, nil
}

func decodeStrictJSON(data []byte, out any) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return errors.New("configuration file is empty")
	}
	if trimmed[0] != '{' {
		return errors.New("configuration top level must be a JSON object")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(out); err != nil {
		return sanitizeDecodeError(err)
	}
	var extra json.RawMessage
	if err := dec.Decode(&extra); err != io.EOF {
		return errors.New("trailing data after configuration object")
	}
	return nil
}

func sanitizeDecodeError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, io.EOF) {
		return errors.New("configuration file is empty")
	}
	var syntaxErr *json.SyntaxError
	if errors.As(err, &syntaxErr) {
		return fmt.Errorf("configuration JSON is malformed at byte offset %d", syntaxErr.Offset)
	}
	var typeErr *json.UnmarshalTypeError
	if errors.As(err, &typeErr) {
		field := sanitizeFieldName(typeErr.Field)
		if field == "" {
			return errors.New("configuration contains a value with an invalid type")
		}
		return fmt.Errorf("configuration field %q has an invalid type", field)
	}
	msg := err.Error()
	if strings.HasPrefix(msg, "json: unknown field ") {
		name := strings.TrimSpace(strings.TrimPrefix(msg, "json: unknown field "))
		if uq, uerr := unquoteJSONString(name); uerr == nil {
			name = sanitizeFieldName(uq)
		} else {
			name = ""
		}
		if name != "" {
			return fmt.Errorf("configuration contains unknown field %q", name)
		}
		return errors.New("configuration contains an unknown field")
	}
	return errors.New("configuration file is not valid JSON")
}

func unquoteJSONString(s string) (string, error) {
	var out string
	if err := json.Unmarshal([]byte(s), &out); err != nil {
		return "", err
	}
	return out, nil
}

func sanitizeFieldName(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' ||
			r == '_' || r == '-' || r == '.' || r == '[' || r == ']' {
			b.WriteRune(r)
		}
	}
	out := b.String()
	if len(out) > 96 {
		out = out[:96]
	}
	return out
}

// Overrides are explicit CLI overrides; nil means "not provided on CLI".
type Overrides struct {
	StateDir        *string
	PipeName        *string
	UserSID         *string
	SandboxSIDs     []string
	SandboxAccounts []string
	SelfTestTimeout *time.Duration
	// Doctor overrides the doctor section (e.g. loaded from --doctor-config).
	Doctor *DoctorFile
}

// Deployment is the unified srt-win/SID resolution result supplied by the
// caller (main process/startup wiring). doctor.real_probes.srt_win_path and
// sandbox_sid must not act as a second authority: when explicit they must
// agree with Deployment (conflict fails closed); when omitted they are filled
// from Deployment.
type Deployment struct {
	SrtWinPath string
	SandboxSID string
}

// ResolveOptions combines an optional config file with CLI overrides.
type ResolveOptions struct {
	File      *File
	Overrides Overrides
	// Deployment optionally supplies the unified resolver/SID result for
	// consistency checking/filling of doctor.real_probes fields.
	Deployment *Deployment
}

// RealProbeFields records which explicit real probe fields were supplied
// (used by the redacted validation summary; never contains values).
type RealProbeFields struct {
	FSHelperExe             bool `json:"fs_helper_exe"`
	FSHelperArgs            bool `json:"fs_helper_args"`
	ControlPlanePipeName    bool `json:"control_plane_pipe_name"`
	SrtWinPath              bool `json:"srt_win_path"`
	SandboxSID              bool `json:"sandbox_sid"`
	HolderPID               bool `json:"holder_pid"`
	TempRoot                bool `json:"temp_root"`
	HostSecretPath          bool `json:"host_secret_path"`
	Timeout                 bool `json:"timeout"`
	ControlPlaneTimeout     bool `json:"control_plane_timeout"`
	NetworkConnectTimeoutMS bool `json:"network_connect_timeout_ms"`
	NetworkCurlMaxTimeSec   bool `json:"network_curl_max_time_sec"`
}

// ResolvedDoctor is the validated doctor configuration.
type ResolvedDoctor struct {
	Enabled              bool
	DoctorConfig         *doctor.Config
	RealProbeConfig      *doctor.RealProbeConfig
	AllowRealProbes      bool
	CacheEnabled         bool
	CacheTTL             time.Duration
	ProbeTimeout         time.Duration
	RealProbesConfigured bool
	RealProbeFields      RealProbeFields
}

// ResolvedLifecycle is the read-only lifecycle/consent expectation.
type ResolvedLifecycle struct {
	Configured           bool
	ExpectSchemaVersion  int
	ExpectConsentVersion int
	RequireConsent       bool
}

// Resolved is the validated effective configuration.
type Resolved struct {
	SchemaVersion   int
	StateDir        string
	StateDirSource  string
	PipeName        string
	PipeNameSource  string
	UserSID         string
	UserSIDSource   string
	SandboxSIDs     []string
	SandboxAccounts []string
	SelfTestTimeout time.Duration
	Doctor          *ResolvedDoctor
	Lifecycle       ResolvedLifecycle
}

// Resolve applies CLI > config > default precedence and validates the result
// fail-closed without filesystem, pipe or probe side effects.
func Resolve(opts ResolveOptions) (*Resolved, error) {
	file := opts.File
	if file != nil {
		if file.SchemaVersion != SchemaVersion {
			return nil, newError(CodeInvalidConfig, "schema_version must be 1", nil)
		}
	}

	res := &Resolved{
		Lifecycle: ResolvedLifecycle{RequireConsent: true},
	}
	if file != nil {
		res.SchemaVersion = file.SchemaVersion
	}

	// state_dir
	if opts.Overrides.StateDir != nil {
		res.StateDir = strings.TrimSpace(*opts.Overrides.StateDir)
		if res.StateDir == "" {
			return nil, newError(CodeInvalidConfig, "state_dir is required (--state-dir is required)", nil)
		}
		res.StateDirSource = "cli"
	} else if file != nil && strings.TrimSpace(file.StateDir) != "" {
		res.StateDir = strings.TrimSpace(file.StateDir)
		res.StateDirSource = "config"
	} else {
		return nil, newError(CodeInvalidConfig, "state_dir is required (--state-dir is required)", nil)
	}
	if hasControlChars(res.StateDir) {
		return nil, newError(CodeInvalidConfig, "state_dir contains control characters", nil)
	}
	if !filepath.IsAbs(res.StateDir) {
		return nil, newError(CodeInvalidConfig, "state_dir must be an absolute path (--state-dir)", nil)
	}

	// user_sid (with read-compatible config alias "user")
	if opts.Overrides.UserSID != nil {
		res.UserSID = strings.TrimSpace(*opts.Overrides.UserSID)
		res.UserSIDSource = "cli"
	} else if file != nil {
		u1 := strings.TrimSpace(file.UserSID)
		u2 := strings.TrimSpace(file.User)
		if u1 != "" && u2 != "" && !strings.EqualFold(u1, u2) {
			return nil, newError(CodeInvalidConfig, "user_sid and user must not conflict", nil)
		}
		switch {
		case u1 != "":
			res.UserSID = u1
			res.UserSIDSource = "config"
		case u2 != "":
			res.UserSID = u2
			res.UserSIDSource = "config"
		}
	}
	if res.UserSID != "" {
		if hasControlChars(res.UserSID) {
			return nil, newError(CodeInvalidConfig, "user_sid contains control characters", nil)
		}
		if err := trust.ValidateSandboxSID(res.UserSID); err != nil {
			if trust.SIDErrorCode(err) == trust.CodeSIDBroadRejected {
				return nil, newError(CodeInvalidConfig, "user_sid must not be a broad or system principal", err)
			}
			return nil, newError(CodeInvalidConfig, "user_sid is invalid", err)
		}
	}

	// self_test_timeout
	if opts.Overrides.SelfTestTimeout != nil {
		if *opts.Overrides.SelfTestTimeout < 0 {
			return nil, newError(CodeInvalidConfig, "self-test-timeout (self_test_timeout) must not be negative", nil)
		}
		res.SelfTestTimeout = *opts.Overrides.SelfTestTimeout
	} else if file != nil && strings.TrimSpace(file.SelfTestTimeout) != "" {
		d, err := parseOptionalDuration("self-test-timeout (self_test_timeout)", file.SelfTestTimeout)
		if err != nil {
			return nil, err
		}
		res.SelfTestTimeout = d
	}

	// sandbox principals: CLI list overrides config list per field.
	var rawSIDs, rawAccounts []string
	if opts.Overrides.SandboxSIDs != nil {
		rawSIDs = opts.Overrides.SandboxSIDs
	} else if file != nil {
		rawSIDs = file.SandboxSIDs
	}
	if opts.Overrides.SandboxAccounts != nil {
		rawAccounts = opts.Overrides.SandboxAccounts
	} else if file != nil {
		rawAccounts = file.SandboxAccounts
	}
	for _, raw := range rawSIDs {
		sid := strings.TrimSpace(raw)
		if sid == "" || hasControlChars(sid) {
			return nil, newError(CodeInvalidConfig, "sandbox_sid is invalid", nil)
		}
		if err := trust.ValidateSandboxSID(sid); err != nil {
			if trust.SIDErrorCode(err) == trust.CodeSIDBroadRejected {
				return nil, newError(CodeInvalidConfig, "sandbox_sid must not be a broad or system principal", err)
			}
			return nil, newError(CodeInvalidConfig, "sandbox_sid is invalid", err)
		}
		if res.UserSID != "" && strings.EqualFold(sid, res.UserSID) {
			return nil, newError(CodeInvalidConfig, "sandbox_sid must not equal user_sid", nil)
		}
		res.SandboxSIDs = append(res.SandboxSIDs, sid)
	}
	for _, raw := range rawAccounts {
		acct := strings.TrimSpace(raw)
		if acct == "" || hasControlChars(acct) {
			return nil, newError(CodeInvalidConfig, "sandbox_account is invalid", nil)
		}
		res.SandboxAccounts = append(res.SandboxAccounts, acct)
	}
	if len(res.SandboxSIDs) == 0 && len(res.SandboxAccounts) == 0 {
		return nil, newError(CodeInvalidConfig, "at least one sandbox_sid or sandbox_account (--sandbox-sid/--sandbox-account) is required", nil)
	}
	if res.UserSID != "" && len(res.SandboxSIDs) == 0 {
		return nil, newError(CodeInvalidConfig, "at least one sandbox_sid is required when user_sid is set", nil)
	}

	// pipe_name
	if opts.Overrides.PipeName != nil {
		res.PipeName = strings.TrimSpace(*opts.Overrides.PipeName)
		res.PipeNameSource = "cli"
	} else if file != nil && strings.TrimSpace(file.PipeName) != "" {
		res.PipeName = strings.TrimSpace(file.PipeName)
		res.PipeNameSource = "config"
	} else if res.UserSID != "" {
		res.PipeNameSource = "auto"
	} else {
		res.PipeNameSource = "none"
	}
	if res.PipeName != "" {
		if hasControlChars(res.PipeName) {
			return nil, newError(CodeInvalidConfig, "pipe_name is invalid (--pipe-name/--pipe)", nil)
		}
		if err := controlpipe.ValidatePipeName(res.PipeName); err != nil {
			return nil, newError(CodeInvalidConfig, "pipe_name is invalid (--pipe-name/--pipe)", err)
		}
	} else if res.UserSID == "" {
		return nil, newError(CodeInvalidConfig, "pipe_name is required when user_sid is empty", nil)
	}

	// doctor: --doctor-config overrides the file's doctor section.
	doctorFile := opts.Overrides.Doctor
	if doctorFile == nil && file != nil {
		doctorFile = file.Doctor
	}
	if doctorFile != nil {
		rd, err := resolveDoctor(doctorFile, res.UserSID, opts.Deployment)
		if err != nil {
			return nil, err
		}
		res.Doctor = rd
	}

	// lifecycle/consent expectations (read-only).
	if file != nil && file.Lifecycle != nil {
		if err := resolveLifecycle(file.Lifecycle, &res.Lifecycle); err != nil {
			return nil, err
		}
	}

	return res, nil
}

func resolveLifecycle(lf *LifecycleFile, out *ResolvedLifecycle) error {
	out.Configured = true
	if lf.ExpectSchemaVersion != 0 {
		if lf.ExpectSchemaVersion < 0 || lf.ExpectSchemaVersion != lifecycle.SchemaVersion {
			return newError(CodeInvalidConfig, "lifecycle.expect_schema_version is unsupported", nil)
		}
		out.ExpectSchemaVersion = lf.ExpectSchemaVersion
	}
	if lf.ExpectConsentVersion != 0 {
		if lf.ExpectConsentVersion < 0 || lf.ExpectConsentVersion != lifecycle.ConsentVersion {
			return newError(CodeInvalidConfig, "lifecycle.expect_consent_version is unsupported", nil)
		}
		out.ExpectConsentVersion = lf.ExpectConsentVersion
	}
	out.RequireConsent = true
	if lf.RequireConsent != nil {
		if !*lf.RequireConsent {
			return newError(CodeInvalidConfig, "lifecycle.require_consent cannot be disabled", nil)
		}
		out.RequireConsent = *lf.RequireConsent
	}
	return nil
}

func resolveDoctor(df *DoctorFile, userSID string, deployment *Deployment) (*ResolvedDoctor, error) {
	enabled := true
	if df.Enabled != nil {
		enabled = *df.Enabled
	}
	probeTimeout, err := parseOptionalDuration("doctor.probe_timeout", df.ProbeTimeout)
	if err != nil {
		return nil, err
	}
	if probeTimeout > 0 && probeTimeout < time.Millisecond {
		return nil, newError(CodeInvalidConfig, "doctor.probe_timeout is too small", nil)
	}
	cacheTTL, err := parseOptionalDuration("doctor.cache_ttl", df.CacheTTL)
	if err != nil {
		return nil, err
	}
	if cacheTTL > doctor.MaxCacheTTL {
		return nil, newError(CodeInvalidConfig, "doctor.cache_ttl exceeds maximum", nil)
	}
	if cacheTTL > 0 && cacheTTL < time.Millisecond {
		return nil, newError(CodeInvalidConfig, "doctor.cache_ttl is too small", nil)
	}

	rd := &ResolvedDoctor{
		Enabled:         enabled,
		AllowRealProbes: df.AllowRealProbes,
		CacheEnabled:    df.CacheEnabled,
		CacheTTL:        cacheTTL,
		ProbeTimeout:    probeTimeout,
	}

	var realCfg *doctor.RealProbeConfig
	switch {
	case df.RealProbes != nil:
		if !df.AllowRealProbes {
			return nil, newError(CodeInvalidConfig, "doctor.real_probes requires doctor.allow_real_probes=true", nil)
		}
		cfg, fields, err := resolveRealProbes(df.RealProbes, userSID, deployment)
		if err != nil {
			return nil, err
		}
		realCfg = &cfg
		rd.RealProbesConfigured = true
		rd.RealProbeFields = fields
	case df.AllowRealProbes:
		return nil, newError(CodeInvalidConfig, "doctor.allow_real_probes requires doctor.real_probes configuration", nil)
	}

	if enabled {
		dcfg := &doctor.Config{
			DefaultProbeTimeout: probeTimeout,
			CacheTTL:            cacheTTL,
		}
		if df.CacheEnabled {
			dcfg.Cache = doctor.NewMemoryCache()
		}
		rd.DoctorConfig = dcfg
		rd.RealProbeConfig = realCfg
	}
	return rd, nil
}

func resolveRealProbes(rp *RealProbesFile, userSID string, deployment *Deployment) (doctor.RealProbeConfig, RealProbeFields, error) {
	var fields RealProbeFields
	fields.FSHelperExe = strings.TrimSpace(rp.FSHelperExe) != ""
	fields.FSHelperArgs = rp.FSHelperArgs != nil
	fields.ControlPlanePipeName = strings.TrimSpace(rp.ControlPlanePipeName) != ""
	fields.SrtWinPath = strings.TrimSpace(rp.SrtWinPath) != ""
	fields.SandboxSID = strings.TrimSpace(rp.SandboxSID) != ""
	fields.HolderPID = rp.HolderPID != 0
	fields.TempRoot = strings.TrimSpace(rp.TempRoot) != ""
	fields.HostSecretPath = strings.TrimSpace(rp.HostSecretPath) != ""
	fields.Timeout = strings.TrimSpace(rp.Timeout) != ""
	fields.ControlPlaneTimeout = strings.TrimSpace(rp.ControlPlaneTimeout) != ""
	fields.NetworkConnectTimeoutMS = rp.NetworkConnectTimeoutMS != 0
	fields.NetworkCurlMaxTimeSec = rp.NetworkCurlMaxTimeSec != 0

	exe, err := validateAbsPath("doctor.real_probes.fs_helper_exe", rp.FSHelperExe, true)
	if err != nil {
		return doctor.RealProbeConfig{}, fields, err
	}
	args := make([]string, 0, len(rp.FSHelperArgs))
	for _, a := range rp.FSHelperArgs {
		if hasControlChars(a) {
			return doctor.RealProbeConfig{}, fields, newError(CodeInvalidConfig, "doctor.real_probes.fs_helper_args contains control characters", nil)
		}
		args = append(args, a)
	}
	pipeName := strings.TrimSpace(rp.ControlPlanePipeName)
	if pipeName == "" {
		return doctor.RealProbeConfig{}, fields, newError(CodeInvalidConfig, "doctor.real_probes.control_plane_pipe_name is required", nil)
	}
	if hasControlChars(pipeName) {
		return doctor.RealProbeConfig{}, fields, newError(CodeInvalidConfig, "doctor.real_probes.control_plane_pipe_name is invalid", nil)
	}
	if err := controlpipe.ValidatePipeName(pipeName); err != nil {
		return doctor.RealProbeConfig{}, fields, newError(CodeInvalidConfig, "doctor.real_probes.control_plane_pipe_name is invalid", err)
	}
	sandboxSID := strings.TrimSpace(rp.SandboxSID)
	if deployment != nil && strings.TrimSpace(deployment.SandboxSID) != "" {
		unified := strings.TrimSpace(deployment.SandboxSID)
		if sandboxSID != "" && !strings.EqualFold(sandboxSID, unified) {
			return doctor.RealProbeConfig{}, fields, newError(CodeInvalidConfig, "doctor.real_probes.sandbox_sid conflicts with unified sandbox SID", nil)
		}
		if sandboxSID == "" {
			sandboxSID = unified
		}
	}
	if sandboxSID == "" {
		return doctor.RealProbeConfig{}, fields, newError(CodeInvalidConfig, "doctor.real_probes.sandbox_sid is required", nil)
	}
	if hasControlChars(sandboxSID) {
		return doctor.RealProbeConfig{}, fields, newError(CodeInvalidConfig, "doctor.real_probes.sandbox_sid is invalid", nil)
	}
	if err := trust.ValidateSandboxSID(sandboxSID); err != nil {
		if trust.SIDErrorCode(err) == trust.CodeSIDBroadRejected {
			return doctor.RealProbeConfig{}, fields, newError(CodeInvalidConfig, "doctor.real_probes.sandbox_sid must not be a broad or system principal", err)
		}
		return doctor.RealProbeConfig{}, fields, newError(CodeInvalidConfig, "doctor.real_probes.sandbox_sid is invalid", err)
	}
	if userSID != "" && strings.EqualFold(sandboxSID, userSID) {
		return doctor.RealProbeConfig{}, fields, newError(CodeInvalidConfig, "doctor.real_probes.sandbox_sid must not equal user_sid", nil)
	}
	tempRoot, err := validateAbsPath("doctor.real_probes.temp_root", rp.TempRoot, true)
	if err != nil {
		return doctor.RealProbeConfig{}, fields, err
	}
	absRoot, absErr := filepath.Abs(tempRoot)
	if absErr != nil || filepath.VolumeName(absRoot)+string(filepath.Separator) == absRoot {
		return doctor.RealProbeConfig{}, fields, newError(CodeInvalidConfig, "doctor.real_probes.temp_root must not be a drive root", absErr)
	}
	srtWin, err := validateAbsPath("doctor.real_probes.srt_win_path", rp.SrtWinPath, false)
	if err != nil {
		return doctor.RealProbeConfig{}, fields, err
	}
	if srtWin != "" {
		clean, perr := trust.ValidateTrustPath(srtWin)
		if perr != nil {
			return doctor.RealProbeConfig{}, fields, newError(CodeInvalidConfig, "doctor.real_probes.srt_win_path must be a local absolute path", nil)
		}
		srtWin = clean
	}
	if deployment != nil && strings.TrimSpace(deployment.SrtWinPath) != "" {
		unified, perr := trust.ValidateTrustPath(strings.TrimSpace(deployment.SrtWinPath))
		if perr != nil {
			return doctor.RealProbeConfig{}, fields, newError(CodeInvalidConfig, "unified srt-win deployment path is invalid", nil)
		}
		if srtWin != "" && !sameDeploymentPath(srtWin, unified) {
			return doctor.RealProbeConfig{}, fields, newError(CodeInvalidConfig, "doctor.real_probes.srt_win_path conflicts with unified srt-win deployment", nil)
		}
		if srtWin == "" {
			srtWin = unified
		}
	}
	hostSecret, err := validateAbsPath("doctor.real_probes.host_secret_path", rp.HostSecretPath, false)
	if err != nil {
		return doctor.RealProbeConfig{}, fields, err
	}
	if rp.HolderPID < 0 {
		return doctor.RealProbeConfig{}, fields, newError(CodeInvalidConfig, "doctor.real_probes.holder_pid must not be negative", nil)
	}
	timeout, err := parseOptionalDuration("doctor.real_probes.timeout", rp.Timeout)
	if err != nil {
		return doctor.RealProbeConfig{}, fields, err
	}
	cpTimeout, err := parseOptionalDuration("doctor.real_probes.control_plane_timeout", rp.ControlPlaneTimeout)
	if err != nil {
		return doctor.RealProbeConfig{}, fields, err
	}
	if rp.NetworkConnectTimeoutMS < 0 {
		return doctor.RealProbeConfig{}, fields, newError(CodeInvalidConfig, "doctor.real_probes.network_connect_timeout_ms must not be negative", nil)
	}
	if rp.NetworkCurlMaxTimeSec < 0 {
		return doctor.RealProbeConfig{}, fields, newError(CodeInvalidConfig, "doctor.real_probes.network_curl_max_time_sec must not be negative", nil)
	}
	cfg := doctor.RealProbeConfig{
		SrtWinPath:              srtWin,
		TempRoot:                tempRoot,
		HolderPID:               rp.HolderPID,
		SandboxSID:              sandboxSID,
		HostSecretPath:          hostSecret,
		Timeout:                 timeout,
		FSHelperExe:             exe,
		FSHelperArgs:            args,
		ControlPlanePipeName:    pipeName,
		ControlPlaneTimeout:     cpTimeout,
		NetworkConnectTimeoutMS: rp.NetworkConnectTimeoutMS,
		NetworkCurlMaxTimeSec:   rp.NetworkCurlMaxTimeSec,
	}
	return cfg, fields, nil
}

func sameDeploymentPath(a, b string) bool {
	return strings.EqualFold(filepath.Clean(strings.TrimSpace(a)), filepath.Clean(strings.TrimSpace(b)))
}

func validateAbsPath(field, raw string, required bool) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		if required {
			return "", newError(CodeInvalidConfig, field+" is required", nil)
		}
		return "", nil
	}
	if hasControlChars(s) {
		return "", newError(CodeInvalidConfig, field+" contains control characters", nil)
	}
	if !filepath.IsAbs(s) {
		return "", newError(CodeInvalidConfig, field+" must be an absolute path", nil)
	}
	return s, nil
}

func parseOptionalDuration(field, raw string) (time.Duration, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, newError(CodeInvalidConfig, field+" is not a valid duration", err)
	}
	if d < 0 {
		return 0, newError(CodeInvalidConfig, field+" must not be negative", nil)
	}
	return d, nil
}

func hasControlChars(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

// DaemonConfig maps the resolved configuration onto daemon.Config. It does
// not inject probes or perform any I/O; callers still call daemon.New/Start.
func (r *Resolved) DaemonConfig() daemon.Config {
	cfg := daemon.Config{
		StateDir: r.StateDir,
		PipeName: r.PipeName,
		Security: controlpipe.SecurityConfig{
			UserSID:         r.UserSID,
			SandboxSIDs:     append([]string(nil), r.SandboxSIDs...),
			SandboxAccounts: append([]string(nil), r.SandboxAccounts...),
		},
		SelfTestTimeout: r.SelfTestTimeout,
	}
	if r.Doctor != nil && r.Doctor.Enabled {
		if r.Doctor.DoctorConfig != nil {
			c := *r.Doctor.DoctorConfig
			c.Registry = nil
			cfg.DoctorConfig = &c
		}
		if r.Doctor.RealProbeConfig != nil {
			rp := *r.Doctor.RealProbeConfig
			rp.FSHelperArgs = append([]string(nil), rp.FSHelperArgs...)
			cfg.RealProbeConfig = &rp
		}
	}
	return cfg
}
