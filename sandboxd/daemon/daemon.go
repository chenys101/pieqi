// Package daemon implements the sandboxd foreground daemon host: explicit
// consent/state gate, single-instance lifecycle reuse, local named-pipe
// control server with injected selftest provider and graceful shutdown.
//
// It does not install the daemon, does not register login autostart, does not
// control system services, does not elevate and never runs real srt-win or
// fs-helper processes by default.
package daemon

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/chenys101/pieqi/sandboxd/controlpipe"
	"github.com/chenys101/pieqi/sandboxd/lifecycle"
)

var errInvalidCurrentPID = errors.New("daemon: current pid is invalid")

// Daemon is a foreground sandboxd host instance.
type Daemon struct {
	cfg      Config
	now      func() time.Time
	probe    lifecycle.SystemProbe
	pipeName string

	mu       sync.Mutex
	started  bool
	closed   bool
	stopping bool
	mgr      *lifecycle.Manager
	srv      *controlpipe.Server
	stopCh   chan struct{}
	stopDone chan struct{}
	stopErr  error
}

// PipeName returns the validated local control pipe name.
func (d *Daemon) PipeName() string { return d.pipeName }

// ActiveConnections reports the current control-plane connection count.
func (d *Daemon) ActiveConnections() int {
	d.mu.Lock()
	srv := d.srv
	d.mu.Unlock()
	if srv == nil {
		return 0
	}
	return srv.ActiveConnections()
}

// Start performs the startup sequence: consent/state gate and lifecycle lock,
// provider assembly, control pipe server creation/start. Any failure releases
// the lock and returns lifecycle state to stopped (fail-closed).
func (d *Daemon) Start() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.started {
		return newError(CodeAlreadyStarted, "daemon is already started", nil)
	}
	if d.closed {
		return newError(CodeAlreadyStarted, "daemon was already stopped", nil)
	}

	mgr, err := lifecycle.NewManager(lifecycle.Options{
		RootDir:        d.cfg.StateDir,
		Identity:       d.cfg.Identity,
		Probe:          d.probe,
		Process:        selfProcessController{probe: d.probe},
		Now:            d.now,
		ExecutablePath: d.cfg.ExecutablePath,
	})
	if err != nil {
		return mapManagerError(err)
	}
	abort := func() {
		_ = mgr.Close()
	}

	st := mgr.State()
	switch st.State {
	case lifecycle.StateNotInstalled:
		abort()
		return newError(CodeNotInstalled, "sandboxd is not installed; explicit installation and consent are required", lifecycle.ErrNotInstalled)
	case lifecycle.StateConsentRequired:
		abort()
		return newError(CodeConsentRequired, "explicit user consent is required before starting", lifecycle.ErrConsentRequired)
	case lifecycle.StateDraining:
		abort()
		return newError(CodeStateDraining, "sandboxd is draining and cannot start", lifecycle.ErrDrainInProgress)
	case lifecycle.StateRunning:
		curPID := d.probe.CurrentPID()
		if st.PID > 0 && st.PID != curPID {
			abort()
			return newError(CodeAlreadyRunning, "another sandboxd instance is recorded as running", lifecycle.ErrAlreadyRunning)
		}
	case lifecycle.StateInstalled, lifecycle.StateStopped:
	default:
		abort()
		return newError(CodeInvalidConfig, "persisted lifecycle state is not startable", nil)
	}

	currentUser, uerr := d.probe.CurrentUser()
	if uerr != nil || strings.TrimSpace(currentUser) == "" {
		abort()
		return newError(CodeInvalidIdentity, "could not determine current user identity", uerr)
	}
	if st.Consent == nil {
		abort()
		return newError(CodeConsentRequired, "explicit user consent is required before starting", lifecycle.ErrConsentRequired)
	}
	if cerr := st.Consent.Validate(currentUser, d.now()); cerr != nil {
		abort()
		return newError(CodeConsentRequired, "explicit user consent is not valid for this user or consent version", lifecycle.ErrConsentRequired)
	}

	provider, err := buildSelfTestProvider(d.cfg)
	if err != nil {
		abort()
		return err
	}

	if err := mgr.Start(context.Background()); err != nil {
		abort()
		return mapManagerStartError(err)
	}
	rollbackLifecycle := func() {
		_ = mgr.Stop(context.Background())
		_ = mgr.Close()
	}

	pol := controlpipe.PeerPolicy{}
	if d.cfg.PeerPolicy != nil {
		pol = *d.cfg.PeerPolicy
	}
	srv, err := controlpipe.NewServer(controlpipe.Config{
		PipeName:         d.pipeName,
		Security:         d.cfg.Security,
		ServerProfile:    buildServerProfile(d.cfg.ServerProfile),
		ForbiddenPaths:   append([]string(nil), d.cfg.ForbiddenPaths...),
		MaxConnections:   d.cfg.MaxConnections,
		MaxFrameBytes:    d.cfg.MaxFrameBytes,
		HandshakeTimeout: d.cfg.HandshakeTimeout,
		ReadTimeout:      d.cfg.ReadTimeout,
		WriteTimeout:     d.cfg.WriteTimeout,
		MaxRequestIDs:    d.cfg.MaxRequestIDs,
		PeerPolicy:       pol,
		PeerInspector:    d.cfg.PeerInspector,
		SelfTestProvider: provider,
		SelfTestTimeout:  d.cfg.SelfTestTimeout,
	})
	if err != nil {
		rollbackLifecycle()
		return newError(CodePipeConfigInvalid, "control pipe configuration is invalid", err)
	}
	if err := srv.Start(); err != nil {
		rollbackLifecycle()
		return newError(CodePipeStartFailed, "failed to start local control pipe", err)
	}

	d.mgr = mgr
	d.srv = srv
	d.stopCh = make(chan struct{})
	d.stopDone = nil
	d.stopErr = nil
	d.stopping = false
	d.started = true
	return nil
}

