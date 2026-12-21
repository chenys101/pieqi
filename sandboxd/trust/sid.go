package trust

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"
)

// Structured sandbox SID failure reason codes (stable, sanitized).
const (
	CodeSIDNotConfigured       = "sid_not_configured"
	CodeSIDDiscoveryFailed     = "sid_discovery_failed"
	CodeSandboxAccountNotFound = "sandbox_account_not_found"
	CodeSIDInvalid             = "sid_invalid"
	CodeSIDBroadRejected       = "sid_broad_rejected"
	CodeStatusSIDConflict      = "status_sid_conflict"
	CodeTokenSIDMismatch       = "token_sid_mismatch"
)

// SIDError carries a stable reason code and a sanitized human-readable reason.
// It never embeds SID plaintext.
type SIDError struct {
	Code   string
	Reason string
}

func (e *SIDError) Error() string {
	if e == nil {
		return "sandbox sid validation failed"
	}
	if e.Reason == "" {
		return e.Code
	}
	return e.Code + ": " + e.Reason
}

// SIDErrorCode returns the structured SID failure code, or "" for non-SID
// errors.
func SIDErrorCode(err error) string {
	var se *SIDError
	if errors.As(err, &se) && se != nil {
		return se.Code
	}
	return ""
}

// broadOrSystemSIDs lists well-known broad/system principals that must never be
// accepted as a sandbox principal (or as a sandboxd user identity).
var broadOrSystemSIDs = map[string]string{
	"S-1-5-18":     "SYSTEM",
	"S-1-5-32-544": "Administrators",
	"S-1-1-0":      "Everyone",
	"S-1-5-1":      "Dialup/Everyone legacy",
	"S-1-5-32-545": "Users",
	"S-1-5-11":     "Authenticated Users",
	"S-1-5-32-546": "Guests",
	"S-1-5-7":      "Anonymous Logon",
	"S-1-5-19":     "Local Service",
	"S-1-5-20":     "Network Service",
	"S-1-5-4":      "Interactive",
	"S-1-5-6":      "Service",
	"S-1-5-2":      "Network",
	"S-1-5-3":      "Batch",
	"S-1-5-32-548": "Account Operators",
	"S-1-5-32-549": "Server Operators",
	"S-1-5-32-550": "Print Operators",
	"S-1-5-32-551": "Backup Operators",
	"S-1-5-32-552": "Replicators",
	"S-1-5-32-554": "Pre-Windows 2000 Compatible Access",
	"S-1-5-32-555": "Remote Desktop Users",
}

// IsBroadSID reports whether sid is a broad or system principal that must be
// rejected as a sandbox identity.
func IsBroadSID(sid string) bool {
	_, ok := broadOrSystemSIDs[strings.ToUpper(strings.TrimSpace(sid))]
	return ok
}

// ValidateSIDFormat lexically validates a Windows string SID
// (S-1-<authority>(-<subauthority>)*). Errors never include the SID plaintext.
func ValidateSIDFormat(sid string) error {
	s := strings.TrimSpace(sid)
	if s == "" {
		return &SIDError{Code: CodeSIDInvalid, Reason: "SID is empty"}
	}
	if len(s) > 256 {
		return &SIDError{Code: CodeSIDInvalid, Reason: "SID is too long"}
	}
	parts := strings.Split(s, "-")
	if len(parts) < 4 {
		return &SIDError{Code: CodeSIDInvalid, Reason: "SID has too few components"}
	}
	if parts[0] != "S" && parts[0] != "s" {
		return &SIDError{Code: CodeSIDInvalid, Reason: "SID must start with S-1-"}
	}
	if parts[1] != "1" {
		return &SIDError{Code: CodeSIDInvalid, Reason: "SID revision must be 1"}
	}
	for i := 2; i < len(parts); i++ {
		if parts[i] == "" {
			return &SIDError{Code: CodeSIDInvalid, Reason: "SID has an empty component"}
		}
		for _, c := range parts[i] {
			if c < '0' || c > '9' {
				return &SIDError{Code: CodeSIDInvalid, Reason: "SID component is not numeric"}
			}
		}
		maxBits := 32
		if i == 2 {
			maxBits = 48
		}
		if _, err := strconv.ParseUint(parts[i], 10, maxBits); err != nil {
			return &SIDError{Code: CodeSIDInvalid, Reason: "SID component is out of range"}
		}
	}
	return nil
}

// ValidateSandboxSID validates both lexical SID format and rejects broad or
// system principals (SYSTEM, Administrators, Everyone, Users, Authenticated
// Users, Guests, etc.). It is the single shared rule for the main process and
// sandboxd. Errors never include the SID plaintext.
func ValidateSandboxSID(sid string) error {
	s := strings.TrimSpace(sid)
	if err := ValidateSIDFormat(s); err != nil {
		return err
	}
	if _, bad := broadOrSystemSIDs[strings.ToUpper(s)]; bad {
		return &SIDError{Code: CodeSIDBroadRejected, Reason: "broad or system principal is not allowed"}
	}
	return nil
}

// ResolveStatusSID resolves the sandbox principal SID from parsed `srt-win
// status` fields. `marker_user_sid` and `user.user.sid` are both accepted, but
// when both are present they must agree; a conflict fails closed.
func ResolveStatusSID(markerUserSID string, accountExists bool, accountSID string) (string, error) {
	if !accountExists {
		return "", &SIDError{Code: CodeSandboxAccountNotFound, Reason: "srt-win sandbox account is not provisioned"}
	}
	marker := strings.TrimSpace(markerUserSID)
	acct := strings.TrimSpace(accountSID)
	if marker != "" && acct != "" && !strings.EqualFold(marker, acct) {
		return "", &SIDError{Code: CodeStatusSIDConflict, Reason: "srt-win status SID fields conflict"}
	}
	sid := marker
	if sid == "" {
		sid = acct
	}
	if sid == "" {
		return "", &SIDError{Code: CodeSIDNotConfigured, Reason: "srt-win status has no sandbox SID"}
	}
	if err := ValidateSandboxSID(sid); err != nil {
		return "", err
	}
	return sid, nil
}

type statusSIDJSON struct {
	User struct {
		MarkerUserSID string `json:"marker_user_sid"`
		User          struct {
			Exists bool   `json:"exists"`
			SID    string `json:"sid"`
		} `json:"user"`
	} `json:"user"`
}

// ParseStatusSIDJSON parses `srt-win status` JSON output and resolves the
// sandbox principal SID with the shared conflict rule. Errors never include
// SID or path plaintext.
func ParseStatusSIDJSON(out []byte) (string, error) {
	var st statusSIDJSON
	if err := json.Unmarshal(out, &st); err != nil {
		return "", &SIDError{Code: CodeSIDDiscoveryFailed, Reason: "srt-win status output is not valid JSON"}
	}
	return ResolveStatusSID(st.User.MarkerUserSID, st.User.User.Exists, st.User.User.SID)
}
