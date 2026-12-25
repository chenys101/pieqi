package doctor

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/chenys101/pieqi/sandboxd/contract"
)

// Config configures a Doctor instance.
type Config struct {
	Registry *Registry
	// Cache enables TTL/versioned caching for EnsureFresh. Nil = always live.
	Cache CacheStore
	// CacheTTL must be >0 and <=MaxCacheTTL when Cache is set. Default 5m.
	CacheTTL time.Duration
	// AuditSink receives one doctor_check record per live/cached decision.
	AuditSink AuditSink
	// DoctorVersion defaults to DoctorVersion const.
	DoctorVersion  string
	Backend        string
	BackendVersion string
	PolicyVersion  string
	// Listeners is injected listener/tunnel metadata for sensitive-port warnings.
	// Nil yields an explicit "listener_config_missing" warning.
	Listeners *PortConfig
	// RequiredChecks names probes that must be registered; missing ones become
	// synthetic failures (fail-closed).
	RequiredChecks []string
	// DefaultProbeTimeout applies to probes without their own timeout.
	DefaultProbeTimeout time.Duration
	// Now injects clock for tests (nil = time.Now).
	Now func() time.Time
	// NewEventID injects report/audit ID generation for tests.
	NewEventID func() string
}

// Doctor runs live probes, caches healthy results with TTL/version checks,
// writes structured audit records and evaluates listener warnings.
type Doctor struct {
	cfg           Config
	probes        []Probe
	registryNames map[string]bool
	required      []string
	cache         CacheStore
	cacheTTL      time.Duration
	audit         AuditSink
	now           func() time.Time
	newID         func() string
	doctorVersion string
	fingerprint   string

	// flight conflates concurrent live runs on this Doctor. Callers arriving
	// while a run is in flight wait for and share its report; each caller still
	// writes its own audit record. This is independent of CacheStore: startup
	// checks use force=true and intentionally bypass the cache.
	flightMu sync.Mutex
	flight   *liveFlight
}

type liveFlight struct {
	done   chan struct{}
	report Report
	err    error
}

// New validates config and snapshots the probe registry.
func New(cfg Config) (*Doctor, error) {
	if cfg.DefaultProbeTimeout < 0 {
		return nil, errors.New("doctor: DefaultProbeTimeout must be >= 0")
	}
	if cfg.DefaultProbeTimeout == 0 {
		cfg.DefaultProbeTimeout = DefaultProbeTimeout
	}
	if cfg.CacheTTL < 0 {
		return nil, errors.New("doctor: CacheTTL must be > 0")
	}
	if cfg.CacheTTL == 0 {
		cfg.CacheTTL = DefaultCacheTTL
	}
	if cfg.CacheTTL > MaxCacheTTL {
		return nil, fmt.Errorf("doctor: CacheTTL %s exceeds max %s", cfg.CacheTTL, MaxCacheTTL)
	}
	if cfg.DoctorVersion == "" {
		cfg.DoctorVersion = DoctorVersion
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.NewEventID == nil {
		cfg.NewEventID = randomEventID
	}
	reg := cfg.Registry
	if reg == nil {
		reg = NewRegistry()
	}
	probes := reg.List()
	names := make(map[string]bool, len(probes))
	specs := make([]ProbeSpec, 0, len(probes))
	for _, p := range probes {
		spec := p.Spec()
		if err := ValidateProbeSpec(spec); err != nil {
			return nil, err
		}
		if names[spec.Name] {
			return nil, fmt.Errorf("%w: %s", ErrDuplicateProbe, spec.Name)
		}
		names[spec.Name] = true
		specs = append(specs, spec)
	}
	required := make([]string, 0, len(cfg.RequiredChecks))
	for _, n := range cfg.RequiredChecks {
		if n == "" {
			return nil, errors.New("doctor: RequiredChecks contains empty name")
		}
		required = append(required, n)
	}
	d := &Doctor{
		cfg:           cfg,
		probes:        probes,
		registryNames: names,
		required:      required,
		cache:         cfg.Cache,
		cacheTTL:      cfg.CacheTTL,
		audit:         cfg.AuditSink,
		now:           cfg.Now,
		newID:         cfg.NewEventID,
		doctorVersion: cfg.DoctorVersion,
	}
	d.fingerprint = computeFingerprint(d)
	return d, nil
}

func randomEventID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("doctor-%d", time.Now().UnixNano())
	}
	return "doctor-" + hex.EncodeToString(b[:])
}