// Run starts the daemon and blocks until ctx is canceled or Stop is called,
// then performs graceful shutdown.
func (d *Daemon) Run(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := d.Start(); err != nil {
		return err
	}
	d.mu.Lock()
	stopCh := d.stopCh
	d.mu.Unlock()
	select {
	case <-ctx.Done():
	case <-stopCh:
	}
	return d.Stop()
}

// Stop gracefully cancels in-flight selftests/connections, closes the pipe,
// transitions lifecycle state to stopped, releases the lock and is idempotent.
func (d *Daemon) Stop() error {
	d.mu.Lock()
	if !d.started {
		err := d.stopErr
		d.mu.Unlock()
		return err
	}
	if d.stopping {
		done := d.stopDone
		d.mu.Unlock()
		<-done
		d.mu.Lock()
		err := d.stopErr
		d.mu.Unlock()
		return err
	}
	d.stopping = true
	d.stopDone = make(chan struct{})
	done := d.stopDone
	close(d.stopCh)
	srv := d.srv
	mgr := d.mgr
	d.mu.Unlock()

	var errs []error
	if srv != nil {
		if err := srv.Stop(); err != nil {
			errs = append(errs, err)
		}
	}
	if mgr != nil {
		if err := mgr.Stop(context.Background()); err != nil {
			errs = append(errs, err)
		}
		if err := mgr.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	var result error
	if len(errs) > 0 {
		result = newError(CodeShutdownFailed, "daemon shutdown cleanup failed", errors.Join(errs...))
	}

	d.mu.Lock()
	d.stopErr = result
	d.started = false
	d.closed = true
	d.stopping = false
	d.srv = nil
	d.mgr = nil
	close(done)
	d.mu.Unlock()
	return result
}

func mapManagerError(err error) error {
	switch {
	case errors.Is(err, lifecycle.ErrAlreadyRunning):
		return newError(CodeAlreadyRunning, "another sandboxd instance owns the state lock", err)
	case errors.Is(err, lifecycle.ErrInvalidIdentity),
		errors.Is(err, lifecycle.ErrSystemIdentityForbidden),
		errors.Is(err, lifecycle.ErrNonCurrentUser):
		return newError(CodeInvalidIdentity, "configured identity must be the current non-system user", err)
	case errors.Is(err, lifecycle.ErrInsecurePermissions):
		return newError(CodeStateInsecure, "state directory permissions are not private", err)
	case errors.Is(err, lifecycle.ErrStateCorrupt):
		return newError(CodeStateUnavailable, "persisted lifecycle state is corrupt", err)
	default:
		return newError(CodeStateUnavailable, "state directory is unavailable", err)
	}
}

func mapManagerStartError(err error) error {
	switch {
	case errors.Is(err, lifecycle.ErrNotInstalled):
		return newError(CodeNotInstalled, "sandboxd is not installed", err)
	case errors.Is(err, lifecycle.ErrConsentRequired), errors.Is(err, lifecycle.ErrConsentInvalid):
		return newError(CodeConsentRequired, "explicit user consent is required", err)
	case errors.Is(err, lifecycle.ErrDrainInProgress):
		return newError(CodeStateDraining, "sandboxd is draining", err)
	default:
		return newError(CodeLifecycleStartFailed, "lifecycle failed to enter the running state", err)
	}
}
