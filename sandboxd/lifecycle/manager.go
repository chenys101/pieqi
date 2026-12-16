package lifecycle

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"time"
)

// Options 是 Manager 的构造参数；所有系统副作用均通过接口注入（默认 fake/禁用）。
type Options struct {
	RootDir        string
	Identity       *IdentityConfig
	Probe          SystemProbe
	Process        ProcessController
	Autostart      AutostartProvider
	Policy         *VersionPolicy
	Now            func() time.Time
	ExecutablePath string
}

// Manager 是每用户后台进程生命周期管理器（单实例、互斥、显式同意门、状态持久化）。
type Manager struct {
	mu                  sync.Mutex
	rootDir             string
	store               *Store
	lock                *InstanceLock
	probe               SystemProbe
	process             ProcessController
	autostart           AutostartProvider
	policy              VersionPolicy
	now                 func() time.Time
	currentUser         string
	executablePath      string
	state               PersistedState
	recoveredCorruption bool
	closed              bool
}

// NewManager 初始化管理器：校验当前用户身份、获取单实例锁、加载状态并做陈旧 PID 对账。
// 损坏状态文件会隔离并回落到无同意的默认 not_installed（fail-closed）。
func NewManager(opts Options) (*Manager, error) {
	if opts.RootDir == "" {
		return nil, fmt.Errorf("lifecycle: root dir is required")
	}
	probe := opts.Probe
	if probe == nil {
		probe = OSProbe{}
	}
	currentUser, err := probe.CurrentUser()
	if err != nil {
		return nil, fmt.Errorf("lifecycle: resolve current user: %w", err)
	}
	identityUser := currentUser
	isService := false
	if opts.Identity != nil {
		identityUser = opts.Identity.User
		isService = opts.Identity.IsService
	}
	if err := ValidatePerUserIdentity(identityUser, isService, currentUser); err != nil {
		return nil, err
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	process := opts.Process
	if process == nil {
		process = UnavailableProcessController{}
	}
	autostart := opts.Autostart
	if autostart == nil {
		autostart = NewMemoryAutostartProvider(RecommendedAutostartMechanism, currentUser, now)
	}
	policy := DefaultVersionPolicy()
	if opts.Policy != nil {
		policy = *opts.Policy
	}
	executablePath := opts.ExecutablePath
	if executablePath == "" {
		executablePath = filepath.Join(opts.RootDir, "sandboxd")
	}
	store, err := NewStore(opts.RootDir)
	if err != nil {
		return nil, err
	}
	lock, err := AcquireLock(store.LockPath(), probe)
	if err != nil {
		return nil, err
	}
	st, err := store.Load()
	recovered := false
	if err != nil {
		if errors.Is(err, ErrStateCorrupt) {
			recovered = true
			st = NewDefaultState()
		} else {
			_ = lock.Release()
			return nil, err
		}
	}
	m := &Manager{
		rootDir:             opts.RootDir,
		store:               store,
		lock:                lock,
		probe:               probe,
		process:             process,
		autostart:           autostart,
		policy:              policy,
		now:                 now,
		currentUser:         currentUser,
		executablePath:      executablePath,
		state:               st,
		recoveredCorruption: recovered,
	}
	if err := m.reconcileStalePIDLocked(); err != nil {
		_ = lock.Release()
		return nil, err
	}
	return m, nil
}

// Close 释放单实例锁（不停止后台进程；后台进程生命周期独立于控制端）。
func (m *Manager) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil
	}
	m.closed = true
	if m.lock != nil {
		return m.lock.Release()
	}
	return nil
}

// RecoveredFromCorruption 报告本次启动是否从损坏状态文件恢复（测试/诊断用）。
func (m *Manager) RecoveredFromCorruption() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.recoveredCorruption
}

// State 返回当前状态快照（深拷贝 consent 指针）。
func (m *Manager) State() PersistedState {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := m.state
	if m.state.Consent != nil {
		c := *m.state.Consent
		out.Consent = &c
	}
	if m.state.AutostartArgs != nil {
		out.AutostartArgs = append([]string(nil), m.state.AutostartArgs...)
	}
	return out
}