func computeFingerprint(d *Doctor) string {
	type fpSpec struct {
		Name         string                `json:"name"`
		Category     string                `json:"category"`
		Kind         string                `json:"kind"`
		Required     bool                  `json:"required"`
		BestEffort   bool                  `json:"best_effort"`
		Capability   contract.FeatureFlag  `json:"capability"`
		DenialSource contract.DenialSource `json:"denial_source"`
		Timeout      time.Duration         `json:"timeout"`
	}
	payload := struct {
		DoctorVersion   string      `json:"doctor_version"`
		ContractVersion int         `json:"contract_version"`
		Backend         string      `json:"backend"`
		BackendVersion  string      `json:"backend_version"`
		PolicyVersion   string      `json:"policy_version"`
		Required        []string    `json:"required"`
		Probes          []fpSpec    `json:"probes"`
		Listeners       *PortConfig `json:"listeners,omitempty"`
	}{
		DoctorVersion:   d.doctorVersion,
		ContractVersion: contract.ContractVersion,
		Backend:         d.cfg.Backend,
		BackendVersion:  d.cfg.BackendVersion,
		PolicyVersion:   d.cfg.PolicyVersion,
		Required:        append([]string(nil), d.required...),
		Listeners:       d.cfg.Listeners,
	}
	for _, p := range d.probes {
		s := p.Spec()
		payload.Probes = append(payload.Probes, fpSpec{
			Name: s.Name, Category: s.Category, Kind: s.Kind,
			Required: s.Required, BestEffort: s.BestEffort,
			Capability: s.Capability, DenialSource: s.DenialSource, Timeout: s.Timeout,
		})
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func validateOutcome(spec ProbeSpec, out Outcome) Outcome {
	fail := func(reason, evidence string) Outcome {
		return Outcome{
			Status:     StatusFail,
			ReasonCode: reason,
			Evidence:   sanitizeText(evidence, maxEvidenceRunes),
			Samples:    sanitizeSamples(out.Samples),
		}
	}
	status := out.Status
	switch status {
	case StatusPass, StatusFail, StatusSkipped:
	default:
		return fail("probe_invalid_status", "probe returned invalid status")
	}
	source := out.DenialSource
	if source == "" {
		source = spec.DenialSource
	}
	if source != "" {
		if werr := contract.ValidateDenialSource(source); werr != nil {
			return fail("invalid_denial_source", "probe returned invalid denial_source")
		}
		if spec.BestEffort && source != contract.DenialSourceToolBestEffort {
			return fail("best_effort_source_required",
				"best_effort probe must report denial_source=tool_best_effort")
		}
		if spec.Kind == KindACLDeny && source.IsAuthoritativeOS() {
			return fail("invalid_denial_source",
				"acl_denial probe must not claim authoritative OS source")
		}
	}
	return Outcome{
		Status:       status,
		ReasonCode:   sanitizeText(out.ReasonCode, maxSampleRunes),
		Evidence:     sanitizeText(out.Evidence, maxEvidenceRunes),
		DenialSource: source,
		Samples:      sanitizeSamples(out.Samples),
	}
}

type probeRunResult struct {
	idx     int
	outcome Outcome
	end     time.Time
}

// runResetHook 可选探针扩展：每轮 live 探针开始前调用，用于丢弃上一轮缓存的
// 会话初始化失败（同轮内仍共享失败，fail-closed 语义不变）。
type runResetHook interface {
	ResetForRun()
}

func (d *Doctor) runProbe(ctx context.Context, p Probe, timeout time.Duration) Outcome {
	if timeout <= 0 {
		timeout = d.cfg.DefaultProbeTimeout
	}
	pctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	result := make(chan Outcome, 1)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				result <- Outcome{Status: StatusFail, ReasonCode: "probe_panic", Evidence: "probe panicked"}
			}
		}()
		result <- p.Run(pctx)
	}()
	select {
	case out := <-result:
		// Prefer context cancellation/timeout when both the probe result and
		// pctx.Done() are ready: otherwise Go's select chooses randomly and a
		// probe that reacts to ctx.Done() can race with the timer/cancel,
		// yielding a non-deterministic reason (probe_canceled vs. probe result).
		if ctx.Err() != nil {
			return Outcome{Status: StatusFail, ReasonCode: "probe_canceled", Evidence: "probe canceled"}
		}
		if pctx.Err() != nil {
			return Outcome{Status: StatusFail, ReasonCode: "probe_timeout", Evidence: "probe exceeded timeout"}
		}
		return out
	case <-pctx.Done():
		if ctx.Err() != nil {
			return Outcome{Status: StatusFail, ReasonCode: "probe_canceled", Evidence: "probe canceled"}
		}
		return Outcome{Status: StatusFail, ReasonCode: "probe_timeout", Evidence: "probe exceeded timeout"}
	}
}

