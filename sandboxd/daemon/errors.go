package daemon

import (
	"errors"
	"fmt"
)

// Stable structured error codes for the foreground daemon host.
const (
	CodeInvalidConfig        = "invalid_config"
	CodeAlreadyRunning       = "already_running"
	CodeConsentRequired      = "consent_required"
	CodeNotInstalled         = "not_installed"
	CodeStateDraining        = "state_draining"
	CodeStateInsecure        = "state_insecure_permissions"
	CodeStateUnavailable     = "state_unavailable"
	CodeInvalidIdentity      = "invalid_identity"
	CodeLifecycleStartFailed = "lifecycle_start_failed"
	CodePipeConfigInvalid    = "pipe_config_invalid"
	CodePipeStartFailed      = "pipe_start_failed"
	CodeDoctorConfigInvalid  = "doctor_config_invalid"
	CodeShutdownFailed       = "shutdown_failed"
	CodeAlreadyStarted       = "already_started"
)

// Error is a structured, sanitized daemon error. Its message never includes
// state directory paths, pipe security details or credential values; the
// underlying cause is only reachable through errors.Is/As unwrapping.
type Error struct {
	Code    string
	Message string
	cause   error
}

// Error implements error without exposing the wrapped cause text.
func (e *Error) Error() string {
	if e == nil {
		return "<nil>"
	}
	if e.Message == "" {
		return "daemon: " + e.Code
	}
	return fmt.Sprintf("daemon: %s: %s", e.Code, e.Message)
}

// Unwrap returns the wrapped cause for errors.Is/errors.As classification.
func (e *Error) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.cause
}

func newError(code, message string, cause error) *Error {
	return &Error{Code: code, Message: message, cause: cause}
}

// CodeOf returns the structured daemon error code, or "" if err is not a
// *daemon.Error.
func CodeOf(err error) string {
	var de *Error
	if errors.As(err, &de) && de != nil {
		return de.Code
	}
	return ""
}
