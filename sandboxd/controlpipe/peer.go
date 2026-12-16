package controlpipe

import (
	"fmt"
	"strings"

	"github.com/chenys101/pieqi/sandboxd/contract"
)

// PeerIdentity summarizes a peer process token for pure validation and tests.
type PeerIdentity struct {
	PID            uint32
	UserSID        string
	GroupSIDs      []string
	RestrictedSIDs []string
	IntegrityRID   uint32
	Elevated       bool
	Admin          bool
}

// PeerPolicy is the peer-token validation policy.
type PeerPolicy struct {
	ExpectedUserSID      string
	SandboxSIDs          []string
	MinIntegrityRID      uint32
	RejectElevated       bool
	RejectAdmin          bool
	AllowHigherPrivilege bool
	ServerElevated       bool
	ServerIntegrityRID   uint32
}

// DefaultMinIntegrityRID is Windows SECURITY_MANDATORY_MEDIUM_RID.
const DefaultMinIntegrityRID uint32 = 0x2000

// ValidatePeer validates a peer token summary without calling Windows APIs.
// Rules: same current user; not a sandbox SID (user/groups/restricted SIDs);
// integrity >= Medium; by default reject peers more privileged than the server
// (elevated or higher integrity); optional policy can reject elevated/admin.
func ValidatePeer(id PeerIdentity, p PeerPolicy) *contract.WireError {
	expected := strings.TrimSpace(p.ExpectedUserSID)
	if expected == "" {
		return contract.NewError(contract.CodeIdentityMismatch, "server expected user SID is not configured")
	}
	if strings.TrimSpace(id.UserSID) == "" {
		return contract.NewError(contract.CodeIdentityMismatch, "peer user SID is unavailable")
	}
	if !strings.EqualFold(strings.TrimSpace(id.UserSID), expected) {
		return contract.NewError(contract.CodeIdentityMismatch,
			fmt.Sprintf("peer user SID %s != expected current user %s", id.UserSID, expected))
	}
	sandbox := make(map[string]struct{}, len(p.SandboxSIDs))
	for _, s := range p.SandboxSIDs {
		s = strings.ToUpper(strings.TrimSpace(s))
		if s != "" {
			sandbox[s] = struct{}{}
		}
	}
	if _, ok := sandbox[strings.ToUpper(strings.TrimSpace(id.UserSID))]; ok {
		return contract.NewError(contract.CodeIdentityMismatch, "peer runs as sandbox principal")
	}
	for _, s := range id.GroupSIDs {
		if _, ok := sandbox[strings.ToUpper(strings.TrimSpace(s))]; ok {
			return contract.NewError(contract.CodeIdentityMismatch, "peer token contains sandbox group SID")
		}
	}
	for _, s := range id.RestrictedSIDs {
		if _, ok := sandbox[strings.ToUpper(strings.TrimSpace(s))]; ok {
			return contract.NewError(contract.CodeIdentityMismatch, "peer token restricted SIDs contain sandbox SID")
		}
	}
	minRID := p.MinIntegrityRID
	if minRID == 0 {
		minRID = DefaultMinIntegrityRID
	}
	if id.IntegrityRID < minRID {
		return contract.NewError(contract.CodeIdentityMismatch,
			fmt.Sprintf("peer integrity RID 0x%x is below minimum 0x%x", id.IntegrityRID, minRID))
	}
	if p.RejectElevated && id.Elevated {
		return contract.NewError(contract.CodeIdentityMismatch, "elevated peer rejected by policy")
	}
	if p.RejectAdmin && id.Admin {
		return contract.NewError(contract.CodeIdentityMismatch, "administrator peer rejected by policy")
	}
	if !p.AllowHigherPrivilege {
		if id.Elevated && !p.ServerElevated {
			return contract.NewError(contract.CodeIdentityMismatch, "elevated peer has higher privilege than non-elevated server")
		}
		if p.ServerIntegrityRID > 0 && id.IntegrityRID > p.ServerIntegrityRID {
			return contract.NewError(contract.CodeIdentityMismatch,
				fmt.Sprintf("peer integrity RID 0x%x exceeds server integrity RID 0x%x", id.IntegrityRID, p.ServerIntegrityRID))
		}
	}
	return nil
}
