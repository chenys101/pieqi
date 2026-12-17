package installer

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/chenys101/pieqi/sandboxd/lifecycle"
	"github.com/chenys101/pieqi/sandboxd/version"
)

const SandboxAccountName = "pieqi-sandbox"

// Options configures the installer Engine. All privileged operations go
// through OSAdapter/ElevationChecker; production defaults are fail-closed
// disabled placeholders.
type Options struct {
	Lifecycle       *lifecycle.Manager
	OS              OSAdapter
	Elevation       ElevationChecker
	Verifier        AuthenticodeVerifier
	SigningPolicy   SigningPolicy
	UnsignedConfirm UnsignedConfirmation
	VersionPolicy   *lifecycle.VersionPolicy
	InstallRoot     string
	User            string
	Now             func() time.Time
	Audit           AuditSink
}

// Engine implements the one-time elevated installer plan/state machine on top
// of injected OS/verifier/elevation adapters. It never calls UAC or real OS
// mutation APIs itself.
type Engine struct {
	lifecycle       *lifecycle.Manager
	os              OSAdapter
	elevation       ElevationChecker
	verifier        AuthenticodeVerifier
	signingPolicy   SigningPolicy
	unsignedConfirm UnsignedConfirmation
	versionPolicy   lifecycle.VersionPolicy
	installRoot     string
	user            string
	now             func() time.Time
	auditSink       AuditSink
}

