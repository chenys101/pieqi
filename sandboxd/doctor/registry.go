package doctor

import (
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/chenys101/pieqi/sandboxd/contract"
)

var (
	// ErrInvalidSpec reports a probe spec rejected at registration time.
	ErrInvalidSpec = errors.New("doctor: invalid probe spec")
	// ErrDuplicateProbe reports duplicate probe names in one registry.
	ErrDuplicateProbe = errors.New("doctor: duplicate probe name")
)

// ValidateProbeSpec validates static probe metadata and rejects fake evidence
// sources (windows_wfp_audit, authoritative OS source on ACL deny probes, etc).
func ValidateProbeSpec(spec ProbeSpec) error {
	spec.Name = strings.TrimSpace(spec.Name)
	if spec.Name == "" {
		return fmt.Errorf("%w: name is required", ErrInvalidSpec)
	}
	if len(spec.Name) > 128 {
		return fmt.Errorf("%w: name too long", ErrInvalidSpec)
	}
	for _, r := range spec.Name {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '_' || r == '-') {
			return fmt.Errorf("%w: invalid character %q in name", ErrInvalidSpec, r)
		}
	}
	switch spec.Kind {
	case KindPositive, KindNegative, KindACLDeny:
	default:
		return fmt.Errorf("%w: invalid kind %q", ErrInvalidSpec, spec.Kind)
	}
	if spec.Timeout < 0 {
		return fmt.Errorf("%w: negative timeout", ErrInvalidSpec)
	}
	if spec.Capability != "" && !contract.IsKnownFeatureFlag(spec.Capability) {
		return fmt.Errorf("%w: unknown capability %q", ErrInvalidSpec, spec.Capability)
	}
	if spec.DenialSource != "" {
		if werr := contract.ValidateDenialSource(spec.DenialSource); werr != nil {
			return fmt.Errorf("%w: %s", ErrInvalidSpec, werr.Message)
		}
	}
	if spec.BestEffort && spec.DenialSource != contract.DenialSourceToolBestEffort {
		return fmt.Errorf("%w: best_effort probe must declare denial_source=tool_best_effort", ErrInvalidSpec)
	}
	if spec.Kind == KindACLDeny && spec.DenialSource.IsAuthoritativeOS() {
		return fmt.Errorf("%w: acl_denial probe must not claim authoritative OS source %q", ErrInvalidSpec, spec.DenialSource)
	}
	return nil
}

// Registry holds unique probes in registration order.
type Registry struct {
	mu     sync.RWMutex
	probes map[string]Probe
	order  []string
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry {
	return &Registry{probes: make(map[string]Probe)}
}

// Register validates and adds a probe.
func (r *Registry) Register(p Probe) error {
	if p == nil {
		return fmt.Errorf("%w: nil probe", ErrInvalidSpec)
	}
	spec := p.Spec()
	spec.Name = strings.TrimSpace(spec.Name)
	if err := ValidateProbeSpec(spec); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.probes == nil {
		r.probes = make(map[string]Probe)
	}
	if _, dup := r.probes[spec.Name]; dup {
		return fmt.Errorf("%w: %s", ErrDuplicateProbe, spec.Name)
	}
	r.probes[spec.Name] = p
	r.order = append(r.order, spec.Name)
	return nil
}

// MustRegister registers probes and panics on error (test/helper convenience).
func (r *Registry) MustRegister(probes ...Probe) *Registry {
	for _, p := range probes {
		if err := r.Register(p); err != nil {
			panic(err)
		}
	}
	return r
}

// List returns a copy of registered probes in deterministic order.
func (r *Registry) List() []Probe {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Probe, 0, len(r.order))
	for _, name := range r.order {
		if p, ok := r.probes[name]; ok {
			out = append(out, p)
		}
	}
	return out
}

// Names returns registered probe names in deterministic order.
func (r *Registry) Names() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return append([]string(nil), r.order...)
}

// Has reports whether a probe with name is registered.
func (r *Registry) Has(name string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	_, ok := r.probes[strings.TrimSpace(name)]
	return ok
}

// Len returns the number of registered probes.
func (r *Registry) Len() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.order)
}