func (m *Manager) ensureOpenLocked() error {
	if m.closed {
		return fmt.Errorf("lifecycle: manager closed")
	}
	return nil
}

func (m *Manager) saveLocked() error {
	m.state.UpdatedAt = m.now().UTC()
	return m.store.Save(m.state)
}

func (m *Manager) transitionLocked(ev Event) error {
	next, err := Transition(m.state.State, ev)
	if err != nil {
		return err
	}
	m.state.State = next
	return nil
}

func (m *Manager) requireConsentLocked() error {
	if m.state.Consent == nil {
		return ErrConsentRequired
	}
	if err := m.state.Consent.Validate(m.currentUser, m.now()); err != nil {
		return fmt.Errorf("%w: %w", ErrConsentRequired, err)
	}
	return nil
}

// reconcileStalePIDLocked 处理持久化 running/draining 但 PID 已不存在（陈旧 PID 恢复）。
func (m *Manager) reconcileStalePIDLocked() error {
	if m.state.State != StateRunning && m.state.State != StateDraining {
		return nil
	}
	if m.state.PID > 0 && m.process.Alive(m.state.PID) {
		return nil
	}
	consentOK := false
	if m.state.Consent != nil && m.state.Consent.Validate(m.currentUser, m.now()) == nil {
		consentOK = true
	}
	m.state.PID = 0
	m.state.PendingAction = ""
	m.state.PendingTargetVersion = ""
	m.state.PendingTargetContract = 0
	m.state.LastError = "stale_pid_recovered"
	if consentOK {
		m.state.State = StateStopped
	} else {
		m.state.State = StateConsentRequired
		m.state.Consent = nil
	}
	return m.saveLocked()
}

// Install 安装 payload 到 consent_required（不写自启、不启动、不记录同意）。
func (m *Manager) Install() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.ensureOpenLocked(); err != nil {
		return err
	}
	if m.state.State != StateNotInstalled {
		return fmt.Errorf("%w: current state %s", ErrAlreadyInstalled, m.state.State)
	}
	v := CurrentVersionInfo()
	if err := m.policy.CheckInstall(v); err != nil {
		return err
	}
	if err := m.store.WritePayloadManifest(v, m.currentUser); err != nil {
		return err
	}
	next, err := Transition(m.state.State, EventInstall)
	if err != nil {
		return err
	}
	m.state = PersistedState{
		SchemaVersion:    SchemaVersion,
		State:            next,
		InstalledVersion: v.Version,
		ContractVersion:  v.ContractVersion,
		UpdatedAt:        m.now().UTC(),
	}
	return m.saveLocked()
}

// GrantConsent 记录显式同意（版本/时间/当前用户）；仅 consent_required 可推进到 installed。
func (m *Manager) GrantConsent(version int, grantedAt time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.ensureOpenLocked(); err != nil {
		return err
	}
	switch m.state.State {
	case StateConsentRequired:
		if version != ConsentVersion {
			return fmt.Errorf("%w: version %d != %d", ErrConsentInvalid, version, ConsentVersion)
		}
		if grantedAt.IsZero() {
			grantedAt = m.now()
		}
		rec := ConsentRecord{Version: version, User: m.currentUser, GrantedAt: grantedAt.UTC()}
		if err := rec.Validate(m.currentUser, m.now()); err != nil {
			return err
		}
		if err := m.transitionLocked(EventGrantConsent); err != nil {
			return err
		}
		m.state.Consent = &rec
		m.state.LastError = ""
		return m.saveLocked()
	case StateInstalled, StateStopped, StateRunning:
		if err := m.requireConsentLocked(); err == nil {
			return nil // 幂等
		} else {
			return err
		}
	default:
		return fmt.Errorf("%w: current state %s", ErrNotInstalled, m.state.State)
	}
}

