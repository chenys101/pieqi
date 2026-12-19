package controlpipe

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/chenys101/pieqi/sandboxd/contract"
)

// SecurityConfig holds DACL/peer-validation security inputs. Empty UserSID
// defaults to the current process token user SID on Windows. At least one
// SandboxSIDs/SandboxAccounts entry is required (explicit deny, no hard-coded
// machine SID).
type SecurityConfig struct {
	UserSID         string
	SandboxSIDs     []string
	SandboxAccounts []string
}

// Config is the control-plane server configuration.
type Config struct {
	PipeName string
	Security SecurityConfig

	ServerProfile  contract.ServerProfile
	ForbiddenPaths []string

	MaxConnections   int
	MaxFrameBytes    int
	HandshakeTimeout time.Duration
	ReadTimeout      time.Duration
	WriteTimeout     time.Duration
	MaxRequestIDs    int

	PeerPolicy PeerPolicy
	// PeerInspector overrides peer token inspection (tests inject fake identities).
	PeerInspector func(pid uint32) (PeerIdentity, error)

	// SelfTestProvider injects the server-side selftest/doctor implementation.
	// Nil is fail-closed: selftest returns selftest_unavailable.
	SelfTestProvider SelfTestProvider
	// SelfTestTimeout bounds a selftest invocation (server default/max; a
	// non-zero request timeout_ms may shorten it but never extend it).
	SelfTestTimeout time.Duration
}

// InfoRequest/InfoResult are the minimal info query payloads (contract has no
// concrete struct for info).
type InfoRequest struct {
	RequestID string `json:"request_id,omitempty"`
}

type InfoResult struct {
	RequestID       string                 `json:"request_id"`
	OK              bool                   `json:"ok"`
	Version         string                 `json:"version,omitempty"`
	ContractVersion int                    `json:"contract_version"`
	Backend         string                 `json:"backend,omitempty"`
	Profile         contract.ServerProfile `json:"profile"`
	Error           *contract.WireError    `json:"error,omitempty"`
}

// OperationResult is the uniform error payload for unsupported operations.
type OperationResult struct {
	RequestID string              `json:"request_id"`
	OK        bool                `json:"ok"`
	Error     *contract.WireError `json:"error,omitempty"`
}

// ValidateSIDString lexically validates a SID string (S-1-<authority>[-<sub>...]).
func ValidateSIDString(sid string) error {
	s := strings.TrimSpace(sid)
	if s == "" {
		return errors.New("empty SID")
	}
	if !strings.HasPrefix(strings.ToUpper(s), "S-1-") {
		return fmt.Errorf("invalid SID %q: must start with S-1-", sid)
	}
	parts := strings.Split(s, "-")
	if len(parts) < 4 {
		return fmt.Errorf("invalid SID %q: too few parts", sid)
	}
	for _, part := range parts[2:] {
		if part == "" {
			return fmt.Errorf("invalid SID %q: empty component", sid)
		}
		for _, r := range part {
			if r < '0' || r > '9' {
				return fmt.Errorf("invalid SID %q: non-numeric component %q", sid, part)
			}
		}
	}
	return nil
}

// ValidateSecurityConfig validates that at least one sandbox SID exists, is a
// valid SID, and is not the current user/SYSTEM/Administrators/Everyone/Users/
// Anonymous/Authenticated Users.
func ValidateSecurityConfig(cfg SecurityConfig) error {
	user := strings.TrimSpace(cfg.UserSID)
	if user == "" {
		return errors.New("controlpipe: SecurityConfig.UserSID is required")
	}
	if err := ValidateSIDString(user); err != nil {
		return fmt.Errorf("controlpipe: invalid UserSID: %w", err)
	}
	if len(cfg.SandboxSIDs) == 0 {
		return errors.New("controlpipe: at least one sandbox SID is required (explicit deny ACE)")
	}
	forbidden := map[string]string{
		strings.ToUpper(user): "current user",
		SIDSystem:             "SYSTEM",
		SIDAdministrators:     "Administrators",
		SIDEveryone:           "Everyone",
		SIDUsers:              "Users",
		SIDAnonymous:          "Anonymous",
		SIDAuthUsers:          "Authenticated Users",
	}
	for _, raw := range cfg.SandboxSIDs {
		s := strings.TrimSpace(raw)
		if err := ValidateSIDString(s); err != nil {
			return fmt.Errorf("controlpipe: invalid sandbox SID: %w", err)
		}
		if why, bad := forbidden[strings.ToUpper(s)]; bad {
			return fmt.Errorf("controlpipe: sandbox SID %s must not be %s", s, why)
		}
	}
	return nil
}

// ValidatePipeName validates a local named pipe name: \.\pipe\ prefix, no
// extra slash/control chars, length limit.
func ValidatePipeName(name string) error {
	if len(name) == 0 || len(name) > PipeNameMaxLen {
		return fmt.Errorf("controlpipe: invalid pipe name length %d", len(name))
	}
	if !strings.HasPrefix(name, PipePrefix) {
		return fmt.Errorf("controlpipe: pipe name %q must start with %q", name, PipePrefix)
	}
	suffix := strings.TrimPrefix(name, PipePrefix)
	if suffix == "" {
		return errors.New("controlpipe: pipe name suffix is empty")
	}
	for _, r := range suffix {
		if r == '\\' || r == '/' || r < 0x20 || r == 0x7f {
			return fmt.Errorf("controlpipe: pipe name contains invalid character %q", r)
		}
	}
	return nil
}

// PipeNameFor builds a deterministic local pipe name from session, user SID
// digest, and caller/random nonce to avoid cross-user/session collisions and
// global guessability.
func PipeNameFor(userSID string, sessionID uint32, nonce string) (string, error) {
	if err := ValidateSIDString(userSID); err != nil {
		return "", fmt.Errorf("controlpipe: pipe name user SID: %w", err)
	}
	n := strings.TrimSpace(nonce)
	if len(n) < 16 || len(n) > 64 {
		return "", errors.New("controlpipe: pipe name nonce must be 16..64 characters")
	}
	for _, r := range n {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
			return "", fmt.Errorf("controlpipe: pipe name nonce contains invalid character %q", r)
		}
	}
	sum := sha256.Sum256([]byte(strings.ToUpper(strings.TrimSpace(userSID)) + "|" + fmt.Sprintf("%d", sessionID)))
	name := fmt.Sprintf("%s%d-%s-%s", PipeNamePrefix, sessionID, hex.EncodeToString(sum[:8]), n)
	if err := ValidatePipeName(name); err != nil {
		return "", err
	}
	return name, nil
}

// GeneratePipeName generates a local pipe name with a 128-bit random nonce.
func GeneratePipeName(userSID string, sessionID uint32) (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("controlpipe: generate pipe nonce: %w", err)
	}
	return PipeNameFor(userSID, sessionID, hex.EncodeToString(b[:]))
}

// GenerateDefaultPipeName generates a unique local pipe name for the current
// user and current Windows session ID (per-user/session isolation).
func GenerateDefaultPipeName(userSID string) (string, error) {
	sid, err := platformCurrentSessionID()
	if err != nil {
		return "", fmt.Errorf("controlpipe: current session id: %w", err)
	}
	return GeneratePipeName(userSID, sid)
}
