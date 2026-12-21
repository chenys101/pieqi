package sandbox

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/chenys101/pieqi/sandboxd/trust"
)

// Contract v5 P2: `pieqi sandbox setup --register` orchestration.
//
// The setup flow is intentionally split into small injectable interfaces so
// unit tests never touch real HKLM, real ACLs or C:\ProgramData:
//
//  1. elevation check (no side effects when not elevated);
//  2. local absolute install directory/executable validation (reuses trust);
//  3. explicit protected DACL hardening + read-back verification + rollback;
//  4. trust verification of srt-win.exe (after ACL hardening);
//  5. optional sandbox SID discovery / exe status query (after trust);
//  6. 64-bit HKLM\SOFTWARE\pieqi\srt registration (Complete=0 first, Complete=1 last);
//  7. final resolver/registry verification.
//
// All failures are fail-closed and carry stable reason codes. Output never
// contains sandbox SID or token plaintext.

const (
	// SetupActionRegister is the default setup action (register/repair).
	SetupActionRegister = "register"
	// SetupActionUpgrade replaces an existing complete registry contract while
	// preserving the old complete contract on failure.
	SetupActionUpgrade = "upgrade"
	// SetupActionUninstall removes pieqi's registry contract after cleaning
	// pieqi-owned persistent grants (when srt-win is trusted).
	SetupActionUninstall = "uninstall"

	// SetupEnvUserSID is the explicit sandbox principal SID override env var
	// (same as PIEQI_SANDBOX_USER_SID used by doctor/wiring).
	SetupEnvUserSID = "PIEQI_SANDBOX_USER_SID"

	// SetupVersionUnknown is the explicit placeholder written when neither
	// --version nor srt-win status provides a version. The resolver requires a
	// non-empty version, so setup never guesses a real version.
	SetupVersionUnknown = "unknown"

	// Structured setup failure reason codes (stable, sanitized).
	SetupCodeElevationRequired      = "elevation_required"
	SetupCodeElevationCheckFailed   = "elevation_check_failed"
	SetupCodeUnsupportedAction      = "setup_unsupported_action"
	SetupCodeInstallPathInvalid     = "setup_install_path_invalid"
	SetupCodeInstallDirMissing      = "setup_install_dir_missing"
	SetupCodeInstallDirNotDirectory = "setup_install_dir_not_directory"
	SetupCodeInstallDirInaccessible = "setup_install_dir_inaccessible"
	SetupCodeInstallExeMissing      = "setup_install_exe_missing"
	SetupCodeInstallExeIsDirectory  = "setup_install_exe_is_directory"
	SetupCodeVersionInvalid         = "setup_version_invalid"
	SetupCodeACLInspectFailed       = "setup_acl_inspect_failed"
	SetupCodeACLHardenFailed        = "setup_acl_harden_failed"
	SetupCodeACLVerifyFailed        = "setup_acl_verify_failed"
	SetupCodeACLRollbackFailed      = "setup_acl_rollback_failed"
	SetupCodeTrustFailed            = "setup_trust_failed"
	SetupCodeSIDDiscoveryFailed     = "setup_sid_discovery_failed"
	SetupCodeRegistryReadFailed     = "setup_registry_read_failed"
	SetupCodeRegistrySecurityFailed = "setup_registry_security_failed"
	SetupCodeRegistryConflict       = "setup_registry_conflict"
	SetupCodeRegistryWriteFailed    = "setup_registry_write_failed"
	SetupCodeRegistryVerifyFailed   = "setup_registry_verify_failed"
	SetupCodeRegistryRollbackFailed = "setup_registry_rollback_failed"
	SetupCodeFinalVerifyFailed      = "setup_final_verify_failed"

	// Uninstall / upgrade structured reason codes.
	SetupCodeUpgradeNoContract          = "setup_upgrade_no_contract"
	SetupCodeUpgradeContractInvalid     = "setup_upgrade_contract_invalid"
	SetupCodeSrtWinUnverified           = "setup_uninstall_srt_unverified"
	SetupCodeGrantCleanerUnavailable    = "setup_uninstall_grant_cleaner_unavailable"
	SetupCodeGrantQueryFailed           = "setup_uninstall_grant_query_failed"
	SetupCodeGrantForgetFailed          = "setup_uninstall_grant_forget_failed"
	SetupCodeGrantResidual              = "setup_uninstall_grant_residual"
	SetupCodeRegistryDeleteFailed       = "setup_registry_delete_failed"
	SetupCodeRegistryDeleteVerifyFailed = "setup_registry_delete_verify_failed"
)

const (
	setupStepOK      = "ok"
	setupStepFailed  = "failed"
	setupStepSkipped = "skipped"

	aclTrusteeSystem     = "SYSTEM"
	aclTrusteeAdmins     = "Administrators"
	aclTrusteeUsers      = "Users"
	aclTrusteeAuthUsers  = "Authenticated Users"
	aclTrusteeSandbox    = "srt-sandbox"
	aclTrusteeOther      = "other"
	aclTypeAllow         = "allow"
	aclTypeDeny          = "deny"
	aclTypeOther         = "other"
	aclAccessFull        = "full"
	aclAccessReadExecute = "read_execute"
	aclAccessWrite       = "write"
	aclAccessMixed       = "custom"
)

// ACLACE is a sanitized ACE summary: trustees are role aliases, never raw SIDs.
type ACLACE struct {
	Type      string `json:"type"`
	Trustee   string `json:"trustee"`
	Access    string `json:"access,omitempty"`
	ReadExec  bool   `json:"read_execute,omitempty"`
	Write     bool   `json:"write,omitempty"`
	Inherited bool   `json:"inherited,omitempty"`
}

// ACLSummary is a sanitized DACL summary safe for CLI/JSON output.
type ACLSummary struct {
	Protected        bool     `json:"protected"`
	Owner            string   `json:"owner,omitempty"`
	ACEs             []ACLACE `json:"aces,omitempty"`
	InheritedACE     bool     `json:"inherited_ace,omitempty"`
	NonAdminWrite    bool     `json:"non_admin_write,omitempty"`
	UsersReadExec    bool     `json:"users_read_exec,omitempty"`
	SandboxReadExec  bool     `json:"sandbox_read_exec,omitempty"`
	SandboxDenyWrite bool     `json:"sandbox_deny_write,omitempty"`
}

