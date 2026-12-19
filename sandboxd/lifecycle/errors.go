package lifecycle

import "errors"

// 生命周期错误（调用方用 errors.Is 判定；均 fail-closed）。
var (
	ErrIllegalTransition       = errors.New("lifecycle: illegal transition")
	ErrNotInstalled            = errors.New("lifecycle: sandboxd is not installed")
	ErrAlreadyInstalled        = errors.New("lifecycle: sandboxd already installed")
	ErrConsentRequired         = errors.New("lifecycle: explicit user consent required")
	ErrConsentInvalid          = errors.New("lifecycle: consent record invalid")
	ErrInvalidIdentity         = errors.New("lifecycle: invalid user identity")
	ErrSystemIdentityForbidden = errors.New("lifecycle: service/system account forbidden")
	ErrNonCurrentUser          = errors.New("lifecycle: identity is not the current user")
	ErrAlreadyRunning          = errors.New("lifecycle: another lifecycle instance holds the lock")
	ErrLockNotOwned            = errors.New("lifecycle: lock token mismatch")
	ErrDrainTimeout            = errors.New("lifecycle: drain timed out")
	ErrDrainInProgress         = errors.New("lifecycle: another drain/transition is in progress")
	ErrVersionInvalid          = errors.New("lifecycle: invalid version")
	ErrVersionIncompatible     = errors.New("lifecycle: incompatible version")
	ErrContractIncompatible    = errors.New("lifecycle: contract version incompatible")
	ErrDowngradeNotAllowed     = errors.New("lifecycle: downgrade requires explicit rollback")
	ErrNoRollbackTarget        = errors.New("lifecycle: no previous version recorded")
	ErrStateCorrupt            = errors.New("lifecycle: persisted state corrupt")
	ErrInsecurePermissions     = errors.New("lifecycle: state file permissions are not private")
	ErrSystemMutationDisabled  = errors.New("lifecycle: real system mutation is disabled in M5-2a")
	ErrInvalidAutostartSpec    = errors.New("lifecycle: invalid autostart spec")
	ErrApplyRequiresInstaller  = errors.New("lifecycle: autostart apply requires explicit M5-3 installer/UAC allowance")
	ErrRepairNotAllowed        = errors.New("lifecycle: repair not allowed in current state")
)
