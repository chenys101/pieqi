package installer

import (
	"errors"
	"fmt"

	"github.com/chenys101/pieqi/sandboxd/lifecycle"
)

// Sentinel errors. All verification/planning failures are fail-closed and
// callers should use errors.Is. Signature/hash failures are structured with a
// stable Code and optional Path/Reason via CodedError.
var (
	ErrNoSignature                   = errors.New("installer: no signature")
	ErrInvalidSignature              = errors.New("installer: invalid signature")
	ErrPublisherMismatch             = errors.New("installer: publisher mismatch")
	ErrHashMismatch                  = errors.New("installer: hash mismatch")
	ErrBundleInvalid                 = errors.New("installer: invalid bundle")
	ErrAuthenticodeUnavailable       = errors.New("installer: real Authenticode verifier unavailable")
	ErrElevationRequired             = errors.New("installer: elevation required (one-time UAC)")
	ErrUserConfirmationRequired      = errors.New("installer: explicit user confirmation required")
	ErrUnsignedConfirmationRequired  = errors.New("installer: explicit user confirmation required for unsigned bundle")
	ErrExplicitAuthorizationRequired = errors.New("installer: explicit user authorization required")
	ErrStateCorrupt                  = errors.New("installer: persisted installer state corrupt")
	ErrStateInconsistent             = errors.New("installer: installer state inconsistent with lifecycle state")
	ErrAlreadyInstalled              = errors.New("installer: sandboxd is already installed")
	ErrNotInstalled                  = errors.New("installer: sandboxd is not installed")
	ErrRollbackPayloadInvalid        = errors.New("installer: previous payload is missing or corrupt")
	ErrRepairSourceRequired          = errors.New("installer: repair requires a verified bundle to restore missing payload")
	ErrSystemMutationDisabled        = errors.New("installer: real system mutation is disabled in M5-3 prep")
	ErrReaperNotConfigured           = errors.New("installer: reaper OS adapter not configured")
)

// Version/lifecycle errors are aliased to the single lifecycle source of truth.
var (
	ErrDowngradeNotAllowed  = lifecycle.ErrDowngradeNotAllowed
	ErrVersionIncompatible  = lifecycle.ErrVersionIncompatible
	ErrContractIncompatible = lifecycle.ErrContractIncompatible
	ErrVersionInvalid       = lifecycle.ErrVersionInvalid
	ErrDrainTimeout         = lifecycle.ErrDrainTimeout
	ErrConsentRequired      = lifecycle.ErrConsentRequired
	ErrRepairNotAllowed     = lifecycle.ErrRepairNotAllowed
	ErrNoRollbackTarget     = lifecycle.ErrNoRollbackTarget
)

// CodedError is a structured fail-closed error with stable code/path/reason.
type CodedError struct {
	Kind   error
	Code   string
	Path   string
	Reason string
	Cause  error
}

func (e *CodedError) Error() string {
	msg := e.Code
	if e.Path != "" {
		msg += ": " + e.Path
	}
	if e.Reason != "" {
		msg += " (" + e.Reason + ")"
	}
	if e.Cause != nil {
		msg += ": " + e.Cause.Error()
	}
	if e.Kind != nil {
		return fmt.Sprintf("%s: %s", e.Kind.Error(), msg)
	}
	return msg
}

func (e *CodedError) Unwrap() []error {
	var errs []error
	if e.Kind != nil {
		errs = append(errs, e.Kind)
	}
	if e.Cause != nil {
		errs = append(errs, e.Cause)
	}
	return errs
}

func coded(kind error, code, path, reason string, cause error) error {
	return &CodedError{Kind: kind, Code: code, Path: path, Reason: reason, Cause: cause}
}

// CodeOf extracts the stable structured error code from err, if any.
func CodeOf(err error) string {
	var ce *CodedError
	if errors.As(err, &ce) {
		return ce.Code
	}
	return ""
}