// runLive performs at most one live probe run at a time for this Doctor.
// Concurrent callers share the in-flight report instead of starting another
// probe set that would queue on the real-state mutex and burn its own
// per-probe timeout while waiting. Fail-closed semantics are unchanged: the
// shared report is used verbatim, including unhealthy or canceled results.
func (d *Doctor) runLive(ctx context.Context) (Report, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	d.flightMu.Lock()
	if f := d.flight; f != nil {
		d.flightMu.Unlock()
		select {
		case <-f.done:
			return f.report, f.err
		case <-ctx.Done():
			// Return a structurally valid canceled report so EnsureFresh can
			// still write an audit record and purge any cache entry.
			return Report{
				ReportID:        d.newID(),
				DoctorVersion:   d.doctorVersion,
				ContractVersion: contract.ContractVersion,
				Backend:         d.cfg.Backend,
				BackendVersion:  d.cfg.BackendVersion,
				PolicyVersion:   d.cfg.PolicyVersion,
				StartedAt:       d.now(),
				CheckedAt:       d.now(),
				Health:          HealthUnhealthy,
				Canceled:        true,
			}, ctx.Err()
		}
	}
	f := &liveFlight{done: make(chan struct{})}
	d.flight = f
	d.flightMu.Unlock()

	rep, err := d.runLiveOnce(ctx)

	d.flightMu.Lock()
	f.report, f.err = rep, err
	d.flight = nil
	close(f.done)
	d.flightMu.Unlock()
	return rep, err
}

func (d *Doctor) runLiveOnce(ctx context.Context) (Report, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	start := d.now()
	report := Report{
		ReportID:        d.newID(),
		DoctorVersion:   d.doctorVersion,
		ContractVersion: contract.ContractVersion,
		Backend:         d.cfg.Backend,
		BackendVersion:  d.cfg.BackendVersion,
		PolicyVersion:   d.cfg.PolicyVersion,
		StartedAt:       start,
	}
	if len(d.probes) > 0 {
		// 每轮 live 开始前重置探针缓存的跨轮失败状态（若有）：同轮内仍共享失败（fail-closed），
		// 但上一轮的瞬时失败（如 srt-win 状态被占用）不能把 Doctor 永久钉死在 unhealthy。
		for _, p := range d.probes {
			if r, ok := p.(runResetHook); ok {
				r.ResetForRun()
			}
		}
		results := make(chan probeRunResult, len(d.probes))
		var wg sync.WaitGroup
		for i, p := range d.probes {
			wg.Add(1)
			go func(idx int, probe Probe) {
				defer wg.Done()
				spec := probe.Spec()
				out := d.runProbe(ctx, probe, spec.Timeout)
				results <- probeRunResult{idx: idx, outcome: out, end: d.now()}
			}(i, p)
		}
		wg.Wait()
		close(results)
		checks := make([]CheckResult, len(d.probes))
		for res := range results {
			spec := d.probes[res.idx].Spec()
			out := validateOutcome(spec, res.outcome)
			dur := res.end.Sub(start).Milliseconds()
			if dur < 0 {
				dur = 0
			}
			checks[res.idx] = CheckResult{
				Name:         spec.Name,
				Category:     spec.Category,
				Kind:         spec.Kind,
				Required:     spec.Required,
				BestEffort:   spec.BestEffort,
				Capability:   spec.Capability,
				Status:       out.Status,
				Evidence:     out.Evidence,
				ReasonCode:   out.ReasonCode,
				DenialSource: out.DenialSource,
				DurationMS:   dur,
				CheckedAt:    res.end,
				Samples:      out.Samples,
			}
		}
		report.Checks = append(report.Checks, checks...)
	}
	for _, name := range d.required {
		if d.registryNames[name] {
			continue
		}
		report.Checks = append(report.Checks, CheckResult{
			Name:       name,
			Kind:       KindPositive,
			Required:   true,
			Status:     StatusFail,
			ReasonCode: "probe_missing",
			Evidence:   "required probe not registered",
			CheckedAt:  d.now(),
		})
	}
	report.CheckedAt = d.now()
	dur := report.CheckedAt.Sub(start).Milliseconds()
	if dur < 0 {
		dur = 0
	}
	report.DurationMS = dur
	if ctx.Err() != nil {
		report.Canceled = true
	}
	d.aggregate(&report)
	return report, ctx.Err()
}

