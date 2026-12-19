// Package drill implements a repeatable, fake-backed M5-6 drill harness for the
// sandboxd install/health/enable/upgrade/rollback/repair/uninstall lifecycle and
// crash reconciliation scenarios.
//
// Everything in this package is in-memory or t.TempDir()-backed: it never
// installs anything, never mutates the registry/scheduled tasks/services, never
// starts or stops a real process, and never calls srt-win. The real Windows
// elevation drill is documented in docs/notes/sandbox-m5-6-drill-runbook.md and
// scripts/windows/m5-6-drill.ps1 (dry-run only).
package drill

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/chenys101/pieqi/sandboxd/contract"
	"github.com/chenys101/pieqi/sandboxd/doctor"
	"github.com/chenys101/pieqi/sandboxd/lifecycle"
	"github.com/chenys101/pieqi/sandboxd/version"
)

const (
	DefaultUser          = "drill-user"
	DefaultBackend       = "srt-win"
	DefaultPolicyVersion = "v5"
	DefaultParserVersion = "1"
)

var (
	ErrUnhealthy                    = errors.New("drill: doctor is not healthy; start refused")
	ErrSignatureRequired            = errors.New("drill: signature verifier required")
	ErrUnsigned                     = errors.New("drill: installer/payload is not signed")
	ErrUnsignedConfirmationRequired = errors.New("drill: explicit confirmation required for unsigned payload")
	ErrPublisherMismatch            = errors.New("drill: signature publisher mismatch")
	ErrHashMismatch                 = errors.New("drill: payload hash mismatch")
	ErrReconcileNotConfigured       = errors.New("drill: reconcile hook not configured")
)

type AttemptRef struct {
	TaskID  string `json:"task_id"`
	Attempt int    `json:"attempt"`
}

type ReconcileReport struct {
	Reclaimed       []string `json:"reclaimed,omitempty"`
	Kept            []string `json:"kept,omitempty"`
	ReclaimedSecret []string `json:"reclaimed_secret,omitempty"`
	Count           int      `json:"count"`
}

type ReconcileFunc func(ctx context.Context, active []AttemptRef) (ReconcileReport, error)

type SignatureStatus struct {
	Signed    bool
	Publisher string
	Hash      string
}

type SignatureVerifier func(path string) (SignatureStatus, error)

type Config struct {
	RootDir           string
	User              string
	Now               func() time.Time
	ExecutablePath    string
	Backend           string
	BackendVersion    string
	PolicyVersion     string
	ParserVersion     string
	ExpectedPublisher string
	ExpectedHash      string
	RequireSignature  bool
	UnsignedConfirmed bool
	VerifySignature   SignatureVerifier
	Reconcile         ReconcileFunc
}

type VersionSnapshot struct {
	InstalledVersion string `json:"installed_version"`
	ContractVersion  int    `json:"contract_version"`
	Backend          string `json:"backend"`
	BackendVersion   string `json:"backend_version"`
	PolicyVersion    string `json:"policy_version"`
	ParserVersion    string `json:"parser_version"`
	DoctorVersion    string `json:"doctor_version"`
}

type Harness struct {
	cfg        Config
	rootDir    string
	now        func() time.Time
	exe        string
	probe      *lifecycle.FakeProbe
	process    *lifecycle.FakeProcessController
	autostart  *lifecycle.MemoryAutostartProvider
	manager    *lifecycle.Manager
	cache      *doctor.MemoryCache
	audit      *doctor.MemoryAuditSink
	doctor     *doctor.Doctor
	probeMu    sync.Mutex
	probeState map[string]string
	idMu       sync.Mutex
	idSeq      int
	leaseMu    sync.Mutex
	leaseState contract.AppliedLeasePlanState
}

func DefaultNow() time.Time {
	return time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
}