// ACLState carries the raw rollback material (SDDL) plus a sanitized summary.
// SDDL is intentionally excluded from JSON/log serialization.
type ACLState struct {
	SDDL    string     `json:"-"`
	Summary ACLSummary `json:"summary"`
}

// ACLHardenOptions describes the target DACL for one path.
type ACLHardenOptions struct {
	IsDir      bool   `json:"is_dir"`
	SandboxSID string `json:"-"`
}

// ACLController abstracts protected-DACL inspect/harden/restore operations.
type ACLController interface {
	Inspect(path, sandboxSID string) (ACLState, error)
	Harden(path string, opts ACLHardenOptions) (ACLState, error)
	Restore(path string, state ACLState) error
}

// SetupRegistry abstracts the 64-bit HKLM\SOFTWARE\pieqi\srt contract writer.
// EnsureKey creates/opens the key and applies its explicit security descriptor.
// WriteDWORD/WriteString write individual values; Complete is written by the
// orchestrator (0 before other values, 1 only after verification).
type SetupRegistry interface {
	Read() (SrtContract, bool, error)
	EnsureKey() (created bool, err error)
	WriteDWORD(name string, value uint32) error
	WriteString(name, value string) error
	DeleteKey() error
}

// ElevationChecker reports whether the current process has an elevated admin
// token.
type ElevationChecker interface {
	IsElevated() (bool, error)
}

// SrtWinStatus is the optional status/version information queried from a
// trusted srt-win executable. SID is never serialized.
type SrtWinStatus struct {
	Version string `json:"version,omitempty"`
	SID     string `json:"-"`
}

// PersistentGrantStatus is the read-only persistent-grant view parsed from a
// trusted `srt-win status` JSON output.
type PersistentGrantStatus struct {
	State   string   `json:"state,omitempty"`
	Roots   []string `json:"roots,omitempty"`
	Pending []string `json:"pending,omitempty"`
}

// GrantForgetResult is the per-root outcome of `srt-win acl forget --json`.
type GrantForgetResult struct {
	Path   string `json:"path"`
	Status string `json:"status"` // "removed" or "absent" (idempotent)
}

// PersistentGrantManager abstracts querying and cleaning srt-win persistent
// grants. Implementations MUST only be invoked after the srt-win executable
// has passed trust verification.
type PersistentGrantManager interface {
	ListPersistentGrants(srtWinPath string) (PersistentGrantStatus, error)
	ForgetPersistentGrant(srtWinPath, root string) (GrantForgetResult, error)
}

// GrantOwnership classifies whether a persistent grant root was created by
// pieqi. known=false means ownership cannot be determined; callers must not
// delete such roots and must report them as residual.
type GrantOwnership interface {
	Owns(root string) (owned bool, known bool)
}

// SetupGrantResidual is a persistent grant root that was deliberately not
// forgotten during uninstall.
type SetupGrantResidual struct {
	Path   string `json:"path"`
	Reason string `json:"reason"` // ownership_unknown | not_pieqi_owned | forget_failed | pending
}

// SetupGrantReport is the structured uninstall grant-cleanup report.
type SetupGrantReport struct {
	Status     string               `json:"status"` // cleaned | skipped_unverified | residual | failed
	State      string               `json:"state,omitempty"`
	ReasonCode string               `json:"reason_code,omitempty"`
	Note       string               `json:"note,omitempty"`
	Found      []string             `json:"found,omitempty"`
	Cleaned    []string             `json:"cleaned,omitempty"`
	Residual   []SetupGrantResidual `json:"residual,omitempty"`
}

// SetupDeps injects all system operations used by RunSetup.
type SetupDeps struct {
	Elevation     ElevationChecker
	ACL           ACLController
	Registry      SetupRegistry
	TrustVerifier TrustVerifier
	SIDDiscoverer func(srtWinPath string) (string, error)
	ExeStatus     func(srtWinPath string) (SrtWinStatus, error)
	Resolver      SrtWinResolver
	Getenv        func(string) string
	// Grants/GrantOwnership are used by --uninstall only. Tests inject fakes;
	// production uses the trusted srt-win CLI and pieqi's on-disk ledgers.
	Grants         PersistentGrantManager
	GrantOwnership GrantOwnership
}

// SetupOptions configures one setup run.
type SetupOptions struct {
	Action string
	// InstallDir is the optional explicit install directory. When empty the
	// directory of LegacyDefaultPath is used.
	InstallDir string
	// Version is an optional explicit version override; never guessed.
	Version string
	// Force allows replacing an inconsistent existing registry contract.
	Force bool
	// LegacyDefaultPath overrides trust.DefaultLegacySrtWinPath (tests).
	LegacyDefaultPath string
}

type SetupStep struct {
	Name       string `json:"name"`
	Status     string `json:"status"`
	ReasonCode string `json:"reason_code,omitempty"`
	Detail     string `json:"detail,omitempty"`
}

type ACLTransition struct {
	Before     *ACLSummary `json:"before,omitempty"`
	After      *ACLSummary `json:"after,omitempty"`
	Hardened   bool        `json:"hardened"`
	RolledBack bool        `json:"rolled_back,omitempty"`
}

type SetupACLReport struct {
	Dir               ACLTransition `json:"dir"`
	Exe               ACLTransition `json:"exe"`
	SandboxSIDApplied bool          `json:"sandbox_sid_applied"`
	SandboxSIDSource  string        `json:"sandbox_sid_source,omitempty"`
	SandboxSIDNote    string        `json:"sandbox_sid_note,omitempty"`
}

type SetupRegistryReport struct {
	Action      string `json:"action,omitempty"`
	Security    string `json:"security,omitempty"`
	Schema      uint32 `json:"schema"`
	InstallPath string `json:"install_path,omitempty"`
	Version     string `json:"version,omitempty"`
	ExeSHA256   string `json:"exe_sha256,omitempty"`
	Complete    uint32 `json:"complete"`
	RolledBack  bool   `json:"rolled_back,omitempty"`
}

type SetupFinalReport struct {
	OK             bool   `json:"ok"`
	ResolverSource string `json:"resolver_source,omitempty"`
	Version        string `json:"version,omitempty"`
	ExeSHA256      string `json:"exe_sha256,omitempty"`
	ReasonCode     string `json:"reason_code,omitempty"`
}