func NewEngine(opts Options) (*Engine, error) {
	if opts.Lifecycle == nil {
		return nil, errors.New("installer: lifecycle manager required")
	}
	if strings.TrimSpace(opts.InstallRoot) == "" {
		return nil, errors.New("installer: install root required")
	}
	if strings.TrimSpace(opts.User) == "" {
		return nil, errors.New("installer: user required")
	}
	osAdapter := opts.OS
	if osAdapter == nil {
		osAdapter = DisabledOSAdapter{}
	}
	elevation := opts.Elevation
	if elevation == nil {
		elevation = DisabledElevationChecker{}
	}
	// Personal-use default (RequireSignature=false) leaves the verifier nil so
	// the real WinVerifyTrust verifier is never called unless explicitly
	// injected. Strict mode (RequireSignature=true) uses the real verifier by
	// default, preserving the original fail-closed behavior.
	verifier := opts.Verifier
	if verifier == nil && opts.SigningPolicy.RequireSignature {
		verifier = RealAuthenticodeVerifier{}
	}
	policy := lifecycle.DefaultVersionPolicy()
	if opts.VersionPolicy != nil {
		policy = *opts.VersionPolicy
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	signing := opts.SigningPolicy
	if signing.Now == nil {
		signing.Now = now
	}
	unsignedConfirm := opts.UnsignedConfirm
	if unsignedConfirm == nil {
		unsignedConfirm = DisabledUnsignedConfirmation{}
	}
	return &Engine{
		lifecycle:       opts.Lifecycle,
		os:              osAdapter,
		elevation:       elevation,
		verifier:        verifier,
		signingPolicy:   signing,
		unsignedConfirm: unsignedConfirm,
		versionPolicy:   policy,
		installRoot:     opts.InstallRoot,
		user:            opts.User,
		now:             now,
		auditSink:       opts.Audit,
	}, nil
}

func (e *Engine) nowTime() time.Time {
	if e.now != nil {
		return e.now()
	}
	return time.Now()
}

func (e *Engine) Reaper() *Reaper {
	return NewReaper(e.os, e.auditSink, e.now)
}

func (e *Engine) requireElevation(ctx context.Context) error {
	status, err := e.elevation.Check(ctx)
	if err != nil {
		return fmt.Errorf("installer: elevation check: %w", err)
	}
	if !status.Elevated {
		return coded(ErrElevationRequired, "elevation_required", "", status.Reason, nil)
	}
	if !status.UserConfirmed {
		return coded(ErrUserConfirmationRequired, "user_confirmation_required", "", status.Reason, nil)
	}
	return nil
}

func (e *Engine) requireUnsignedConfirmation(ctx context.Context, action string, vb *VerifiedBundle) error {
	if vb == nil || vb.SignatureStatus != SignatureStatusUnsignedAllowed {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := e.unsignedConfirm.ConfirmUnsigned(ctx, action, vb.Manifest.Version); err != nil {
		if CodeOf(err) != "" {
			return err
		}
		return coded(ErrUnsignedConfirmationRequired, "unsigned_confirmation_required", "", "explicit user confirmation required for unsigned bundle", err)
	}
	return nil
}

func (e *Engine) auditSuccessDetail(vb *VerifiedBundle, detail string) string {
	if vb == nil {
		return detail
	}
	return fmt.Sprintf("%s signature_status=%s signature_required=%t", detail, vb.SignatureStatus, vb.SignatureRequired)
}

func (e *Engine) auditErr(action, versionStr string, err error) {
	code := CodeOf(err)
	if code == "" {
		code = "error"
	}
	e.audit(action, "error", code, versionStr, err.Error())
}

func (e *Engine) verifyBundle(ctx context.Context, bundleDir string) (*VerifiedBundle, error) {
	vb, err := VerifyBundle(ctx, bundleDir, e.verifier, e.signingPolicy)
	if err != nil {
		return nil, err
	}
	v := lifecycle.VersionInfo{Version: vb.Manifest.Version, ContractVersion: vb.Manifest.ContractVersion}
	if err := e.versionPolicy.CheckInstall(v); err != nil {
		return nil, err
	}
	return vb, nil
}

type PlanStep struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Privileged  bool   `json:"privileged,omitempty"`
	Manual      bool   `json:"manual,omitempty"`
}

type ActionPlan struct {
	Operation                     string     `json:"operation"`
	RequiresElevation             bool       `json:"requires_elevation"`
	RequiresUACConfirmation       bool       `json:"requires_uac_confirmation"`
	RequiresExplicitAuthorization bool       `json:"requires_explicit_authorization"`
	RequiresUnsignedConfirmation  bool       `json:"requires_unsigned_confirmation"`
	SignatureStatus               string     `json:"signature_status"`
	SignatureRequired             bool       `json:"signature_required"`
	NoSilentAutoUpgrade           bool       `json:"no_silent_auto_upgrade"`
	NoLocalSystemService          bool       `json:"no_local_system_service"`
	CurrentVersion                string     `json:"current_version,omitempty"`
	TargetVersion                 string     `json:"target_version,omitempty"`
	PreviousVersion               string     `json:"previous_version,omitempty"`
	Layout                        LayoutPlan `json:"layout"`
	Steps                         []PlanStep `json:"steps"`
}

func baseSteps(operation string) []PlanStep {
	steps := []PlanStep{
		{Name: "verify_bundle", Description: "verify manifest schema, file SHA-256/size, signature policy (personal-use default allows unsigned with explicit confirmation; bad/mismatched signed bundle still fails closed)"},
		{Name: "require_uac", Description: "one-time UAC elevation confirmed by a human in the external launcher; installer never triggers UAC", Manual: true},
		{Name: "ensure_sandbox_sid", Description: "ensure the sandbox account SID via OS adapter (fake in tests)", Privileged: true},
		{Name: "apply_acl", Description: "apply per-user ACL plan: current user full control, sandbox SID deny on host-private tree", Privileged: true},
	}
	switch operation {
	case "install":
		steps = append(steps,
			PlanStep{Name: "write_payload", Description: "write verified payload into versions/<version>", Privileged: true},
			PlanStep{Name: "lifecycle_install", Description: "lifecycle.Manager.Install -> consent_required (no autostart/start/consent)", Privileged: true},
			PlanStep{Name: "save_state", Description: "atomically persist installer-state.json", Privileged: true},
		)
	case "upgrade":
		steps = append(steps,
			PlanStep{Name: "explicit_authorization", Description: "explicit user authorization required; silent/automatic upgrade is forbidden", Manual: true},
			PlanStep{Name: "version_gate", Description: "same major, target >= current, contract compatible; downgrade/cross-major rejected"},
			PlanStep{Name: "stage_payload", Description: "write verified target payload into a new versions/<version> dir", Privileged: true},
			PlanStep{Name: "drain_and_upgrade", Description: "lifecycle.Manager.Upgrade drains; timeout aborts and keeps old version/process", Privileged: true},
			PlanStep{Name: "save_state", Description: "record previous version for rollback and current version atomically", Privileged: true},
		)
	case "rollback":
		steps = append(steps,
			PlanStep{Name: "verify_previous_payload", Description: "verify recorded previous payload hashes before drain"},
			PlanStep{Name: "drain_and_rollback", Description: "explicit lifecycle.Manager.Rollback; drain timeout aborts keeping current version", Privileged: true},
			PlanStep{Name: "save_state", Description: "restore previous as current and clear previous", Privileged: true},
			PlanStep{Name: "reaper", Description: "ACL-SID reaper removes orphan attempt ACL/SID/secret holders only", Privileged: true},
		)
	case "repair":
		steps = append(steps,
			PlanStep{Name: "verify_payload", Description: "verify current payload hashes; restore only from verified same-version bundle"},
			PlanStep{Name: "reapply_acl", Description: "idempotently reapply ACL plan", Privileged: true},
			PlanStep{Name: "lifecycle_repair", Description: "idempotent lifecycle.Manager.Repair (manifest + autostart)", Privileged: true},
		)
	case "uninstall":
		steps = append(steps,
			PlanStep{Name: "drain_and_uninstall", Description: "lifecycle.Manager.Uninstall drains; timeout aborts keeping old state/files", Privileged: true},
			PlanStep{Name: "cleanup_payload", Description: "remove version dirs, installer state and installer-owned sandbox SID (idempotent)", Privileged: true},
			PlanStep{Name: "reaper", Description: "reclaim orphan attempt ACL/SID/secret holders; active/non-attempt untouched", Privileged: true},
		)
	}
	return steps
}

func (e *Engine) planFor(operation, current, target, previous, sandboxSID string, vb *VerifiedBundle) (ActionPlan, error) {
	layout, err := BuildLayoutPlan(e.installRoot, target, e.user, sandboxSID, vb.Manifest)
	if err != nil {
		return ActionPlan{}, err
	}
	return ActionPlan{
		Operation:                     operation,
		RequiresElevation:             true,
		RequiresUACConfirmation:       true,
		RequiresExplicitAuthorization: operation == "upgrade" || operation == "rollback",
		RequiresUnsignedConfirmation:  vb.SignatureStatus == SignatureStatusUnsignedAllowed,
		SignatureStatus:               vb.SignatureStatus,
		SignatureRequired:             vb.SignatureRequired,
		NoSilentAutoUpgrade:           true,
		NoLocalSystemService:          true,
		CurrentVersion:                current,
		TargetVersion:                 target,
		PreviousVersion:               previous,
		Layout:                        layout,
		Steps:                         baseSteps(operation),
	}, nil
}

// PlanInstall verifies the bundle and returns a dry plan without mutating OS state.
func (e *Engine) PlanInstall(ctx context.Context, bundleDir string) (ActionPlan, error) {
	vb, err := e.verifyBundle(ctx, bundleDir)
	if err != nil {
		return ActionPlan{}, err
	}
	if err := e.checkInstallVersion(vb); err != nil {
		return ActionPlan{}, err
	}
	return e.planFor("install", "", vb.Manifest.Version, "", "<pending-sandbox-sid>", vb)
}

// PlanUpgrade verifies the target bundle and version gate, returning a dry plan.
func (e *Engine) PlanUpgrade(ctx context.Context, bundleDir string) (ActionPlan, error) {
	vb, err := e.verifyBundle(ctx, bundleDir)
	if err != nil {
		return ActionPlan{}, err
	}
	st, err := loadState(e.os, e.installRoot)
	if err != nil {
		return ActionPlan{}, err
	}
	if st.State != InstallerInstalled || st.Current == nil {
		return ActionPlan{}, coded(ErrNotInstalled, "not_installed", "", "sandboxd is not installed", nil)
	}
	current := lifecycle.VersionInfo{Version: st.Current.Version, ContractVersion: st.Current.ContractVersion}
	target := lifecycle.VersionInfo{Version: vb.Manifest.Version, ContractVersion: vb.Manifest.ContractVersion}
	if err := e.versionPolicy.CheckUpgrade(current, target); err != nil {
		return ActionPlan{}, err
	}
	return e.planFor("upgrade", st.Current.Version, vb.Manifest.Version, st.Current.Version, st.SandboxSID, vb)
}

func (e *Engine) checkInstallVersion(vb *VerifiedBundle) error {
	if vb.Manifest.Version != version.Version {
		return fmt.Errorf("%w: bundle version %s != sandboxd version %s", lifecycle.ErrVersionIncompatible, vb.Manifest.Version, version.Version)
	}
	if vb.Manifest.ContractVersion != version.ContractVersion() {
		return fmt.Errorf("%w: bundle contract %d != sandboxd contract %d", lifecycle.ErrContractIncompatible, vb.Manifest.ContractVersion, version.ContractVersion())
	}
	return nil
}

func manifestFromRecord(rec *VersionRecord) Manifest {
	files := make([]ManifestFile, 0, len(rec.Files))
	for _, f := range rec.Files {
		files = append(files, ManifestFile{Path: f.Path, Size: f.Size, SHA256: f.SHA256})
	}
	return Manifest{
		SchemaVersion:   BundleSchemaVersion,
		Version:         rec.Version,
		ContractVersion: rec.ContractVersion,
		Publisher:       rec.Publisher,
		EntryPoint:      rec.EntryPoint,
		Files:           files,
	}
}

func (e *Engine) materializeVersion(ctx context.Context, rec *VersionRecord, vb *VerifiedBundle, sandboxSID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	plan, err := BuildLayoutPlan(e.installRoot, rec.Version, e.user, sandboxSID, vb.Manifest)
	if err != nil {
		return err
	}
	cleanup := func() {
		_ = e.os.RemoveAll(plan.VersionDir)
	}
	for i, dir := range plan.Directories {
		if err := e.os.MkdirAll(dir, 0o700); err != nil {
			cleanup()
			return err
		}
		if err := e.os.ApplyACL(plan.ACLs[i]); err != nil {
			cleanup()
			return err
		}
	}
	aclOffset := len(plan.Directories)
	for i, f := range plan.Files {
		data, ok := vb.Files[f.RelativePath]
		if !ok {
			cleanup()
			return coded(ErrHashMismatch, "hash_mismatch", f.RelativePath, "verified payload missing", nil)
		}
		if err := e.os.WriteFile(f.Path, data, 0o600); err != nil {
			cleanup()
			return err
		}
		if err := e.os.ApplyACL(plan.ACLs[aclOffset+i]); err != nil {
			cleanup()
			return err
		}
	}
	return nil
}

func (e *Engine) payloadIntact(rec *VersionRecord) (bool, error) {
	for _, f := range rec.Files {
		data, err := e.os.ReadFile(recordPath(e.installRoot, rec, f.Path))
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return false, nil
			}
			return false, err
		}
		sum := sha256.Sum256(data)
		if int64(len(data)) != f.Size || hex.EncodeToString(sum[:]) != f.SHA256 {
			return false, nil
		}
	}
	return true, nil
}