// DeclineConsent 明确拒绝同意：不注册自启、不启动，保持 consent_required。
func (m *Manager) DeclineConsent(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.ensureOpenLocked(); err != nil {
		return err
	}
	if m.state.State == StateNotInstalled {
		return ErrNotInstalled
	}
	if m.state.State != StateConsentRequired {
		return fmt.Errorf("%w: %s + %s", ErrIllegalTransition, m.state.State, EventDeclineConsent)
	}
	if err := m.autostart.Unregister(ctx, m.currentUser); err != nil {
		return err
	}
	if err := m.transitionLocked(EventDeclineConsent); err != nil {
		return err
	}
	m.state.Consent = nil
	m.state.AutostartRegistered = false
	m.state.AutostartMechanism = ""
	m.state.AutostartExecutable = ""
	m.state.AutostartConfigPath = ""
	m.state.AutostartArgs = nil
	m.state.AutostartDelayedStart = false
	return m.saveLocked()
}

// RevokeConsent 撤回同意：注销自启、停止后台（drain 超时则强制停止），回到 consent_required。
func (m *Manager) RevokeConsent(ctx context.Context, timeout time.Duration) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.ensureOpenLocked(); err != nil {
		return err
	}
	return m.revokeConsentLocked(ctx, timeout)
}

func (m *Manager) revokeConsentLocked(ctx context.Context, timeout time.Duration) error {
	if m.state.State == StateNotInstalled {
		return nil
	}
	if err := m.autostart.Unregister(ctx, m.currentUser); err != nil {
		return err
	}
	if m.state.State == StateRunning {
		if err := m.drainAndStopLocked(ctx, timeout); err != nil {
			// 撤回同意必须停止：drain 超时/失败时强制停止后台进程。
			if m.state.State == StateRunning || m.state.State == StateDraining {
				pid := m.state.PID
				if pid > 0 {
					if stopErr := m.process.Stop(ctx, pid); stopErr != nil {
						return fmt.Errorf("lifecycle: revoke consent stop failed: %w (drain: %v)", stopErr, err)
					}
				}
				if tErr := m.transitionLocked(EventStop); tErr != nil {
					return tErr
				}
				m.state.PID = 0
				if saveErr := m.saveLocked(); saveErr != nil {
					return saveErr
				}
			}
		}
	} else if m.state.State == StateDraining {
		pid := m.state.PID
		if pid > 0 {
			if err := m.process.Stop(ctx, pid); err != nil {
				return err
			}
		}
		if err := m.transitionLocked(EventStop); err != nil {
			return err
		}
		m.state.PID = 0
	}
	m.state.Consent = nil
	m.state.AutostartRegistered = false
	m.state.AutostartMechanism = ""
	m.state.AutostartExecutable = ""
	m.state.AutostartConfigPath = ""
	m.state.AutostartArgs = nil
	m.state.AutostartDelayedStart = false
	if m.state.State != StateConsentRequired {
		if err := m.transitionLocked(EventRevokeConsent); err != nil {
			return err
		}
	}
	return m.saveLocked()
}

// EnableAutostart 注册登录自启（必须先有有效显式同意；未同意拒绝注册自启）。
func (m *Manager) EnableAutostart(ctx context.Context, spec AutostartSpec) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.ensureOpenLocked(); err != nil {
		return err
	}
	switch m.state.State {
	case StateNotInstalled:
		return ErrNotInstalled
	case StateConsentRequired:
		return ErrConsentRequired
	case StateInstalled, StateStopped:
	default:
		return fmt.Errorf("%w: %s + %s", ErrIllegalTransition, m.state.State, EventEnableAutostart)
	}
	if err := m.requireConsentLocked(); err != nil {
		return err
	}
	if spec.User == "" {
		spec.User = m.currentUser
	}
	if spec.Mechanism == "" {
		spec.Mechanism = m.autostart.Mechanism()
	}
	if err := ValidateAutostartSpec(spec, m.currentUser); err != nil {
		return err
	}
	if spec.Mechanism != m.autostart.Mechanism() {
		return fmt.Errorf("%w: provider mechanism %q != spec %q", ErrInvalidAutostartSpec, m.autostart.Mechanism(), spec.Mechanism)
	}
	if err := m.autostart.Register(ctx, spec); err != nil {
		return err
	}
	if err := m.transitionLocked(EventEnableAutostart); err != nil {
		return err
	}
	m.state.AutostartMechanism = spec.Mechanism
	m.state.AutostartRegistered = true
	m.state.AutostartExecutable = spec.ExecutablePath
	m.state.AutostartConfigPath = spec.ConfigPath
	m.state.AutostartArgs = append([]string(nil), spec.Args...)
	m.state.AutostartDelayedStart = spec.DelayedStart
	return m.saveLocked()
}