// SetupResult is the structured text/JSON output of setup.
type SetupResult struct {
	OK                bool                 `json:"ok"`
	Action            string               `json:"action"`
	ReasonCode        string               `json:"reason_code,omitempty"`
	Reason            string               `json:"reason,omitempty"`
	ReasonCodes       []string             `json:"reason_codes,omitempty"`
	Steps             []SetupStep          `json:"steps"`
	InstallDir        string               `json:"install_dir,omitempty"`
	ExePath           string               `json:"exe_path,omitempty"`
	ExeSHA256         string               `json:"exe_sha256,omitempty"`
	Version           string               `json:"version,omitempty"`
	VersionSource     string               `json:"version_source,omitempty"`
	ACL               SetupACLReport       `json:"acl"`
	Registry          *SetupRegistryReport `json:"registry,omitempty"`
	ResolverSource    string               `json:"resolver_source,omitempty"`
	FinalVerification *SetupFinalReport    `json:"final_verification,omitempty"`
	Grants            *SetupGrantReport    `json:"grants,omitempty"`
	Boundaries        []string             `json:"boundaries,omitempty"`
	Warnings          []string             `json:"warnings,omitempty"`
}

func newSetupResult(action string) SetupResult {
	return SetupResult{Action: action, Steps: []SetupStep{}}
}

func (r *SetupResult) addStep(name, status, code, detail string) {
	r.Steps = append(r.Steps, SetupStep{Name: name, Status: status, ReasonCode: code, Detail: detail})
}

func (r *SetupResult) addReasonCode(code string) {
	if code == "" {
		return
	}
	for _, c := range r.ReasonCodes {
		if c == code {
			return
		}
	}
	r.ReasonCodes = append(r.ReasonCodes, code)
}

func (r *SetupResult) addWarning(msg string) {
	msg = strings.TrimSpace(msg)
	if msg == "" {
		return
	}
	for _, w := range r.Warnings {
		if w == msg {
			return
		}
	}
	r.Warnings = append(r.Warnings, msg)
}

func (r *SetupResult) fail(step, code, reason string) SetupResult {
	r.OK = false
	r.ReasonCode = code
	r.Reason = reason
	r.addReasonCode(code)
	r.addStep(step, setupStepFailed, code, reason)
	return *r
}

func summaryPtr(s ACLSummary) *ACLSummary {
	c := s
	c.ACEs = append([]ACLACE(nil), s.ACEs...)
	return &c
}

func normalizeSetupDeps(deps SetupDeps) SetupDeps {
	if deps.Getenv == nil {
		deps.Getenv = os.Getenv
	}
	return deps
}

// VerifyHardenedACL checks the read-back DACL summary against the setup policy:
// trusted owner, protected DACL (no inherited ACEs), no write allow for any
// non-admin trustee, Users (or Authenticated Users) RX only, and (when a
// sandbox SID is expected) srt-sandbox RX plus explicit DENY write/delete/etc.
func VerifyHardenedACL(summary ACLSummary, sandboxSIDExpected bool) error {
	if !summary.Protected {
		return errors.New("DACL is not protected")
	}
	if summary.Owner != aclTrusteeSystem && summary.Owner != aclTrusteeAdmins {
		return errors.New("owner is not SYSTEM or Administrators")
	}
	if summary.InheritedACE {
		return errors.New("DACL contains inherited ACE")
	}
	if summary.NonAdminWrite {
		return errors.New("non-admin write ACE present")
	}
	usersRX := false
	sandboxRX := false
	sandboxDeny := false
	for _, ace := range summary.ACEs {
		if ace.Inherited {
			return errors.New("DACL contains inherited ACE")
		}
		if ace.Type == aclTypeAllow && ace.Write {
			if ace.Trustee != aclTrusteeSystem && ace.Trustee != aclTrusteeAdmins {
				return errors.New("non-admin trustee has write access")
			}
		}
		if ace.Type == aclTypeAllow && ace.ReadExec && !ace.Write {
			switch ace.Trustee {
			case aclTrusteeUsers, aclTrusteeAuthUsers:
				usersRX = true
			case aclTrusteeSandbox:
				sandboxRX = true
			}
		}
		if ace.Type == aclTypeDeny && ace.Write && ace.Trustee == aclTrusteeSandbox {
			sandboxDeny = true
		}
	}
	if !usersRX && !summary.UsersReadExec {
		return errors.New("Users read/execute ACE is missing")
	}
	if sandboxSIDExpected {
		if !sandboxRX && !summary.SandboxReadExec {
			return errors.New("srt-sandbox read/execute ACE is missing")
		}
		if !sandboxDeny && !summary.SandboxDenyWrite {
			return errors.New("srt-sandbox explicit deny-write ACE is missing")
		}
	}
	return nil
}

func aclHardenedEnough(summary ACLSummary, sandboxSID string) bool {
	return VerifyHardenedACL(summary, strings.TrimSpace(sandboxSID) != "") == nil
}