func (e *Engine) verifyRecordPayload(rec *VersionRecord) error {
	for _, f := range rec.Files {
		p := recordPath(e.installRoot, rec, f.Path)
		data, err := e.os.ReadFile(p)
		if err != nil {
			return coded(ErrRollbackPayloadInvalid, "rollback_payload_invalid", f.Path, "payload missing or unreadable", err)
		}
		sum := sha256.Sum256(data)
		if int64(len(data)) != f.Size || hex.EncodeToString(sum[:]) != f.SHA256 {
			return coded(ErrRollbackPayloadInvalid, "rollback_payload_invalid", f.Path, "payload hash mismatch", nil)
		}
	}
	return nil
}

func (e *Engine) reapplyACLs(rec *VersionRecord, sandboxSID string) error {
	plan, err := BuildLayoutPlan(e.installRoot, rec.Version, e.user, sandboxSID, manifestFromRecord(rec))
	if err != nil {
		return err
	}
	for _, dir := range plan.Directories {
		if err := e.os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
	}
	for _, acl := range plan.ACLs {
		if err := e.os.ApplyACL(acl); err != nil {
			return err
		}
	}
	return nil
}

func (e *Engine) restorePayloadFiles(ctx context.Context, rec *VersionRecord, vb *VerifiedBundle, sandboxSID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(vb.Manifest.Files) != len(rec.Files) {
		return coded(ErrHashMismatch, "repair_bundle_mismatch", "", "bundle file count differs from installed record", nil)
	}
	byPath := make(map[string]InstalledFile, len(rec.Files))
	for _, f := range rec.Files {
		byPath[f.Path] = f
	}
	for _, f := range vb.Manifest.Files {
		old, ok := byPath[f.Path]
		if !ok {
			return coded(ErrHashMismatch, "repair_bundle_mismatch", f.Path, "bundle contains unexpected file", nil)
		}
		norm, _ := normalizeSHA256(f.SHA256)
		if old.SHA256 != norm || old.Size != f.Size {
			return coded(ErrHashMismatch, "repair_bundle_mismatch", f.Path, "bundle file hash/size differs from installed record", nil)
		}
	}
	plan, err := BuildLayoutPlan(e.installRoot, rec.Version, e.user, sandboxSID, vb.Manifest)
	if err != nil {
		return err
	}
	if err := e.os.MkdirAll(plan.VersionDir, 0o700); err != nil {
		return err
	}
	suffix := fmt.Sprintf(".repair-tmp-%d", e.nowTime().UnixNano())
	temps := make([]string, 0, len(plan.Files))
	cleanupTemps := func() {
		for _, t := range temps {
			_ = e.os.RemoveAll(t)
		}
	}
	for _, f := range plan.Files {
		tmp := f.Path + suffix
		if err := e.os.WriteFile(tmp, vb.Files[f.RelativePath], 0o600); err != nil {
			cleanupTemps()
			return err
		}
		temps = append(temps, tmp)
	}
	for i, f := range plan.Files {
		if err := e.os.Rename(temps[i], f.Path); err != nil {
			cleanupTemps()
			return err
		}
	}
	return e.reapplyACLs(rec, sandboxSID)
}

