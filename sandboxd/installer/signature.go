package installer

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"
)

type SignatureInfo struct {
	Signed            bool      `json:"signed"`
	Status            string    `json:"status"`
	Publisher         string    `json:"publisher"`
	Thumbprint        string    `json:"thumbprint,omitempty"`
	ChainTrusted      bool      `json:"chain_trusted"`
	NotBefore         time.Time `json:"not_before"`
	NotAfter          time.Time `json:"not_after"`
	Revoked           bool      `json:"revoked"`
	RevocationChecked bool      `json:"revocation_checked"`
	Detail            string    `json:"detail,omitempty"`
}

const (
	// SignatureStatusUnsignedAllowed marks a bundle accepted under the
	// personal-use policy without an Authenticode signature.
	SignatureStatusUnsignedAllowed = "unsigned_allowed"
	// SignatureStatusSignedValid marks a bundle whose signature passed policy.
	SignatureStatusSignedValid = "signed_valid"
)

// SigningPolicy freezes the signature/publisher policy.
//
// RequireSignature=false is the personal-use default: an unsigned bundle is
// allowed after the manifest SHA-256 verification and an explicit user
// confirmation, while a bundle that carries a bad/mismatched signature is
// still rejected fail-closed. RequireSignature=true restores the strict
// fail-closed Authenticode + publisher pin semantics for public distribution.
type SigningPolicy struct {
	RequireSignature       bool
	PinnedPublishers       []string
	PinnedThumbprints      []string
	RequireChainTrust      bool
	RequireRevocationCheck bool
	Now                    func() time.Time
}

func (p SigningPolicy) now() time.Time {
	if p.Now != nil {
		return p.Now()
	}
	return time.Now()
}

// AuthenticodeVerifier abstracts real Windows Authenticode verification so
// tests and dry-runs can inject a fake without invoking WinVerifyTrust.
type AuthenticodeVerifier interface {
	Verify(ctx context.Context, path string) (SignatureInfo, error)
}

// FakeAuthenticodeVerifier is an in-memory verifier for tests/dry-runs.
type FakeAuthenticodeVerifier struct {
	mu      sync.Mutex
	Info    SignatureInfo
	Err     error
	ByPath  map[string]SignatureInfo
	ErrPath map[string]error
	Fn      func(ctx context.Context, path string) (SignatureInfo, error)
	calls   []string
}

func (f *FakeAuthenticodeVerifier) Verify(ctx context.Context, path string) (SignatureInfo, error) {
	f.mu.Lock()
	f.calls = append(f.calls, path)
	fn := f.Fn
	info := f.Info
	err := f.Err
	if f.ByPath != nil {
		if v, ok := f.ByPath[path]; ok {
			info = v
		}
	}
	if f.ErrPath != nil {
		if v, ok := f.ErrPath[path]; ok {
			err = v
		}
	}
	f.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return SignatureInfo{}, err
	}
	if fn != nil {
		return fn(ctx, path)
	}
	if err != nil {
		return SignatureInfo{}, err
	}
	return info, nil
}

// Calls returns the verified paths in call order.
func (f *FakeAuthenticodeVerifier) Calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