func isVolumeRootPath(clean string) bool {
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

func sameSetupPath(a, b string) bool {
	return strings.EqualFold(filepath.Clean(strings.TrimSpace(a)), filepath.Clean(strings.TrimSpace(b)))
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

func contractMatches(existing, desired SrtContract) bool {
	return existing.Complete == 1 && contractFieldsMatch(existing, desired)
}

func contractFieldsMatch(existing, desired SrtContract) bool {
	return existing.Schema == desired.Schema &&
		sameSetupPath(existing.InstallPath, desired.InstallPath) &&
		strings.TrimSpace(existing.Version) == desired.Version &&
		strings.EqualFold(strings.TrimSpace(existing.ExeSHA256), desired.ExeSHA256)
}

// RunSetup executes the ordered, idempotent, fail-closed setup flow.
func RunSetup(opts SetupOptions, deps SetupDeps) SetupResult {
	deps = normalizeSetupDeps(deps)
	action := strings.TrimSpace(opts.Action)
	if action == "" || action == "migrate" {
		action = SetupActionRegister
	}
	res := newSetupResult(action)
	if action == SetupActionUninstall {
		return runSetupUninstall(res, opts, deps)
	}
	if action != SetupActionRegister && action != SetupActionUpgrade {
		return res.fail("parse", SetupCodeUnsupportedAction, "unsupported setup action")
	}
	isUpgrade := action == SetupActionUpgrade

	// (a) Elevation check first: non-elevated runs must have zero side effects.
	if deps.Elevation == nil {
		return res.fail("elevation", SetupCodeElevationCheckFailed, "elevation checker is not configured")
	}
	elevated, err := deps.Elevation.IsElevated()
	if err != nil {
		return res.fail("elevation", SetupCodeElevationCheckFailed, "cannot determine process elevation")
	}
	if !elevated {
		return res.fail("elevation", SetupCodeElevationRequired,
			"administrator elevation is required; rerun pieqi sandbox setup from an elevated terminal")
	}
	res.addStep("elevation", setupStepOK, "", "elevated administrator token")

	// Upgrade requires an existing complete, well-formed registry contract and
	// validates it before touching ACLs or trust state.
	var upgradeExisting SrtContract
	if isUpgrade {
		if deps.Registry == nil {
			return res.fail("upgrade_precheck", SetupCodeRegistryReadFailed, "registry store is not configured")
		}
		existing, found, rerr := deps.Registry.Read()
		if rerr != nil {
			code := ResolverErrorCode(rerr)
			if code == "" {
				code = SetupCodeRegistryReadFailed
			}
			return res.fail("upgrade_precheck", code, "cannot read existing srt registry contract")
		}
		if !found {
			return res.fail("upgrade_precheck", SetupCodeUpgradeNoContract,
				"no existing srt registry contract to upgrade; use --register for first installation")
		}
		if existing.Complete != 1 {
			return res.fail("upgrade_precheck", SetupCodeUpgradeContractInvalid,
				"existing srt registry contract is incomplete; use --register --force to repair")
		}
		cleanExistingInstall, perr := trust.ValidateTrustPath(existing.InstallPath)
		if perr != nil || isVolumeRootPath(cleanExistingInstall) ||
			existing.Schema != SrtContractSchema ||
			strings.TrimSpace(existing.Version) == "" ||
			hasControlRune(existing.Version) ||
			!isHexSHA256(strings.TrimSpace(existing.ExeSHA256)) {
			return res.fail("upgrade_precheck", SetupCodeUpgradeContractInvalid,
				"existing srt registry contract is invalid")
		}
		upgradeExisting = existing
		res.addStep("upgrade_precheck", setupStepOK, "", "existing srt registry contract validated")
	}

	explicitVersion := strings.TrimSpace(opts.Version)
	if explicitVersion != "" && hasControlRune(explicitVersion) {
		return res.fail("resolve_install", SetupCodeVersionInvalid, "version contains control characters")
	}

	// (b) Locate and validate the install directory/executable.
	legacy := strings.TrimSpace(opts.LegacyDefaultPath)
	if legacy == "" {
		legacy = trust.DefaultLegacySrtWinPath
	}
	dirRaw := strings.TrimSpace(opts.InstallDir)
	if dirRaw == "" {
		dirRaw = filepath.Dir(legacy)
	}
	cleanDir, err := trust.ValidateTrustPath(dirRaw)
	if err != nil {
		code := TrustErrorCode(err)
		if code == "" {
			code = SetupCodeInstallPathInvalid
		}
		return res.fail("resolve_install", code, "install directory is not a local absolute fixed path")
	}
	if isVolumeRootPath(cleanDir) {
		return res.fail("resolve_install", SetupCodeInstallPathInvalid, "install directory must not be a volume root")
	}
	if fi, err := os.Stat(cleanDir); err != nil {
		if os.IsNotExist(err) {
			return res.fail("resolve_install", SetupCodeInstallDirMissing, "install directory does not exist")
		}
		return res.fail("resolve_install", SetupCodeInstallDirInaccessible, "install directory is not accessible")
	} else if !fi.IsDir() {
		return res.fail("resolve_install", SetupCodeInstallDirNotDirectory, "install path is not a directory")
	}
	if err := trust.CheckPathNoReparse(cleanDir); err != nil {
		code := TrustErrorCode(err)
		if code == "" {
			code = SetupCodeInstallPathInvalid
		}
		return res.fail("resolve_install", code, "install directory path contains a reparse point")
	}
	exePath := filepath.Join(cleanDir, trust.SrtExecutableName)
	cleanExe, err := trust.ValidateTrustPath(exePath)
	if err != nil {
		code := TrustErrorCode(err)
		if code == "" {
			code = SetupCodeInstallPathInvalid
		}
		return res.fail("resolve_install", code, "srt-win executable path is invalid")
	}
	if fi, err := os.Stat(cleanExe); err != nil {
		if os.IsNotExist(err) {
			return res.fail("resolve_install", SetupCodeInstallExeMissing, "srt-win executable does not exist in install directory")
		}
		return res.fail("resolve_install", SetupCodeInstallExeMissing, "srt-win executable is not accessible")
	} else if fi.IsDir() {
		return res.fail("resolve_install", SetupCodeInstallExeIsDirectory, "srt-win executable path is a directory")
	}
	if err := trust.CheckPathNoReparse(cleanExe); err != nil {
		code := TrustErrorCode(err)
		if code == "" {
			code = SetupCodeInstallPathInvalid
		}
		return res.fail("resolve_install", code, "srt-win executable path contains a reparse point")
	}
	res.InstallDir = cleanDir
	res.ExePath = cleanExe
	res.addStep("resolve_install", setupStepOK, "", "local absolute install directory and executable validated")

	// (c) ACL hardening (before trust verification). Explicit env SID is the
	// only SID source available before trust; status-based discovery happens
	// only after trust verification passes.
	envSID := strings.TrimSpace(deps.Getenv(SetupEnvUserSID))
	if envSID != "" {
		if err := ValidateSandboxSID(envSID); err != nil {
			code := SIDErrorCode(err)
			if code == "" {
				code = SIDCodeInvalid
			}
			return res.fail("acl_harden", code, "PIEQI_SANDBOX_USER_SID is invalid")
		}
	}
	if deps.ACL == nil {
		return res.fail("acl_harden", SetupCodeACLInspectFailed, "ACL controller is not configured")
	}
	dirBefore, err := deps.ACL.Inspect(cleanDir, envSID)
	if err != nil {
		return res.fail("acl_harden", SetupCodeACLInspectFailed, "cannot inspect install directory ACL")
	}
	exeBefore, err := deps.ACL.Inspect(cleanExe, envSID)
	if err != nil {
		return res.fail("acl_harden", SetupCodeACLInspectFailed, "cannot inspect srt-win executable ACL")
	}
	res.ACL.Dir.Before = summaryPtr(dirBefore.Summary)
	res.ACL.Exe.Before = summaryPtr(exeBefore.Summary)

	dirTouched := false
	exeTouched := false
	rollbackACL := func() bool {
		allOK := true
		if dirTouched {
			if err := deps.ACL.Restore(cleanDir, dirBefore); err != nil {
				allOK = false
				res.addReasonCode(SetupCodeACLRollbackFailed)
				res.addWarning("ACL rollback failed for install directory")
			} else {
				res.ACL.Dir.RolledBack = true
			}
		}
		if exeTouched {
			if err := deps.ACL.Restore(cleanExe, exeBefore); err != nil {
				allOK = false
				res.addReasonCode(SetupCodeACLRollbackFailed)
				res.addWarning("ACL rollback failed for srt-win executable")
			} else {
				res.ACL.Exe.RolledBack = true
			}
		}
		return allOK
	}

	if !aclHardenedEnough(dirBefore.Summary, envSID) {
		dirTouched = true
		if _, err := deps.ACL.Harden(cleanDir, ACLHardenOptions{IsDir: true, SandboxSID: envSID}); err != nil {
			rollbackACL()
			return res.fail("acl_harden", SetupCodeACLHardenFailed, "failed to harden install directory DACL")
		}
	}
	if !aclHardenedEnough(exeBefore.Summary, envSID) {
		exeTouched = true
		if _, err := deps.ACL.Harden(cleanExe, ACLHardenOptions{IsDir: false, SandboxSID: envSID}); err != nil {
			rollbackACL()
			return res.fail("acl_harden", SetupCodeACLHardenFailed, "failed to harden srt-win executable DACL")
		}
	}

	// Immediate read-back verification; fail-closed with rollback.
	dirReadBack, err := deps.ACL.Inspect(cleanDir, envSID)
	if err != nil {
		rollbackACL()
		return res.fail("acl_harden", SetupCodeACLVerifyFailed, "cannot read back install directory DACL")
	}
	if err := VerifyHardenedACL(dirReadBack.Summary, envSID != ""); err != nil {
		rollbackACL()
		return res.fail("acl_harden", SetupCodeACLVerifyFailed, "install directory DACL verification failed: "+err.Error())
	}
	exeReadBack, err := deps.ACL.Inspect(cleanExe, envSID)
	if err != nil {
		rollbackACL()
		return res.fail("acl_harden", SetupCodeACLVerifyFailed, "cannot read back srt-win executable DACL")
	}
	if err := VerifyHardenedACL(exeReadBack.Summary, envSID != ""); err != nil {
		rollbackACL()
		return res.fail("acl_harden", SetupCodeACLVerifyFailed, "srt-win executable DACL verification failed: "+err.Error())
	}
	res.ACL.Dir.After = summaryPtr(dirReadBack.Summary)
	res.ACL.Exe.After = summaryPtr(exeReadBack.Summary)
	res.ACL.Dir.Hardened = dirTouched
	res.ACL.Exe.Hardened = exeTouched
	res.ACL.SandboxSIDApplied = envSID != ""
	if envSID != "" {
		res.ACL.SandboxSIDSource = "env"
	}
	res.addStep("acl_harden", setupStepOK, "", "protected DACL hardened and verified")

	// (d) Trust verification after ACL hardening.
	if deps.TrustVerifier == nil {
		rollbackACL()
		return res.fail("trust_verify", SetupCodeTrustFailed, "trust verifier is not configured")
	}
	trusted, err := deps.TrustVerifier.Verify(cleanExe)
	if err != nil {
		rollbackACL()
		code := TrustErrorCode(err)
		if code == "" {
			code = SetupCodeTrustFailed
		}
		reason := "srt-win trust verification failed"
		if msg := strings.TrimSpace(err.Error()); msg != "" {
			reason += ": " + msg
		}
		return res.fail("trust_verify", code, reason)
	}
	if !isHexSHA256(strings.TrimSpace(trusted.SHA256)) {
		rollbackACL()
		return res.fail("trust_verify", SetupCodeTrustFailed, "trusted executable hash is invalid")
	}
	exeSHA := strings.ToLower(strings.TrimSpace(trusted.SHA256))
	res.ExeSHA256 = exeSHA
	res.addStep("trust_verify", setupStepOK, "", "trusted executable identity verified")

	// (e) Optional sandbox SID discovery / exe status query after trust passes.
	sid := envSID
	sidSource := ""
	if sid != "" {
		sidSource = "env"
	}
	if sid == "" && deps.SIDDiscoverer != nil {
		discovered, derr := deps.SIDDiscoverer(cleanExe)
		if derr != nil {
			code := SIDErrorCode(derr)
			if code == "" {
				code = SetupCodeSIDDiscoveryFailed
			}
			res.addWarning("sandbox SID discovery failed (" + code + "); continuing without srt-sandbox ACE")
		} else {
			discovered = strings.TrimSpace(discovered)
			if discovered != "" {
				if verr := ValidateSandboxSID(discovered); verr != nil {
					code := SIDErrorCode(verr)
					if code == "" {
						code = SIDCodeInvalid
					}
					res.addWarning("discovered sandbox SID is invalid (" + code + "); continuing without srt-sandbox ACE")
				} else {
					sid = discovered
					sidSource = "discovered"
				}
			}
		}
	}
	statusVersion := ""
	if deps.ExeStatus != nil {
		st, serr := deps.ExeStatus(cleanExe)
		if serr != nil {
			res.addWarning("srt-win status/version query failed; using explicit --version or placeholder")
		} else {
			v := strings.TrimSpace(st.Version)
			if v != "" {
				if hasControlRune(v) {
					res.addWarning("srt-win reported an invalid version; ignoring")
				} else {
					statusVersion = v
				}
			}
		}
	}
	if sid != "" && !res.ACL.SandboxSIDApplied {
		// Apply the sandbox SID ACE now that the verified exe provided it.
		dirTouched = true
		exeTouched = true
		if _, err := deps.ACL.Harden(cleanDir, ACLHardenOptions{IsDir: true, SandboxSID: sid}); err != nil {
			rollbackACL()
			return res.fail("status_sid", SetupCodeACLHardenFailed, "failed to apply sandbox SID ACE to install directory DACL")
		}
		if _, err := deps.ACL.Harden(cleanExe, ACLHardenOptions{IsDir: false, SandboxSID: sid}); err != nil {
			rollbackACL()
			return res.fail("status_sid", SetupCodeACLHardenFailed, "failed to apply sandbox SID ACE to srt-win executable DACL")
		}
		dirRB, err := deps.ACL.Inspect(cleanDir, sid)
		if err != nil || VerifyHardenedACL(dirRB.Summary, true) != nil {
			rollbackACL()
			return res.fail("status_sid", SetupCodeACLVerifyFailed, "install directory DACL verification failed after sandbox SID ACE")
		}
		exeRB, err := deps.ACL.Inspect(cleanExe, sid)
		if err != nil || VerifyHardenedACL(exeRB.Summary, true) != nil {
			rollbackACL()
			return res.fail("status_sid", SetupCodeACLVerifyFailed, "srt-win executable DACL verification failed after sandbox SID ACE")
		}
		trusted2, terr := deps.TrustVerifier.Verify(cleanExe)
		if terr != nil {
			rollbackACL()
			code := TrustErrorCode(terr)
			if code == "" {
				code = SetupCodeTrustFailed
			}
			return res.fail("status_sid", code, "srt-win trust verification failed after sandbox SID ACE")
		}
		if !strings.EqualFold(strings.TrimSpace(trusted2.SHA256), exeSHA) {
			rollbackACL()
			return res.fail("status_sid", SetupCodeTrustFailed, "executable hash changed after ACL update")
		}
		res.ACL.Dir.After = summaryPtr(dirRB.Summary)
		res.ACL.Exe.After = summaryPtr(exeRB.Summary)
		res.ACL.Dir.Hardened = true
		res.ACL.Exe.Hardened = true
		res.ACL.SandboxSIDApplied = true
		res.ACL.SandboxSIDSource = "discovered"
	}
	if sid == "" {
		res.ACL.SandboxSIDApplied = false
		res.ACL.SandboxSIDNote = "sandbox SID unavailable; ACL hardened without srt-sandbox ACE; rerun setup after srt-win account is provisioned or rely on srt-win profile grant, then verify with pieqi sandbox doctor"
		res.addWarning("sandbox_sid_not_applied: " + res.ACL.SandboxSIDNote)
	} else if sidSource != "" {
		res.ACL.SandboxSIDSource = sidSource
	}

	version := explicitVersion
	versionSource := "flag"
	if version == "" {
		if statusVersion != "" {
			version = statusVersion
			versionSource = "status"
		} else {
			version = SetupVersionUnknown
			versionSource = "placeholder"
		}
	}
	res.Version = version
	res.VersionSource = versionSource
	res.addStep("status_sid", setupStepOK, "", "sandbox SID/version discovery completed")

	// (f) Registry registration / upgrade: explicit DACL, 64-bit view,
	// Complete=0 first, Complete=1 last after read-back verification.
	if deps.Registry == nil {
		return res.fail("registry_register", SetupCodeRegistryReadFailed, "registry store is not configured")
	}
	var existing SrtContract
	var found bool
	if isUpgrade {
		existing = upgradeExisting
		found = true
	} else {
		var rerr error
		existing, found, rerr = deps.Registry.Read()
		if rerr != nil {
			code := ResolverErrorCode(rerr)
			if code == "" {
				code = SetupCodeRegistryReadFailed
			}
			return res.fail("registry_register", code, "cannot read existing srt registry contract")
		}
	}
	desired := SrtContract{
		Schema:      SrtContractSchema,
		InstallPath: cleanDir,
		Version:     version,
		ExeSHA256:   exeSHA,
		Complete:    1,
	}

	regCreated := false
	regModified := false
	regRollbackDone := false
	rollbackRegistry := func(forceZero bool) bool {
		if !regModified || regRollbackDone {
			return true
		}
		if regCreated {
			if err := deps.Registry.DeleteKey(); err != nil {
				res.addReasonCode(SetupCodeRegistryRollbackFailed)
				res.addWarning("registry rollback failed: cannot delete incomplete key")
				return false
			}
			regRollbackDone = true
			if res.Registry != nil {
				res.Registry.RolledBack = true
			}
			return true
		}
		if forceZero {
			if err := deps.Registry.WriteDWORD("Complete", 0); err != nil {
				if derr := deps.Registry.DeleteKey(); derr != nil {
					res.addReasonCode(SetupCodeRegistryRollbackFailed)
					res.addWarning("registry rollback failed: cannot clear Complete or delete key")
					return false
				}
			}
		}
		regRollbackDone = true
		if res.Registry != nil {
			res.Registry.RolledBack = true
		}
		return true
	}

	// Upgrade rollback restores the previous complete contract (Complete=0
	// first, old values, then Complete=1) so a failed upgrade never leaves a
	// half-written contract.
	upgradeRollbackDone := false
	restoreUpgradeOld := func() bool {
		if !regModified || upgradeRollbackDone {
			return true
		}
		ok := true
		if err := deps.Registry.WriteDWORD("Complete", 0); err != nil {
			ok = false
		}
		if err := deps.Registry.WriteDWORD("Schema", upgradeExisting.Schema); err != nil {
			ok = false
		}
		if err := deps.Registry.WriteString("InstallPath", upgradeExisting.InstallPath); err != nil {
			ok = false
		}
		if err := deps.Registry.WriteString("Version", upgradeExisting.Version); err != nil {
			ok = false
		}
		if err := deps.Registry.WriteString("ExeSHA256", upgradeExisting.ExeSHA256); err != nil {
			ok = false
		}
		if err := deps.Registry.WriteDWORD("Complete", 1); err != nil {
			ok = false
		}
		rb, rbf, rberr := deps.Registry.Read()
		if rberr != nil || !rbf || !contractMatches(rb, upgradeExisting) {
			ok = false
		}
		upgradeRollbackDone = true
		if !ok {
			res.addReasonCode(SetupCodeRegistryRollbackFailed)
			res.addWarning("upgrade rollback failed: previous srt registry contract could not be fully restored")
			return false
		}
		if res.Registry != nil {
			res.Registry.RolledBack = true
		}
		return true
	}
	rollbackActive := func(forceZero bool) bool {
		if isUpgrade {
			return restoreUpgradeOld()
		}
		return rollbackRegistry(forceZero)
	}

	if found && contractMatches(existing, desired) {
		res.Registry = &SetupRegistryReport{
			Action:      "unchanged",
			Security:    "existing",
			Schema:      existing.Schema,
			InstallPath: existing.InstallPath,
			Version:     strings.TrimSpace(existing.Version),
			ExeSHA256:   strings.ToLower(strings.TrimSpace(existing.ExeSHA256)),
			Complete:    existing.Complete,
		}
		res.addStep("registry_register", setupStepOK, "", "existing srt registry contract matches; no changes written")
	} else {
		if found && !isUpgrade && !opts.Force {
			return res.fail("registry_register", SetupCodeRegistryConflict,
				"existing srt registry contract differs from requested install; rerun with --force to replace")
		}
		created, kerr := deps.Registry.EnsureKey()
		if kerr != nil {
			if created {
				_ = deps.Registry.DeleteKey()
			}
			return res.fail("registry_register", SetupCodeRegistrySecurityFailed,
				"cannot create srt registry key with explicit security descriptor")
		}
		regCreated = created
		regModified = true
		regAction := "updated"
		if isUpgrade {
			regAction = "upgraded"
		} else if created {
			regAction = "created"
		}
		res.Registry = &SetupRegistryReport{Action: regAction, Security: "explicit"}

		if err := deps.Registry.WriteDWORD("Complete", 0); err != nil {
			rollbackActive(true)
			return res.fail("registry_register", SetupCodeRegistryWriteFailed, "failed to write Complete=0 to srt registry contract")
		}
		valueWrites := []struct {
			name string
			fn   func() error
		}{
			{"Schema", func() error { return deps.Registry.WriteDWORD("Schema", SrtContractSchema) }},
			{"InstallPath", func() error { return deps.Registry.WriteString("InstallPath", cleanDir) }},
			{"Version", func() error { return deps.Registry.WriteString("Version", version) }},
			{"ExeSHA256", func() error { return deps.Registry.WriteString("ExeSHA256", exeSHA) }},
		}
		for _, w := range valueWrites {
			if err := w.fn(); err != nil {
				rollbackActive(false)
				return res.fail("registry_register", SetupCodeRegistryWriteFailed, "failed to write srt registry contract value "+w.name)
			}
		}
		rb, rbfound, rberr := deps.Registry.Read()
		if rberr != nil || !rbfound || !contractFieldsMatch(rb, desired) || rb.Complete != 0 {
			rollbackActive(false)
			return res.fail("registry_register", SetupCodeRegistryVerifyFailed, "srt registry contract verification failed before commit")
		}
		if err := deps.Registry.WriteDWORD("Complete", 1); err != nil {
			rollbackActive(true)
			return res.fail("registry_register", SetupCodeRegistryWriteFailed, "failed to write Complete=1 to srt registry contract")
		}
		rb2, rb2found, rb2err := deps.Registry.Read()
		if rb2err != nil || !rb2found || !contractMatches(rb2, desired) {
			rollbackActive(true)
			return res.fail("registry_register", SetupCodeRegistryVerifyFailed, "srt registry contract verification failed after commit")
		}
		res.Registry.Schema = desired.Schema
		res.Registry.InstallPath = desired.InstallPath
		res.Registry.Version = desired.Version
		res.Registry.ExeSHA256 = desired.ExeSHA256
		res.Registry.Complete = desired.Complete
		res.addStep("registry_register", setupStepOK, "", "srt registry contract committed")
	}

	// (g) Final resolver verification.
	final := SetupFinalReport{OK: true}
	if deps.Resolver != nil {
		resolved, err := deps.Resolver.Resolve()
		if err != nil {
			rollbackActive(true)
			code := ResolverErrorCode(err)
			if code == "" {
				code = TrustErrorCode(err)
			}
			if code == "" {
				code = SetupCodeFinalVerifyFailed
			}
			res.FinalVerification = &SetupFinalReport{OK: false, ReasonCode: code}
			return res.fail("final_verify", code, "final resolver verification failed")
		}
		final.ResolverSource = string(resolved.Source)
		final.Version = resolved.Version
		final.ExeSHA256 = resolved.SHA256
		res.ResolverSource = final.ResolverSource
		if resolved.Source != SrtWinSourceRegistry ||
			!strings.EqualFold(strings.TrimSpace(resolved.SHA256), exeSHA) ||
			strings.TrimSpace(resolved.Version) != version ||
			!sameSetupPath(resolved.Path, cleanExe) {
			rollbackActive(true)
			final.OK = false
			final.ReasonCode = SetupCodeFinalVerifyFailed
			res.FinalVerification = &final
			return res.fail("final_verify", SetupCodeFinalVerifyFailed, "resolved deployment does not match registered contract")
		}
	} else {
		rb, rbfound, err := deps.Registry.Read()
		if err != nil || !rbfound || !contractMatches(rb, desired) {
			rollbackActive(true)
			final.OK = false
			final.ReasonCode = SetupCodeFinalVerifyFailed
			res.FinalVerification = &final
			return res.fail("final_verify", SetupCodeFinalVerifyFailed, "registered contract could not be verified")
		}
		final.ResolverSource = string(SrtWinSourceRegistry)
		final.Version = version
		final.ExeSHA256 = exeSHA
		res.ResolverSource = final.ResolverSource
	}
	res.FinalVerification = &final
	res.addStep("final_verify", setupStepOK, "", "final resolver/registry verification passed")
	res.OK = true
	return res
}

// FormatSetupText renders the structured text form of a SetupResult (never
// includes SID/token plaintext).
func FormatSetupText(res SetupResult) string {
	var b strings.Builder
	fmt.Fprintln(&b, "SANDBOX_SETUP=1")
	if res.OK {
		fmt.Fprintln(&b, "STATUS=ok")
	} else {
		fmt.Fprintln(&b, "STATUS=failed")
	}
	fmt.Fprintln(&b, "ACTION="+res.Action)
	if res.ReasonCode != "" {
		fmt.Fprintln(&b, "REASON_CODE="+res.ReasonCode)
	}
	if res.Reason != "" {
		fmt.Fprintln(&b, "REASON="+res.Reason)
	}
	for _, st := range res.Steps {
		line := "STEP " + st.Name + " " + st.Status
		if st.ReasonCode != "" {
			line += " reason=" + st.ReasonCode
		}
		if st.Detail != "" {
			line += " detail=" + st.Detail
		}
		fmt.Fprintln(&b, line)
	}
	if res.InstallDir != "" {
		fmt.Fprintln(&b, "INSTALL_DIR="+res.InstallDir)
	}
	if res.Version != "" {
		fmt.Fprintln(&b, "VERSION="+res.Version)
	}
	if res.VersionSource != "" {
		fmt.Fprintln(&b, "VERSION_SOURCE="+res.VersionSource)
	}
	if res.ExeSHA256 != "" {
		fmt.Fprintln(&b, "EXE_SHA256="+res.ExeSHA256)
	}
	writeACLText := func(prefix string, tr ACLTransition) {
		if tr.Before != nil {
			fmt.Fprintf(&b, "%s_BEFORE_PROTECTED=%s\n", prefix, boolText(tr.Before.Protected))
			fmt.Fprintf(&b, "%s_BEFORE_OWNER=%s\n", prefix, tr.Before.Owner)
			fmt.Fprintf(&b, "%s_BEFORE_NON_ADMIN_WRITE=%s\n", prefix, boolText(tr.Before.NonAdminWrite))
			fmt.Fprintf(&b, "%s_BEFORE_INHERITED_ACE=%s\n", prefix, boolText(tr.Before.InheritedACE))
		}
		if tr.After != nil {
			fmt.Fprintf(&b, "%s_AFTER_PROTECTED=%s\n", prefix, boolText(tr.After.Protected))
			fmt.Fprintf(&b, "%s_AFTER_OWNER=%s\n", prefix, tr.After.Owner)
			fmt.Fprintf(&b, "%s_AFTER_NON_ADMIN_WRITE=%s\n", prefix, boolText(tr.After.NonAdminWrite))
			fmt.Fprintf(&b, "%s_AFTER_INHERITED_ACE=%s\n", prefix, boolText(tr.After.InheritedACE))
			fmt.Fprintf(&b, "%s_AFTER_USERS_READ_EXEC=%s\n", prefix, boolText(tr.After.UsersReadExec))
			fmt.Fprintf(&b, "%s_AFTER_SANDBOX_READ_EXEC=%s\n", prefix, boolText(tr.After.SandboxReadExec))
			fmt.Fprintf(&b, "%s_AFTER_SANDBOX_DENY_WRITE=%s\n", prefix, boolText(tr.After.SandboxDenyWrite))
		}
		if tr.Hardened {
			fmt.Fprintln(&b, prefix+"_HARDENED=true")
		}
		if tr.RolledBack {
			fmt.Fprintln(&b, prefix+"_ROLLED_BACK=true")
		}
	}
	writeACLText("ACL_DIR", res.ACL.Dir)
	writeACLText("ACL_EXE", res.ACL.Exe)
	fmt.Fprintln(&b, "SANDBOX_SID_APPLIED="+boolText(res.ACL.SandboxSIDApplied))
	if res.ACL.SandboxSIDSource != "" {
		fmt.Fprintln(&b, "SANDBOX_SID_SOURCE="+res.ACL.SandboxSIDSource)
	}
	if res.ACL.SandboxSIDNote != "" {
		fmt.Fprintln(&b, "SANDBOX_SID_NOTE="+res.ACL.SandboxSIDNote)
	}
	if res.Registry != nil {
		fmt.Fprintln(&b, "REGISTRY_ACTION="+res.Registry.Action)
		if res.Registry.Security != "" {
			fmt.Fprintln(&b, "REGISTRY_SECURITY="+res.Registry.Security)
		}
		fmt.Fprintf(&b, "REGISTRY_SCHEMA=%d\n", res.Registry.Schema)
		fmt.Fprintln(&b, "REGISTRY_INSTALL_PATH="+res.Registry.InstallPath)
		fmt.Fprintln(&b, "REGISTRY_VERSION="+res.Registry.Version)
		fmt.Fprintln(&b, "REGISTRY_EXE_SHA256="+res.Registry.ExeSHA256)
		fmt.Fprintf(&b, "REGISTRY_COMPLETE=%d\n", res.Registry.Complete)
		if res.Registry.RolledBack {
			fmt.Fprintln(&b, "REGISTRY_ROLLED_BACK=true")
		}
	}
	if res.Grants != nil {
		fmt.Fprintln(&b, "GRANTS_STATUS="+res.Grants.Status)
		if res.Grants.State != "" {
			fmt.Fprintln(&b, "GRANTS_STATE="+res.Grants.State)
		}
		if res.Grants.ReasonCode != "" {
			fmt.Fprintln(&b, "GRANTS_REASON_CODE="+res.Grants.ReasonCode)
		}
		if res.Grants.Note != "" {
			fmt.Fprintln(&b, "GRANTS_NOTE="+res.Grants.Note)
		}
		fmt.Fprintf(&b, "GRANTS_CLEANED_COUNT=%d\n", len(res.Grants.Cleaned))
		fmt.Fprintf(&b, "GRANTS_RESIDUAL_COUNT=%d\n", len(res.Grants.Residual))
		for _, p := range res.Grants.Cleaned {
			fmt.Fprintln(&b, "GRANT_CLEANED="+p)
		}
		for _, r := range res.Grants.Residual {
			fmt.Fprintln(&b, "GRANT_RESIDUAL="+r.Path+" reason="+r.Reason)
		}
	}
	for _, boundary := range res.Boundaries {
		fmt.Fprintln(&b, "BOUNDARY="+boundary)
	}
	if res.ResolverSource != "" {
		fmt.Fprintln(&b, "RESOLVER_SOURCE="+res.ResolverSource)
	}
	if res.FinalVerification != nil {
		fmt.Fprintln(&b, "FINAL_VERIFICATION_OK="+boolText(res.FinalVerification.OK))
		if res.FinalVerification.ReasonCode != "" {
			fmt.Fprintln(&b, "FINAL_VERIFICATION_REASON_CODE="+res.FinalVerification.ReasonCode)
		}
	}
	for _, w := range res.Warnings {
		fmt.Fprintln(&b, "WARNING="+w)
	}
	if len(res.ReasonCodes) > 0 {
		fmt.Fprintln(&b, "REASON_CODES="+strings.Join(res.ReasonCodes, ","))
	}
	return b.String()
}

func boolText(b bool) string {
	if b {
		return "true"
	}
	return "false"
}