func (d *Doctor) aggregate(r *Report) {
	sum := Summary{Total: len(r.Checks)}
	var allSamples []SampleSummary
	for i := range r.Checks {
		c := &r.Checks[i]
		if c.CheckedAt.IsZero() {
			c.CheckedAt = r.CheckedAt
		}
		switch c.Status {
		case StatusPass:
			sum.Passed++
		case StatusFail:
			sum.Failed++
		case StatusSkipped:
			sum.Skipped++
		}
		if c.Required {
			sum.RequiredTotal++
			if c.Status != StatusPass {
				sum.RequiredFailed++
			}
		}
		allSamples = append(allSamples, c.Samples...)
	}
	sum.Samples = sanitizeSamples(allSamples)
	r.Summary = sum
	pcfg := PortConfig{}
	if d.cfg.Listeners != nil {
		pcfg = *d.cfg.Listeners
	}
	r.Warnings = sanitizePortWarnings(AnalyzeListeners(pcfg))
	r.HighestWarningSeverity = HighestSeverity(r.Warnings)
	switch {
	case r.Canceled:
		r.Health = HealthUnhealthy
	case len(r.Checks) == 0:
		r.Health = HealthUnhealthy
	case sum.RequiredFailed > 0:
		r.Health = HealthUnhealthy
	case sum.Failed > 0:
		r.Health = HealthDegraded
	default:
		r.Health = HealthHealthy
	}
}

// Run executes a live doctor check (never reads the cache) and writes one
// audit record when an AuditSink is configured.
func (d *Doctor) Run(ctx context.Context) (Report, error) {
	rep, runErr := d.runLive(ctx)
	auditErr := d.writeAudit(ctx, rep, false, false)
	if runErr != nil && auditErr != nil {
		return rep, errors.Join(runErr, auditErr)
	}
	if runErr != nil {
		return rep, runErr
	}
	return rep, auditErr
}

// EnsureFreshForStartup forces a live revalidation before a task starts,
// ignoring any cached result.
func (d *Doctor) EnsureFreshForStartup(ctx context.Context) (Report, error) {
	return d.EnsureFresh(ctx, true)
}

// EnsureFresh returns a fresh healthy report. With force=false it may serve a
// cache entry only when schema, fingerprint, doctor/contract/backend versions
// and TTL are all valid and the clock has not moved backwards. Any invalid,
// stale, corrupt, unhealthy or failing state triggers a live revalidation and
// invalidates the cache (no permanent cache can bypass a failure).
func (d *Doctor) EnsureFresh(ctx context.Context, force bool) (Report, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	status := "miss"
	if force {
		status = "force"
	}
	if !force && d.cache != nil {
		cached, reason, err := d.loadCache(ctx)
		if err != nil {
			return Report{}, err
		}
		if cached != nil {
			if aerr := d.writeAudit(ctx, *cached, true, false); aerr != nil {
				return *cached, aerr
			}
			return *cached, nil
		}
		if reason != "" {
			status = reason
		}
	}
	rep, runErr := d.runLive(ctx)
	rep.CacheStatus = status
	if runErr != nil {
		if d.cache != nil {
			_ = d.cache.Delete(context.Background())
		}
		auditErr := d.writeAudit(ctx, rep, false, force)
		if auditErr != nil {
			return rep, errors.Join(runErr, auditErr)
		}
		return rep, runErr
	}
	if aerr := d.writeAudit(ctx, rep, false, force); aerr != nil {
		if d.cache != nil {
			_ = d.cache.Delete(context.Background())
		}
		return rep, aerr
	}
	if d.cache != nil {
		if rep.Health == HealthHealthy && !rep.Canceled {
			env := buildCacheEnvelope(rep, d.fingerprint, d.now(), d.cacheTTL)
			b, merr := encodeCacheEnvelope(env)
			if merr == nil {
				merr = d.cache.Save(context.Background(), b)
			}
			if merr != nil {
				rep.CacheError = "cache_save_failed"
				rep.CacheStatus = "save_error"
				_ = d.cache.Delete(context.Background())
			}
		} else {
			// Never keep a previously healthy cache after a failed check.
			_ = d.cache.Delete(context.Background())
		}
	}
	return rep, nil
}