// DisableAutostart 注销登录自启（幂等）。
func (m *Manager) DisableAutostart(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.ensureOpenLocked(); err != nil {
		return err
	}
	if err := m.autostart.Unregister(ctx, m.currentUser); err != nil {
		return err
	}
	if m.state.State == StateInstalled || m.state.State == StateStopped {
		if err := m.transitionLocked(EventDisableAutostart); err != nil {
			return err
		}
	}
	m.state.AutostartRegistered = false
	m.state.AutostartMechanism = ""
	m.state.AutostartExecutable = ""
	m.state.AutostartConfigPath = ""
	m.state.AutostartArgs = nil
	m.state.AutostartDelayedStart = false
	if m.state.State == StateNotInstalled {
		return nil
	}
	return m.saveLocked()
}

// Start 启动后台进程（需要有效同意；未同意/未安装/排空中拒绝；运行中幂等）。
func (m *Manager) Start(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.ensureOpenLocked(); err != nil {
		return err
	}
	switch m.state.State {
	case StateRunning:
		return nil
	case StateNotInstalled:
		return ErrNotInstalled
	case StateConsentRequired:
		return ErrConsentRequired
	case StateDraining:
		return ErrDrainInProgress
	case StateInstalled, StateStopped:
	default:
		return fmt.Errorf("%w: %s + %s", ErrIllegalTransition, m.state.State, EventStart)
	}
	if err := m.requireConsentLocked(); err != nil {
		return err
	}
	pid, err := m.process.Start(ctx, ProcessSpec{ExecutablePath: m.executablePath, User: m.currentUser})
	if err != nil {
		m.state.LastError = err.Error()
		_ = m.saveLocked()
		return err
	}
	if err := m.transitionLocked(EventStart); err != nil {
		return err
	}
	m.state.PID = pid
	m.state.LastError = ""
	return m.saveLocked()
}

// Stop 停止后台进程（未运行时幂等；draining 中拒绝）。
func (m *Manager) Stop(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.ensureOpenLocked(); err != nil {
		return err
	}
	switch m.state.State {
	case StateRunning:
		pid := m.state.PID
		if pid > 0 {
			if err := m.process.Stop(ctx, pid); err != nil {
				m.state.LastError = err.Error()
				_ = m.saveLocked()
				return err
			}
		}
		if err := m.transitionLocked(EventStop); err != nil {
			return err
		}
		m.state.PID = 0
		m.state.LastError = ""
		return m.saveLocked()
	case StateInstalled:
		if err := m.transitionLocked(EventStop); err != nil {
			return err
		}
		return m.saveLocked()
	case StateStopped, StateNotInstalled, StateConsentRequired:
		return nil
	case StateDraining:
		return ErrDrainInProgress
	default:
		return fmt.Errorf("%w: %s + %s", ErrIllegalTransition, m.state.State, EventStop)
	}
}

// drainAndStopLocked 从 running 进入 draining，等待排空并停止进程。
// 排空超时/失败时回滚到 running（不杀任务、不改版本、不卸载），返回 ErrDrainTimeout 或错误。
func (m *Manager) drainAndStopLocked(ctx context.Context, timeout time.Duration) error {
	if m.state.State != StateRunning {
		return nil
	}
	if timeout <= 0 {
		timeout = DefaultDrainTimeout
	}
	if err := m.transitionLocked(EventBeginDrain); err != nil {
		return err
	}
	if err := m.saveLocked(); err != nil {
		return err
	}
	pid := m.state.PID
	dctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	derr := m.process.Drain(dctx, pid, timeout)
	if derr != nil {
		_ = m.transitionLocked(EventDrainTimeout)
		m.state.LastError = derr.Error()
		_ = m.saveLocked()
		if errors.Is(derr, context.DeadlineExceeded) || errors.Is(derr, ErrDrainTimeout) {
			return fmt.Errorf("%w: pid %d", ErrDrainTimeout, pid)
		}
		return fmt.Errorf("lifecycle: drain failed: %w", derr)
	}
	if pid > 0 {
		if err := m.process.Stop(ctx, pid); err != nil {
			_ = m.transitionLocked(EventDrainTimeout)
			m.state.LastError = err.Error()
			_ = m.saveLocked()
			return fmt.Errorf("lifecycle: stop after drain failed: %w", err)
		}
	}
	if err := m.transitionLocked(EventDrainComplete); err != nil {
		return err
	}
	m.state.PID = 0
	m.state.LastError = ""
	return m.saveLocked()
}