// Install performs the one-time elevated install: verify bundle, materialize
// a versioned payload, then lifecycle.Install -> consent_required. It never
// registers autostart, starts a process, or records consent.
func (e *Engine) Install(ctx context.Context, bundleDir string) error {
	if err := e.requireElevation(ctx); err != nil {
		e.auditErr("install", "", err)
		return err
	}
	vb, err := e.verifyBundle(ctx, bundleDir)
	if err != nil {
		e.auditErr("install", "", err)
		return err
	}
	if err := e.checkInstallVersion(vb); err != nil {
		e.auditErr("install", vb.Manifest.Version, err)
		return err
	}
	if err := e.requireUnsignedConfirmation(ctx, "install", vb); err != nil {
		e.auditErr("install", vb.Manifest.Version, err)
		return err
	}
	st, err := loadState(e.os, e.installRoot)
	if err != nil {
		e.auditErr("install", vb.Manifest.Version, err)
		return err
	}
	if st.State == InstallerInstalled {
		if st.Current == nil || st.Current.Version != vb.Manifest.Version {
			err := coded(ErrAlreadyInstalled, "already_installed", "", "different version installed; use explicit upgrade", nil)
			e.auditErr("install", vb.Manifest.Version, err)
			return err
		}
		lc := e.lifecycle.State()
		if lc.State == lifecycle.StateNotInstalled || lc.InstalledVersion != st.Current.Version {
			err := coded(ErrStateInconsistent, "state_inconsistent", "", "lifecycle state does not match installer state", nil)
			e.auditErr("install", vb.Manifest.Version, err)
			return err
		}
		intact, err := e.payloadIntact(st.Current)
		if err != nil {
			e.auditErr("install", vb.Manifest.Version, err)
			return err
		}
		if !intact {
			err := coded(ErrRepairSourceRequired, "payload_not_intact", "", "installed payload differs; use repair with verified bundle", nil)
			e.auditErr("install", vb.Manifest.Version, err)
			return err
		}
		e.audit("install", "ok", "idempotent", vb.Manifest.Version, e.auditSuccessDetail(vb, "same version already installed and intact"))
		return nil
	}
	lc := e.lifecycle.State()
	if lc.State != lifecycle.StateNotInstalled {
		err := coded(ErrStateInconsistent, "state_inconsistent", "", "lifecycle installed but installer state absent", nil)
		e.auditErr("install", vb.Manifest.Version, err)
		return err
	}
	sidInfo, err := e.os.EnsureSID(SandboxAccountName)
	if err != nil {
		e.auditErr("install", vb.Manifest.Version, err)
		return err
	}
	rec := recordFromVerified(e.installRoot, vb, e.nowTime())
	if err := e.materializeVersion(ctx, rec, vb, sidInfo.SID); err != nil {
		_ = e.os.DeleteSID(sidInfo.SID)
		e.auditErr("install", vb.Manifest.Version, err)
		return err
	}
	if err := e.lifecycle.Install(); err != nil {
		_ = e.os.RemoveAll(versionDir(e.installRoot, rec.Version))
		_ = e.os.DeleteSID(sidInfo.SID)
		e.auditErr("install", vb.Manifest.Version, err)
		return err
	}
	next, err := transitionInstallerState(st.State, "install")
	if err != nil {
		e.auditErr("install", vb.Manifest.Version, err)
		return err
	}
	newSt := InstallerStateRecord{
		SchemaVersion: StateSchemaVersion,
		State:         next,
		Current:       rec,
		SandboxSID:    sidInfo.SID,
		LastOperation: "install",
	}
	if err := saveState(e.os, e.installRoot, newSt, e.nowTime()); err != nil {
		_ = e.lifecycle.Uninstall(ctx, lifecycle.DefaultDrainTimeout)
		_ = e.os.RemoveAll(versionDir(e.installRoot, rec.Version))
		_ = e.os.DeleteSID(sidInfo.SID)
		e.auditErr("install", vb.Manifest.Version, err)
		return err
	}
	e.audit("install", "ok", "", vb.Manifest.Version, e.auditSuccessDetail(vb, "installed to consent_required"))
	return nil
}

