package controlpipe

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/chenys101/pieqi/sandboxd/contract"
)

// Server is the control-plane server.
type Server struct {
	cfg Config

	ln platformListener

	stopOnce sync.Once
	started  atomic.Bool
	stopped  atomic.Bool
	wg       sync.WaitGroup

	connMu sync.Mutex
	conns  map[uint64]platformConn
	nextID uint64

	leaseMu    sync.Mutex
	leaseState contract.AppliedLeasePlanState

	stopCtx    context.Context
	stopCancel context.CancelFunc
}

// NewServer validates and normalizes config, returning a non-started server.
func NewServer(cfg Config) (*Server, error) {
	if err := ValidatePipeName(cfg.PipeName); err != nil {
		return nil, err
	}
	if cfg.MaxConnections == 0 {
		cfg.MaxConnections = DefaultMaxConnections
	}
	if cfg.MaxConnections < 1 || cfg.MaxConnections > 64 {
		return nil, fmt.Errorf("controlpipe: MaxConnections %d out of range 1..64", cfg.MaxConnections)
	}
	if cfg.MaxFrameBytes == 0 {
		cfg.MaxFrameBytes = DefaultMaxFrameBytes
	}
	if cfg.MaxFrameBytes < 64 || cfg.MaxFrameBytes > contract.MaxFrameBytes {
		return nil, fmt.Errorf("controlpipe: MaxFrameBytes %d out of range 64..%d", cfg.MaxFrameBytes, contract.MaxFrameBytes)
	}
	if cfg.HandshakeTimeout <= 0 {
		cfg.HandshakeTimeout = DefaultHandshakeTimeout
	}
	if cfg.ReadTimeout <= 0 {
		cfg.ReadTimeout = DefaultReadTimeout
	}
	if cfg.WriteTimeout <= 0 {
		cfg.WriteTimeout = DefaultWriteTimeout
	}
	if cfg.MaxRequestIDs == 0 {
		cfg.MaxRequestIDs = DefaultMaxRequestIDs
	}
	if cfg.MaxRequestIDs < 1 {
		return nil, errors.New("controlpipe: MaxRequestIDs must be >= 1")
	}
	if cfg.SelfTestTimeout < 0 {
		return nil, errors.New("controlpipe: SelfTestTimeout must be >= 0")
	}
	if cfg.SelfTestTimeout == 0 {
		cfg.SelfTestTimeout = DefaultSelfTestTimeout
	}
	if cfg.ServerProfile.Versions.Min == 0 && cfg.ServerProfile.Versions.Max == 0 {
		cfg.ServerProfile.Versions = contract.VersionRange{Min: contract.ContractVersion, Max: contract.ContractVersion}
	}
	if cfg.ServerProfile.Backend == "" {
		cfg.ServerProfile.Backend = "controlpipe-prototype"
	}

	ident, err := platformServerIdentity()
	if err != nil {
		ident = PeerIdentity{}
	}
	if strings.TrimSpace(cfg.Security.UserSID) == "" {
		cfg.Security.UserSID = ident.UserSID
	}
	if strings.TrimSpace(cfg.Security.UserSID) == "" {
		return nil, errors.New("controlpipe: Security.UserSID is required on this platform")
	}
	if len(cfg.Security.SandboxAccounts) > 0 {
		resolved, err := resolveSandboxAccounts(cfg.Security.SandboxAccounts)
		if err != nil {
			return nil, err
		}
		cfg.Security.SandboxSIDs = append(append([]string(nil), cfg.Security.SandboxSIDs...), resolved...)
	}
	seen := make(map[string]struct{}, len(cfg.Security.SandboxSIDs))
	dedup := make([]string, 0, len(cfg.Security.SandboxSIDs))
	for _, s := range cfg.Security.SandboxSIDs {
		s = strings.TrimSpace(s)
		up := strings.ToUpper(s)
		if _, ok := seen[up]; ok {
			continue
		}
		seen[up] = struct{}{}
		dedup = append(dedup, s)
	}
	cfg.Security.SandboxSIDs = dedup
	if err := ValidateSecurityConfig(cfg.Security); err != nil {
		return nil, err
	}

	pol := cfg.PeerPolicy
	if strings.TrimSpace(pol.ExpectedUserSID) == "" {
		pol.ExpectedUserSID = cfg.Security.UserSID
	}
	if len(pol.SandboxSIDs) == 0 {
		pol.SandboxSIDs = append([]string(nil), cfg.Security.SandboxSIDs...)
	}
	if pol.MinIntegrityRID == 0 {
		pol.MinIntegrityRID = DefaultMinIntegrityRID
	}
	if ident.UserSID != "" {
		pol.ServerElevated = ident.Elevated
		pol.ServerIntegrityRID = ident.IntegrityRID
	}
	cfg.PeerPolicy = pol
	if cfg.PeerInspector == nil {
		cfg.PeerInspector = platformInspectPeer
	}

	stopCtx, stopCancel := context.WithCancel(context.Background())
	return &Server{
		cfg:        cfg,
		conns:      make(map[uint64]platformConn),
		stopCtx:    stopCtx,
		stopCancel: stopCancel,
	}, nil
}