func New(cfg Config) (*Harness, error) {
	if cfg.RootDir == "" {
		return nil, errors.New("drill: RootDir is required")
	}
	if cfg.User == "" {
		cfg.User = DefaultUser
	}
	if cfg.Now == nil {
		cfg.Now = DefaultNow
	}
	if cfg.Backend == "" {
		cfg.Backend = DefaultBackend
	}
	if cfg.BackendVersion == "" {
		cfg.BackendVersion = version.Version
	}
	if cfg.PolicyVersion == "" {
		cfg.PolicyVersion = DefaultPolicyVersion
	}
	if cfg.ParserVersion == "" {
		cfg.ParserVersion = DefaultParserVersion
	}
	rootDir := cfg.RootDir
	exe := cfg.ExecutablePath
	if exe == "" {
		exe = filepath.Join(rootDir, "sandboxd.exe")
	}
	h := &Harness{
		cfg:        cfg,
		rootDir:    rootDir,
		now:        cfg.Now,
		exe:        exe,
		probe:      &lifecycle.FakeProbe{User: cfg.User, PID: 100, Alive: map[int]bool{100: true}},
		process:    lifecycle.NewFakeProcessController(),
		autostart:  lifecycle.NewMemoryAutostartProvider(lifecycle.RecommendedAutostartMechanism, cfg.User, cfg.Now),
		cache:      doctor.NewMemoryCache(),
		audit:      doctor.NewMemoryAuditSink(),
		probeState: make(map[string]string),
	}
	m, err := h.newManager()
	if err != nil {
		return nil, err
	}
	h.manager = m
	if err := h.initDoctor(); err != nil {
		_ = m.Close()
		return nil, err
	}
	return h, nil
}

func (h *Harness) newManager() (*lifecycle.Manager, error) {
	return lifecycle.NewManager(lifecycle.Options{
		RootDir:        h.rootDir,
		Probe:          h.probe,
		Process:        h.process,
		Autostart:      h.autostart,
		Now:            h.now,
		ExecutablePath: h.exe,
	})
}

func (h *Harness) initDoctor() error {
	for _, spec := range doctor.StandardProbeSpecs() {
		h.probeState[spec.Name] = doctor.StatusPass
	}
	reg := doctor.NewRegistry()
	for _, spec := range doctor.StandardProbeSpecs() {
		spec := spec
		probe := doctor.NewFuncProbe(spec, func(ctx context.Context) doctor.Outcome {
			h.probeMu.Lock()
			status := h.probeState[spec.Name]
			h.probeMu.Unlock()
			if status == "" {
				status = doctor.StatusPass
			}
			out := doctor.Outcome{Status: status}
			if status == doctor.StatusFail {
				out.ReasonCode = "drill_injected_failure"
				out.Evidence = "injected failure for drill scenario"
			}
			return out
		})
		if err := reg.Register(probe); err != nil {
			return err
		}
	}
	required := make([]string, 0, len(doctor.StandardProbeSpecs()))
	for _, spec := range doctor.StandardProbeSpecs() {
		if spec.Required {
			required = append(required, spec.Name)
		}
	}
	listeners := &doctor.PortConfig{
		Listeners: []doctor.ListenerInfo{
			{Name: "api", Kind: "api", Address: "127.0.0.1:3000", Sensitive: true, AuthMode: "host_credential"},
		},
	}
	d, err := doctor.New(doctor.Config{
		Registry:       reg,
		Cache:          h.cache,
		CacheTTL:       doctor.DefaultCacheTTL,
		AuditSink:      h.audit,
		Backend:        h.cfg.Backend,
		BackendVersion: h.cfg.BackendVersion,
		PolicyVersion:  h.cfg.PolicyVersion,
		Listeners:      listeners,
		RequiredChecks: required,
		Now:            h.now,
		NewEventID: func() string {
			h.idMu.Lock()
			defer h.idMu.Unlock()
			h.idSeq++
			return fmt.Sprintf("drill-doctor-%d", h.idSeq)
		},
	})
	if err != nil {
		return err
	}
	h.doctor = d
	return nil
}

func (h *Harness) Close() error {
	if h.manager == nil {
		return nil
	}
	return h.manager.Close()
}

func (h *Harness) Reopen() error {
	if h.manager != nil {
		if err := h.manager.Close(); err != nil {
			return err
		}
	}
	m, err := h.newManager()
	if err != nil {
		return err
	}
	h.manager = m
	return nil
}

func (h *Harness) Manager() *lifecycle.Manager                   { return h.manager }
func (h *Harness) Process() *lifecycle.FakeProcessController     { return h.process }
func (h *Harness) Autostart() *lifecycle.MemoryAutostartProvider { return h.autostart }
func (h *Harness) Probe() *lifecycle.FakeProbe                   { return h.probe }
func (h *Harness) Doctor() *doctor.Doctor                        { return h.doctor }
func (h *Harness) AuditSink() *doctor.MemoryAuditSink            { return h.audit }
func (h *Harness) Cache() *doctor.MemoryCache                    { return h.cache }
func (h *Harness) RootDir() string                               { return h.rootDir }
func (h *Harness) ExecutablePath() string                        { return h.exe }
func (h *Harness) Now() time.Time                                { return h.now() }
func (h *Harness) StatePath() string                             { return filepath.Join(h.rootDir, "lifecycle-state.json") }
func (h *Harness) State() lifecycle.PersistedState               { return h.manager.State() }