// UpgradeRequest is an explicit upgrade request. Explicit must be true: the
// installer forbids silent/automatic upgrades.
type UpgradeRequest struct {
	BundleDir    string
	Explicit     bool
	DrainTimeout time.Duration
}

// Upgrade explicitly upgrades to the verified target bundle. Version policy
// (contract/same-major/no-downgrade) is checked before any payload write or
// drain. Drain timeout aborts and leaves the old version/process intact.
func (e *Engine) Upgrade(ctx context.Context, req UpgradeRequest) error {
	if err := e.requireElevation(ctx); err != nil {
		e.auditErr("upgrade", "", err)
		return err
	}
	if !req.Explicit {
		err := coded(ErrExplicitAuthorizationRequired, "explicit_authorization_required", "", "silent or automatic upgrade is forbidden", nil)
		e.auditErr("upgrade", "", err)
		return err
	}
	vb, err := e.verifyBundle(ctx, req.BundleDir)
	if err != nil {
		e.auditErr("upgrade", "", err)
		return err
	}
	if err := e.requireUnsignedConfirmation(ctx, "upgrade", vb); err != nil {
		e.auditErr("upgrade", vb.Manifest.Version, err)
		return err
	}
	st, err := loadState(e.os, e.installRoot)
	if err != nil {
		e.auditErr("upgrade", vb.Manifest.Version, err)
		return err
	}
	if st.State != InstallerInstalled || st.Current == nil {
		err := coded(ErrNotInstalled, "not_installed", "", "sandboxd is not installed", nil)
		e.auditErr("upgrade", vb.Manifest.Version, err)
		return err
	}
	lc := e.lifecycle.State()
	if lc.State == lifecycle.StateNotInstalled || (lc.InstalledVersion != "" && lc.InstalledVersion != st.Current.Version) {
		err := coded(ErrStateInconsistent, "state_inconsistent", "", "lifecycle state does not match installer state", nil)
		e.auditErr("upgrade", vb.Manifest.Version, err)
		return err
	}
	current := lifecycle.VersionInfo{Version: st.Current.Version, ContractVersion: st.Current.ContractVersion}
	target := lifecycle.VersionInfo{Version: vb.Manifest.Version, ContractVersion: vb.Manifest.ContractVersion}
	if err := e.versionPolicy.CheckUpgrade(current, target); err != nil {
		e.auditErr("upgrade", vb.Manifest.Version, err)
		return err
	}
	cmp, err := lifecycle.CompareVersions(target.Version, current.Version)
	if err != nil {
		e.auditErr("upgrade", vb.Manifest.Version, err)
		return err
	}
	if cmp == 0 {
		e.audit("upgrade", "ok", "idempotent", vb.Manifest.Version, e.auditSuccessDetail(vb, "same version already installed"))
		return nil
	}
	sid := st.SandboxSID
	if strings.TrimSpace(sid) == "" {
		sidInfo, err := e.os.EnsureSID(SandboxAccountName)
		if err != nil {
			e.auditErr("upgrade", vb.Manifest.Version, err)
			return err
		}
		sid = sidInfo.SID
	}
	newDir := versionDir(e.installRoot, vb.Manifest.Version)
	if info, err := e.os.Stat(newDir); err == nil && info.Exists {
		if err := e.os.RemoveAll(newDir); err != nil {
			e.auditErr("upgrade", vb.Manifest.Version, err)
			return err
		}
	}
	rec := recordFromVerified(e.installRoot, vb, e.nowTime())
	if err := e.materializeVersion(ctx, rec, vb, sid); err != nil {
		e.auditErr("upgrade", vb.Manifest.Version, err)
		return err
	}
	if err := e.lifecycle.Upgrade(ctx, target, req.DrainTimeout); err != nil {
		_ = e.os.RemoveAll(newDir)
		e.auditErr("upgrade", vb.Manifest.Version, err)
		return err
	}
	next, err := transitionInstallerState(st.State, "upgrade")
	if err != nil {
		e.auditErr("upgrade", vb.Manifest.Version, err)
		return err
	}
	newSt := st
	newSt.State = next
	newSt.Previous = st.Current
	newSt.Current = rec
	newSt.SandboxSID = sid
	newSt.LastOperation = "upgrade"
	if err := saveState(e.os, e.installRoot, newSt, e.nowTime()); err != nil {
		rbErr := e.lifecycle.Rollback(ctx, req.DrainTimeout)
		_ = e.os.RemoveAll(newDir)
		e.auditErr("upgrade", vb.Manifest.Version, fmt.Errorf("%w (lifecycle rollback compensation: %v)", err, rbErr))
		return err
	}
	e.audit("upgrade", "ok", "", vb.Manifest.Version, e.auditSuccessDetail(vb, "upgraded; previous version retained for rollback"))
	return nil
}