func (d *Doctor) loadCache(ctx context.Context) (*Report, string, error) {
	raw, err := d.cache.Load(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return nil, "", ctx.Err()
		}
		return nil, "load_error", nil
	}
	if len(raw) == 0 {
		return nil, "miss", nil
	}
	var env CacheEnvelope
	if err := decodeStrictJSON(raw, &env); err != nil {
		return nil, "corrupt", nil
	}
	reason := validateCacheEnvelope(env, d.now(), d.fingerprint, d.doctorVersion,
		contract.ContractVersion, d.cfg.Backend, d.cfg.BackendVersion,
		d.cfg.PolicyVersion, d.cacheTTL)
	if reason != "" {
		return nil, reason, nil
	}
	rep := env.Report
	rep.Cached = true
	rep.CacheStatus = "hit"
	rep.CacheAgeMS = cacheAgeMS(d.now(), rep.CheckedAt)
	return &rep, "", nil
}

func (d *Doctor) writeAudit(ctx context.Context, rep Report, cached, force bool) error {
	if d.audit == nil {
		return nil
	}
	rec := d.buildAuditRecord(rep, cached, force)
	if err := ValidateAuditRecord(rec); err != nil {
		return err
	}
	actx := ctx
	if actx == nil || actx.Err() != nil {
		actx = context.Background()
	}
	return d.audit.WriteAudit(actx, rec)
}

func (d *Doctor) buildAuditRecord(rep Report, cached, force bool) AuditRecord {
	ts := rep.CheckedAt.UTC().Format(time.RFC3339Nano)
	reason := ""
	if rep.Canceled {
		reason = "canceled"
	} else if len(rep.Checks) == 0 {
		reason = "no_probes"
	} else if rep.Health != HealthHealthy {
		for _, c := range rep.Checks {
			if c.Status != StatusPass && (c.Required || c.Status == StatusFail) {
				reason = c.ReasonCode
				if reason == "" {
					reason = "check_failed"
				}
				break
			}
		}
	}
	payload := AuditPayload{
		DoctorVersion:   rep.DoctorVersion,
		ContractVersion: rep.ContractVersion,
		BackendVersion:  sanitizeText(rep.BackendVersion, maxSampleRunes),
		CheckedAt:       ts,
		Health:          rep.Health,
		Cached:          cached,
		Force:           force,
		Canceled:        rep.Canceled,
		DurationMS:      rep.DurationMS,
		Summary: AuditSummary{
			Total:          rep.Summary.Total,
			Passed:         rep.Summary.Passed,
			Failed:         rep.Summary.Failed,
			Skipped:        rep.Summary.Skipped,
			RequiredTotal:  rep.Summary.RequiredTotal,
			RequiredFailed: rep.Summary.RequiredFailed,
		},
	}
	for _, c := range rep.Checks {
		payload.Checks = append(payload.Checks, AuditCheck{
			Name:         sanitizeText(c.Name, maxSampleRunes),
			Category:     sanitizeText(c.Category, maxSampleRunes),
			Kind:         c.Kind,
			Required:     c.Required,
			BestEffort:   c.BestEffort,
			Status:       c.Status,
			ReasonCode:   sanitizeText(c.ReasonCode, maxSampleRunes),
			DenialSource: c.DenialSource,
			DurationMS:   c.DurationMS,
			Samples:      sanitizeSamples(c.Samples),
		})
	}
	for _, w := range rep.Warnings {
		payload.Warnings = append(payload.Warnings, AuditWarning{
			Code:     sanitizeText(w.Code, maxSampleRunes),
			Severity: w.Severity,
			Listener: sanitizeText(w.Listener, maxSampleRunes),
			Scope:    w.Scope,
			Port:     w.Port,
		})
	}
	return AuditRecord{
		EventID:         "audit-" + d.newID(),
		TS:              ts,
		CheckedAt:       ts,
		EventType:       AuditEventTypeDoctorCheck,
		DenialSource:    contract.DenialSourcePolicy,
		Verdict:         rep.Health,
		ReasonCode:      sanitizeText(reason, maxSampleRunes),
		Operation:       AuditOperationDoctor,
		Backend:         sanitizeText(rep.Backend, maxSampleRunes),
		ContractVersion: strconv.Itoa(rep.ContractVersion),
		PolicyVersion:   sanitizeText(rep.PolicyVersion, maxSampleRunes),
		SourceChannel:   AuditSourceChannelDoctor,
		Payload:         payload,
	}
}