func (h *Harness) DefaultAutostartSpec() lifecycle.AutostartSpec {
	return lifecycle.AutostartSpec{
		User:           h.cfg.User,
		Mechanism:      lifecycle.RecommendedAutostartMechanism,
		ExecutablePath: h.exe,
		Args:           []string{"--background"},
		DelayedStart:   true,
	}
}

func (h *Harness) InstallAndConsent() error {
	if err := h.manager.Install(); err != nil {
		return err
	}
	return h.manager.GrantConsent(lifecycle.ConsentVersion, h.now())
}

func (h *Harness) CheckSignature() (SignatureStatus, error) {
	if h.cfg.VerifySignature == nil {
		if h.cfg.RequireSignature {
			return SignatureStatus{}, ErrSignatureRequired
		}
		if !h.cfg.UnsignedConfirmed {
			return SignatureStatus{}, ErrUnsignedConfirmationRequired
		}
		return SignatureStatus{Signed: false}, nil
	}
	st, err := h.cfg.VerifySignature(h.exe)
	if err != nil {
		return st, err
	}
	if !st.Signed {
		if h.cfg.RequireSignature {
			return st, ErrUnsigned
		}
		if !h.cfg.UnsignedConfirmed {
			return st, ErrUnsignedConfirmationRequired
		}
		return st, nil
	}
	if h.cfg.ExpectedPublisher != "" && st.Publisher != h.cfg.ExpectedPublisher {
		return st, fmt.Errorf("%w: got %q want %q", ErrPublisherMismatch, st.Publisher, h.cfg.ExpectedPublisher)
	}
	if h.cfg.ExpectedHash != "" && st.Hash != h.cfg.ExpectedHash {
		return st, fmt.Errorf("%w: got %q want %q", ErrHashMismatch, st.Hash, h.cfg.ExpectedHash)
	}
	return st, nil
}

func (h *Harness) InstallGuarded() error {
	if _, err := h.CheckSignature(); err != nil {
		return err
	}
	return h.manager.Install()
}

func (h *Harness) SetProbeStatus(name, status string) {
	h.probeMu.Lock()
	defer h.probeMu.Unlock()
	h.probeState[name] = status
}

func (h *Harness) SetAllProbes(status string) {
	h.probeMu.Lock()
	defer h.probeMu.Unlock()
	for _, spec := range doctor.StandardProbeSpecs() {
		h.probeState[spec.Name] = status
	}
}

func (h *Harness) SetAllProbesPass() { h.SetAllProbes(doctor.StatusPass) }

func (h *Harness) RunDoctorLive(ctx context.Context) (doctor.Report, error) {
	return h.doctor.EnsureFreshForStartup(ctx)
}

func (h *Harness) StartWithDoctorGate(ctx context.Context) error {
	rep, err := h.doctor.EnsureFreshForStartup(ctx)
	if err != nil {
		return err
	}
	if rep.Health != doctor.HealthHealthy {
		return fmt.Errorf("%w: health=%s required_failed=%d", ErrUnhealthy, rep.Health, rep.Summary.RequiredFailed)
	}
	return h.manager.Start(ctx)
}

func (h *Harness) ApplyLeasePlan(plan contract.LeasePlan, expected uint64) (contract.ApplyLeasePlanResponse, *contract.WireError) {
	h.leaseMu.Lock()
	defer h.leaseMu.Unlock()
	req := contract.ApplyLeasePlanRequest{
		RequestID:               fmt.Sprintf("drill-plan-%d", plan.Revision),
		Plan:                    plan,
		ExpectedAppliedRevision: expected,
	}
	next, werr := contract.ApplyLeasePlanState(h.leaseState, req)
	if werr != nil {
		return contract.ApplyLeasePlanResponse{OK: false, AppliedRevision: h.leaseState.Revision, Error: werr}, werr
	}
	h.leaseState = next
	digest, err := contract.PlanDigest(plan)
	if err != nil {
		return contract.ApplyLeasePlanResponse{OK: false, AppliedRevision: h.leaseState.Revision}, contract.NewError(contract.CodeInternalError, err.Error())
	}
	return contract.ApplyLeasePlanResponse{
		RequestID:       req.RequestID,
		OK:              true,
		AppliedRevision: next.Revision,
		PlanDigest:      digest,
	}, nil
}