// Rollback explicitly rolls back to the recorded previous version. The
// previous payload is verified before drain; drain timeout aborts and keeps
// the current version intact.
func (e *Engine) Rollback(ctx context.Context, timeout time.Duration) error {
	if err := e.requireElevation(ctx); err != nil {
		e.auditErr("rollback", "", err)
		return err
	}
	st, err := loadState(e.os, e.installRoot)
	if err != nil {
		e.auditErr("rollback", "", err)
		return err
	}
	if st.State != InstallerInstalled || st.Current == nil {
		err := coded(ErrNotInstalled, "not_installed", "", "sandboxd is not installed", nil)
		e.auditErr("rollback", "", err)
		return err
	}
	if st.Previous == nil {
		e.auditErr("rollback", st.Current.Version, lifecycle.ErrNoRollbackTarget)
		return lifecycle.ErrNoRollbackTarget
	}
	lc := e.lifecycle.State()
	if lc.State == lifecycle.StateNotInstalled || (lc.InstalledVersion != "" && lc.InstalledVersion != st.Current.Version) {
		err := coded(ErrStateInconsistent, "state_inconsistent", "", "lifecycle state does not match installer state", nil)
		e.auditErr("rollback", st.Current.Version, err)
		return err
	}
	current := lifecycle.VersionInfo{Version: st.Current.Version, ContractVersion: st.Current.ContractVersion}
	previous := lifecycle.VersionInfo{Version: st.Previous.Version, ContractVersion: st.Previous.ContractVersion}
	if err := e.versionPolicy.CheckRollback(current, previous); err != nil {
		e.auditErr("rollback", st.Current.Version, err)
		return err
	}
	if err := e.verifyRecordPayload(st.Previous); err != nil {
		e.auditErr("rollback", st.Current.Version, err)
		return err
	}
	if err := e.lifecycle.Rollback(ctx, timeout); err != nil {
		e.auditErr("rollback", st.Current.Version, err)
		return err
	}
	rolledFrom := st.Current
	next, err := transitionInstallerState(st.State, "rollback")
	if err != nil {
		e.auditErr("rollback", st.Current.Version, err)
		return err
	}
	newSt := st
	newSt.State = next
	newSt.Current = st.Previous
	newSt.Previous = nil
	newSt.LastOperation = "rollback"
	if err := saveState(e.os, e.installRoot, newSt, e.nowTime()); err != nil {
		compErr := e.lifecycle.Upgrade(ctx, lifecycle.VersionInfo{Version: rolledFrom.Version, ContractVersion: rolledFrom.ContractVersion}, timeout)
		e.auditErr("rollback", st.Current.Version, fmt.Errorf("%w (lifecycle upgrade compensation: %v)", err, compErr))
		return err
	}
	if rolledFrom.Dir != newSt.Current.Dir {
		_ = e.os.RemoveAll(versionDir(e.installRoot, rolledFrom.Version))
	}
	if _, err := e.Reaper().Reap(ctx, nil); err != nil {
		e.auditErr("rollback", st.Current.Version, err)
		return err
	}
	e.audit("rollback", "ok", "", newSt.Current.Version, "rolled back to previous version; orphan attempt ACL/SID reaped")
	return nil
}