// VerifySignature validates a verifier result against the fail-closed policy:
// missing signature, invalid status, untrusted chain, expiry, revocation,
// unknown/unpinned publisher, or thumbprint mismatch all fail closed with a
// structured CodedError.
func VerifySignature(ctx context.Context, verifier AuthenticodeVerifier, path string, policy SigningPolicy) (SignatureInfo, error) {
	if verifier == nil {
		return SignatureInfo{}, coded(ErrNoSignature, "no_signature", path, "verifier not configured", nil)
	}
	info, err := verifier.Verify(ctx, path)
	if err != nil {
		if CodeOf(err) != "" {
			return SignatureInfo{}, err
		}
		return SignatureInfo{}, coded(ErrInvalidSignature, "invalid_signature", path, "verifier error", err)
	}
	if !info.Signed {
		return SignatureInfo{}, coded(ErrNoSignature, "no_signature", path, "file is not signed", nil)
	}
	if !strings.EqualFold(strings.TrimSpace(info.Status), "Valid") {
		reason := "status=" + sanitizeReason(info.Status)
		if info.Detail != "" {
			reason += " detail=" + sanitizeReason(info.Detail)
		}
		return SignatureInfo{}, coded(ErrInvalidSignature, "invalid_signature", path, reason, nil)
	}
	if policy.RequireChainTrust && !info.ChainTrusted {
		return SignatureInfo{}, coded(ErrInvalidSignature, "invalid_signature", path, "certificate chain not trusted", nil)
	}
	if info.Revoked {
		return SignatureInfo{}, coded(ErrInvalidSignature, "invalid_signature", path, "certificate revoked", nil)
	}
	if policy.RequireRevocationCheck && !info.RevocationChecked {
		return SignatureInfo{}, coded(ErrInvalidSignature, "invalid_signature", path, "revocation status not checked", nil)
	}
	now := policy.now()
	if info.NotBefore.IsZero() || info.NotAfter.IsZero() {
		return SignatureInfo{}, coded(ErrInvalidSignature, "invalid_signature", path, "certificate validity window missing", nil)
	}
	if now.Before(info.NotBefore) {
		return SignatureInfo{}, coded(ErrInvalidSignature, "invalid_signature", path, "certificate not yet valid", nil)
	}
	if now.After(info.NotAfter) {
		return SignatureInfo{}, coded(ErrInvalidSignature, "invalid_signature", path, "certificate expired", nil)
	}
	publisher := strings.TrimSpace(info.Publisher)
	if publisher == "" {
		return SignatureInfo{}, coded(ErrPublisherMismatch, "publisher_mismatch", path, "unknown publisher (empty)", nil)
	}
	if len(policy.PinnedPublishers) == 0 {
		return SignatureInfo{}, coded(ErrPublisherMismatch, "publisher_mismatch", path, "publisher pin not configured", nil)
	}
	if !matchesAnyFold(publisher, policy.PinnedPublishers) {
		return SignatureInfo{}, coded(ErrPublisherMismatch, "publisher_mismatch", path, "publisher not pinned", nil)
	}
	if len(policy.PinnedThumbprints) > 0 {
		thumb := strings.TrimSpace(info.Thumbprint)
		if thumb == "" || !matchesAnyFold(thumb, policy.PinnedThumbprints) {
			return SignatureInfo{}, coded(ErrPublisherMismatch, "publisher_mismatch", path, "signer thumbprint not pinned", nil)
		}
	}
	return info, nil
}

func matchesAnyFold(value string, allowed []string) bool {
	v := strings.TrimSpace(value)
	for _, a := range allowed {
		if strings.EqualFold(v, strings.TrimSpace(a)) {
			return true
		}
	}
	return false
}

func sanitizeReason(s string) string {
	s = SanitizeText(s)
	if len(s) > 80 {
		s = s[:80] + "..."
	}
	return s
}

// ValidatePublisherPin verifies that a manifest publisher matches the pinned
// publisher list and the verified signer publisher.
func ValidatePublisherPin(manifestPublisher, signerPublisher string, policy SigningPolicy) error {
	mp := strings.TrimSpace(manifestPublisher)
	sp := strings.TrimSpace(signerPublisher)
	if len(policy.PinnedPublishers) == 0 {
		return coded(ErrPublisherMismatch, "publisher_mismatch", "", "publisher pin not configured", nil)
	}
	if mp == "" || !matchesAnyFold(mp, policy.PinnedPublishers) {
		return coded(ErrPublisherMismatch, "publisher_mismatch", "", "manifest publisher not pinned", nil)
	}
	if !strings.EqualFold(mp, sp) {
		return coded(ErrPublisherMismatch, "publisher_mismatch", "", fmt.Sprintf("manifest publisher %q != signer publisher", sanitizeReason(mp)), nil)
	}
	return nil
}