// reconcileAutostartLocked 在版本变更/repair 后按已保存规格幂等重注册自启。
func (m *Manager) reconcileAutostartLocked(ctx context.Context) error {
	if !m.state.AutostartRegistered {
		return nil
	}
	spec := AutostartSpec{
		User:           m.currentUser,
		Mechanism:      m.state.AutostartMechanism,
		ExecutablePath: m.state.AutostartExecutable,
		ConfigPath:     m.state.AutostartConfigPath,
		Args:           append([]string(nil), m.state.AutostartArgs...),
		DelayedStart:   m.state.AutostartDelayedStart,
	}
	if err := ValidateAutostartSpec(spec, m.currentUser); err != nil {
		return err
	}
	return m.autostart.Register(ctx, spec)
}

// Upgrade 升级到 target（显式调用，不静默自动升级）：先校验版本兼容，再排空。
// drain 超时 abort：回到 running、版本不变、旧进程继续运行。
func (m *Manager) Upgrade(ctx context.Context, target VersionInfo, timeout time.Duration) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.ensureOpenLocked(); err != nil {
		return err
	}
	switch m.state.State {
	case StateNotInstalled:
		return ErrNotInstalled
	case StateConsentRequired:
		return ErrConsentRequired
	case StateDraining:
		return ErrDrainInProgress
	case StateInstalled, StateStopped, StateRunning:
	default:
		return fmt.Errorf("%w: %s + %s", ErrIllegalTransition, m.state.State, EventUpgradeStart)
	}
	if err := m.requireConsentLocked(); err != nil {
		return err
	}
	current := VersionInfo{Version: m.state.InstalledVersion, ContractVersion: m.state.ContractVersion}
	if err := m.policy.CheckUpgrade(current, target); err != nil {
		return err
	}
	cmp, err := CompareVersions(target.Version, current.Version)
	if err != nil {
		return err
	}
	if cmp == 0 {
		return nil // 同版本幂等
	}
	if m.state.State == StateRunning {
		if err := m.drainAndStopLocked(ctx, timeout); err != nil {
			return err
		}
	}
	m.state.PreviousVersion = current.Version
	m.state.PreviousContractVersion = current.ContractVersion
	m.state.InstalledVersion = target.Version
	m.state.ContractVersion = target.ContractVersion
	if err := m.store.WritePayloadManifest(target, m.currentUser); err != nil {
		return err
	}
	if err := m.transitionLocked(EventUpgradeComplete); err != nil {
		return err
	}
	m.state.LastError = ""
	if err := m.reconcileAutostartLocked(ctx); err != nil {
		return err
	}
	return m.saveLocked()
}

// Rollback 显式回滚到升级前的记录版本；drain 超时同样 abort 回 running。
func (m *Manager) Rollback(ctx context.Context, timeout time.Duration) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.ensureOpenLocked(); err != nil {
		return err
	}
	switch m.state.State {
	case StateNotInstalled:
		return ErrNotInstalled
	case StateConsentRequired:
		return ErrConsentRequired
	case StateDraining:
		return ErrDrainInProgress
	case StateInstalled, StateStopped, StateRunning:
	default:
		return fmt.Errorf("%w: %s + %s", ErrIllegalTransition, m.state.State, EventRollback)
	}
	if err := m.requireConsentLocked(); err != nil {
		return err
	}
	if m.state.PreviousVersion == "" {
		return ErrNoRollbackTarget
	}
	current := VersionInfo{Version: m.state.InstalledVersion, ContractVersion: m.state.ContractVersion}
	previous := VersionInfo{Version: m.state.PreviousVersion, ContractVersion: m.state.PreviousContractVersion}
	if err := m.policy.CheckRollback(current, previous); err != nil {
		return err
	}
	if m.state.State == StateRunning {
		if err := m.drainAndStopLocked(ctx, timeout); err != nil {
			return err
		}
	}
	m.state.InstalledVersion = previous.Version
	m.state.ContractVersion = previous.ContractVersion
	m.state.PreviousVersion = ""
	m.state.PreviousContractVersion = 0
	if err := m.store.WritePayloadManifest(previous, m.currentUser); err != nil {
		return err
	}
	if err := m.transitionLocked(EventRollback); err != nil {
		return err
	}
	m.state.LastError = ""
	if err := m.reconcileAutostartLocked(ctx); err != nil {
		return err
	}
	return m.saveLocked()
}