func bundleMatchesRecord(vb *VerifiedBundle, rec *VersionRecord) error {
	if vb.Manifest.Version != rec.Version || vb.Manifest.ContractVersion != rec.ContractVersion {
		return fmt.Errorf("%w: repair bundle %s/%d != installed %s/%d", lifecycle.ErrVersionIncompatible,
			vb.Manifest.Version, vb.Manifest.ContractVersion, rec.Version, rec.ContractVersion)
	}
	if len(vb.Manifest.Files) != len(rec.Files) {
		return coded(ErrHashMismatch, "repair_bundle_mismatch", "", "bundle file count differs from installed record", nil)
	}
	byPath := make(map[string]InstalledFile, len(rec.Files))
	for _, f := range rec.Files {
		byPath[f.Path] = f
	}
	for _, f := range vb.Manifest.Files {
		old, ok := byPath[f.Path]
		if !ok {
			return coded(ErrHashMismatch, "repair_bundle_mismatch", f.Path, "bundle contains unexpected file", nil)
		}
		norm, _ := normalizeSHA256(f.SHA256)
		if old.SHA256 != norm || old.Size != f.Size {
			return coded(ErrHashMismatch, "repair_bundle_mismatch", f.Path, "bundle file hash/size differs from installed record", nil)
		}
	}
	return nil
}