func (h *Harness) AppliedLeaseRevision() uint64 {
	h.leaseMu.Lock()
	defer h.leaseMu.Unlock()
	return h.leaseState.Revision
}

func (h *Harness) Reconcile(ctx context.Context, active []AttemptRef) (ReconcileReport, error) {
	if h.cfg.Reconcile == nil {
		return ReconcileReport{}, ErrReconcileNotConfigured
	}
	return h.cfg.Reconcile(ctx, active)
}

func (h *Harness) VersionSnapshot() VersionSnapshot {
	st := h.manager.State()
	return VersionSnapshot{
		InstalledVersion: st.InstalledVersion,
		ContractVersion:  contract.ContractVersion,
		Backend:          h.cfg.Backend,
		BackendVersion:   h.cfg.BackendVersion,
		PolicyVersion:    h.cfg.PolicyVersion,
		ParserVersion:    h.cfg.ParserVersion,
		DoctorVersion:    doctor.DoctorVersion,
	}
}

func (h *Harness) LastAuditRecord() (doctor.AuditRecord, bool) {
	recs := h.audit.Records()
	if len(recs) == 0 {
		return doctor.AuditRecord{}, false
	}
	return recs[len(recs)-1], true
}

func (h *Harness) VerifyVersionConsistency() error {
	st := h.manager.State()
	if st.ContractVersion != 0 && st.ContractVersion != contract.ContractVersion {
		return fmt.Errorf("drill: state contract %d != contract %d", st.ContractVersion, contract.ContractVersion)
	}
	recs := h.audit.Records()
	for i, rec := range recs {
		if err := doctor.ValidateAuditRecord(rec); err != nil {
			return fmt.Errorf("drill: audit record %d invalid: %w", i, err)
		}
		if rec.ContractVersion != strconv.Itoa(contract.ContractVersion) {
			return fmt.Errorf("drill: audit %d contract_version %q != %d", i, rec.ContractVersion, contract.ContractVersion)
		}
		if rec.Payload.ContractVersion != contract.ContractVersion {
			return fmt.Errorf("drill: audit %d payload contract %d != %d", i, rec.Payload.ContractVersion, contract.ContractVersion)
		}
		if rec.PolicyVersion != h.cfg.PolicyVersion {
			return fmt.Errorf("drill: audit %d policy_version %q != %q", i, rec.PolicyVersion, h.cfg.PolicyVersion)
		}
		if rec.Backend != h.cfg.Backend {
			return fmt.Errorf("drill: audit %d backend %q != %q", i, rec.Backend, h.cfg.Backend)
		}
		if rec.Payload.DoctorVersion != doctor.DoctorVersion {
			return fmt.Errorf("drill: audit %d doctor_version %q != %q", i, rec.Payload.DoctorVersion, doctor.DoctorVersion)
		}
	}
	return nil
}

func (h *Harness) PayloadManifest() (map[string]any, error) {
	data, err := os.ReadFile(filepath.Join(h.rootDir, "payload", "manifest.json"))
	if err != nil {
		return nil, err
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	return m, nil
}

func (h *Harness) PayloadExists() bool {
	_, err := os.Stat(filepath.Join(h.rootDir, "payload"))
	return err == nil
}

func (h *Harness) CorruptStateFile() error {
	if err := os.MkdirAll(h.rootDir, 0o700); err != nil {
		return err
	}
	return os.WriteFile(h.StatePath(), []byte("{corrupt-drill-state"), 0o600)
}

func (h *Harness) SetProbePIDAlive(pid int, alive bool) {
	if h.probe.Alive == nil {
		h.probe.Alive = make(map[int]bool)
	}
	h.probe.Alive[pid] = alive
}

func (h *Harness) WriteLockOwner(pid int, token string) error {
	lockDir := filepath.Join(h.rootDir, "lifecycle.lock")
	if err := os.MkdirAll(lockDir, 0o700); err != nil {
		return err
	}
	owner := map[string]any{
		"pid":        pid,
		"token":      token,
		"created_at": h.now().UTC().Format(time.RFC3339Nano),
	}
	data, err := json.Marshal(owner)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(lockDir, "owner.json"), data, 0o600)
}

func (h *Harness) SaveState(st lifecycle.PersistedState) error {
	store, err := lifecycle.NewStore(h.rootDir)
	if err != nil {
		return err
	}
	return store.Save(st)
}