// Repair 修复已安装 payload/manifest 与自启登记（幂等）；运行中/排空中/未安装拒绝。
func (m *Manager) Repair(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.ensureOpenLocked(); err != nil {
		return err
	}
	switch m.state.State {
	case StateNotInstalled:
		return fmt.Errorf("%w: not installed", ErrRepairNotAllowed)
	case StateRunning, StateDraining:
		return fmt.Errorf("%w: current state %s", ErrRepairNotAllowed, m.state.State)
	case StateConsentRequired:
		v := VersionInfo{Version: m.state.InstalledVersion, ContractVersion: m.state.ContractVersion}
		if err := m.policy.CheckInstall(v); err != nil {
			return err
		}
		if err := m.store.WritePayloadManifest(v, m.currentUser); err != nil {
			return err
		}
		if err := m.transitionLocked(EventRepair); err != nil {
			return err
		}
		m.state.LastError = ""
		return m.saveLocked()
	case StateInstalled, StateStopped:
		if err := m.requireConsentLocked(); err != nil {
			return err
		}
		v := VersionInfo{Version: m.state.InstalledVersion, ContractVersion: m.state.ContractVersion}
		if err := m.policy.CheckInstall(v); err != nil {
			return err
		}
		if err := m.store.WritePayloadManifest(v, m.currentUser); err != nil {
			return err
		}
		if err := m.reconcileAutostartLocked(ctx); err != nil {
			return err
		}
		if err := m.transitionLocked(EventRepair); err != nil {
			return err
		}
		m.state.LastError = ""
		return m.saveLocked()
	default:
		return fmt.Errorf("%w: %s + %s", ErrIllegalTransition, m.state.State, EventRepair)
	}
}

// Uninstall 卸载：先停止/排空（超时 abort，保持运行与文件/自启不动），
// 成功后注销自启、清理 payload 与状态；对 not_installed 重复调用幂等。
func (m *Manager) Uninstall(ctx context.Context, timeout time.Duration) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.ensureOpenLocked(); err != nil {
		return err
	}
	switch m.state.State {
	case StateNotInstalled:
		if err := m.autostart.Unregister(ctx, m.currentUser); err != nil {
			return err
		}
		if err := m.store.RemovePayload(); err != nil {
			return err
		}
		m.state = NewDefaultState()
		return m.store.Delete()
	case StateDraining:
		return ErrDrainInProgress
	case StateRunning:
		if err := m.drainAndStopLocked(ctx, timeout); err != nil {
			return err
		}
	}
	if err := m.autostart.Unregister(ctx, m.currentUser); err != nil {
		return err
	}
	if err := m.store.RemovePayload(); err != nil {
		return err
	}
	if err := m.transitionLocked(EventUninstall); err != nil {
		return err
	}
	m.state = NewDefaultState()
	return m.store.Delete()
}

// ProcessExit 记录后台进程已退出（崩溃/被外部终止对账）；仅 running 可迁移到 stopped。
func (m *Manager) ProcessExit(pid int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.ensureOpenLocked(); err != nil {
		return err
	}
	if m.state.State != StateRunning {
		return fmt.Errorf("%w: %s + %s", ErrIllegalTransition, m.state.State, EventProcessExit)
	}
	if pid > 0 && m.state.PID > 0 && pid != m.state.PID {
		return fmt.Errorf("lifecycle: process exit pid %d != tracked pid %d", pid, m.state.PID)
	}
	if err := m.transitionLocked(EventProcessExit); err != nil {
		return err
	}
	m.state.PID = 0
	return m.saveLocked()
}