// Repair idempotently repairs the installed payload/ACL/manifest/autostart.
// Missing or corrupt payload files require a verified same-version bundle;
// intact payloads only reapply ACLs. Running/draining/not_installed refused.
func (e *Engine) Repair(ctx context.Context, bundleDir string) error {
	if err := e.requireElevation(ctx); err != nil {
		e.auditErr("repair", "", err)
		return err
	}
	st, err := loadState(e.os, e.installRoot)
	if err != nil {
		e.auditErr("repair", "", err)
		return err
	}
	if st.State != InstallerInstalled || st.Current == nil {
		err := coded(ErrNotInstalled, "not_installed", "", "sandboxd is not installed", nil)
		e.auditErr("repair", "", err)
		return err
	}
	lc := e.lifecycle.State()
	switch lc.State {
	case lifecycle.StateRunning, lifecycle.StateDraining:
		err := fmt.Errorf("%w: current state %s", lifecycle.ErrRepairNotAllowed, lc.State)
		e.auditErr("repair", st.Current.Version, err)
		return err
	case lifecycle.StateNotInstalled:
		err := coded(ErrStateInconsistent, "state_inconsistent", "", "lifecycle not_installed but installer state installed", nil)
		e.auditErr("repair", st.Current.Version, err)
		return err
	}
	if lc.InstalledVersion != "" && lc.InstalledVersion != st.Current.Version {
		err := coded(ErrStateInconsistent, "state_inconsistent", "", "lifecycle version does not match installer state", nil)
		e.auditErr("repair", st.Current.Version, err)
		return err
	}
	var vb *VerifiedBundle
	if strings.TrimSpace(bundleDir) != "" {
		vb, err = e.verifyBundle(ctx, bundleDir)
		if err != nil {
			e.auditErr("repair", st.Current.Version, err)
			return err
		}
		if err := e.requireUnsignedConfirmation(ctx, "repair", vb); err != nil {
			e.auditErr("repair", st.Current.Version, err)
			return err
		}
		if err := bundleMatchesRecord(vb, st.Current); err != nil {
			e.auditErr("repair", st.Current.Version, err)
			return err
		}
	}
	intact, err := e.payloadIntact(st.Current)
	if err != nil {
		e.auditErr("repair", st.Current.Version, err)
		return err
	}
	sid := st.SandboxSID
	if strings.TrimSpace(sid) == "" {
		sidInfo, err := e.os.EnsureSID(SandboxAccountName)
		if err != nil {
			e.auditErr("repair", st.Current.Version, err)
			return err
		}
		sid = sidInfo.SID
	}
	if !intact {
		if vb == nil {
			err := coded(ErrRepairSourceRequired, "repair_source_required", "", "payload missing/corrupt; provide verified same-version bundle", nil)
			e.auditErr("repair", st.Current.Version, err)
			return err
		}
		if err := e.restorePayloadFiles(ctx, st.Current, vb, sid); err != nil {
			e.auditErr("repair", st.Current.Version, err)
			return err
		}
	} else if err := e.reapplyACLs(st.Current, sid); err != nil {
		e.auditErr("repair", st.Current.Version, err)
		return err
	}
	if err := e.lifecycle.Repair(ctx); err != nil {
		e.auditErr("repair", st.Current.Version, err)
		return err
	}
	next, err := transitionInstallerState(st.State, "repair")
	if err != nil {
		e.auditErr("repair", st.Current.Version, err)
		return err
	}
	newSt := st
	newSt.State = next
	newSt.SandboxSID = sid
	newSt.LastOperation = "repair"
	if err := saveState(e.os, e.installRoot, newSt, e.nowTime()); err != nil {
		e.auditErr("repair", st.Current.Version, err)
		return err
	}
	e.audit("repair", "ok", "", st.Current.Version, e.auditSuccessDetail(vb, "repair completed idempotently"))
	return nil
}

// Uninstall drains/stops via lifecycle.Manager.Uninstall (drain timeout aborts
// keeping running process, autostart, payload and consent), then removes
// installer payload dirs/state/SID and reaps orphan attempt ACL/SID/secret
// holders. Repeated uninstall is idempotent.
func (e *Engine) Uninstall(ctx context.Context, timeout time.Duration) error {
	if err := e.requireElevation(ctx); err != nil {
		e.auditErr("uninstall", "", err)
		return err
	}
	st, err := loadState(e.os, e.installRoot)
	if err != nil {
		e.auditErr("uninstall", "", err)
		return err
	}
	if _, err := transitionInstallerState(st.State, "uninstall"); err != nil {
		e.auditErr("uninstall", "", err)
		return err
	}
	versionStr := ""
	sid := ""
	if st.Current != nil {
		versionStr = st.Current.Version
	}
	if st.State == InstallerInstalled {
		sid = st.SandboxSID
	}
	if err := e.lifecycle.Uninstall(ctx, timeout); err != nil {
		e.auditErr("uninstall", versionStr, err)
		return err
	}
	if strings.TrimSpace(sid) != "" {
		if err := e.os.RemoveACLPrincipal(e.installRoot, sid); err != nil {
			e.auditErr("uninstall", versionStr, err)
			return err
		}
		if err := e.os.DeleteSID(sid); err != nil {
			e.auditErr("uninstall", versionStr, err)
			return err
		}
	}
	if _, err := e.Reaper().Reap(ctx, nil); err != nil {
		e.auditErr("uninstall", versionStr, err)
		return err
	}
	if err := e.os.RemoveAll(e.installRoot); err != nil {
		e.auditErr("uninstall", versionStr, err)
		return err
	}
	e.audit("uninstall", "ok", "", versionStr, "payload/state/SID removed; orphan attempt ACL/SID/secret holders reaped")
	return nil
}