// PipeName returns the server pipe name.
func (s *Server) PipeName() string { return s.cfg.PipeName }

// AppliedRevision returns the server-owned applied LeasePlan revision (single
// truth; retained across connections).
func (s *Server) AppliedRevision() uint64 {
	s.leaseMu.Lock()
	defer s.leaseMu.Unlock()
	return s.leaseState.Revision
}

// ActiveConnections returns the number of active connections.
func (s *Server) ActiveConnections() int {
	s.connMu.Lock()
	defer s.connMu.Unlock()
	return len(s.conns)
}

// Start creates the platform named-pipe listener and begins accepting.
func (s *Server) Start() error {
	if s.stopped.Load() {
		return errors.New("controlpipe: server already stopped")
	}
	if !s.started.CompareAndSwap(false, true) {
		return errors.New("controlpipe: server already started")
	}
	ln, err := newPlatformListener(s.cfg)
	if err != nil {
		s.started.Store(false)
		return err
	}
	s.ln = ln
	s.wg.Add(1)
	go s.acceptLoop()
	return nil
}

// Stop gracefully closes the listener and all active connections, then waits
// for session goroutines to finish cleanup.
func (s *Server) Stop() error {
	s.stopOnce.Do(func() {
		s.stopped.Store(true)
		if s.stopCancel != nil {
			s.stopCancel()
		}
		if s.ln != nil {
			_ = s.ln.Close()
		}
		s.connMu.Lock()
		for _, c := range s.conns {
			c.close()
		}
		s.connMu.Unlock()
	})
	s.wg.Wait()
	if s.ln != nil {
		return s.ln.Cleanup()
	}
	return nil
}

func (s *Server) acceptLoop() {
	defer s.wg.Done()
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			if s.stopped.Load() || errors.Is(err, errListenerClosed) {
				return
			}
			time.Sleep(10 * time.Millisecond)
			continue
		}
		if s.stopped.Load() {
			conn.close()
			return
		}
		s.connMu.Lock()
		over := len(s.conns) >= s.cfg.MaxConnections
		s.connMu.Unlock()
		if over {
			_ = writeBestEffortError(conn.stream, s.cfg.WriteTimeout,
				contract.KindHelloResult, "server",
				contract.NewError(CodeTooManyConnections, "too many concurrent control connections"))
			conn.close()
			continue
		}
		// Peer token validation: reject silently (do not leak policy details).
		id, err := s.cfg.PeerInspector(conn.clientPID)
		if err == nil {
			id.PID = conn.clientPID
			if werr := ValidatePeer(id, s.cfg.PeerPolicy); werr != nil {
				err = werr
			}
		}
		if err != nil {
			conn.close()
			continue
		}
		s.connMu.Lock()
		if s.stopped.Load() || len(s.conns) >= s.cfg.MaxConnections {
			s.connMu.Unlock()
			conn.close()
			continue
		}
		s.nextID++
		idNum := s.nextID
		s.conns[idNum] = conn
		s.connMu.Unlock()

		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			defer func() {
				conn.close()
				s.connMu.Lock()
				delete(s.conns, idNum)
				s.connMu.Unlock()
			}()
			s.serveSession(conn)
		}()
	}
}
