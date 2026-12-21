//go:build !windows

package sandbox

import "errors"

var errSetupUnsupported = errors.New("sandbox setup is only supported on Windows")

type unsupportedElevationChecker struct{}

func (unsupportedElevationChecker) IsElevated() (bool, error) { return false, errSetupUnsupported }

type unsupportedACLController struct{}

func (unsupportedACLController) Inspect(string, string) (ACLState, error) {
	return ACLState{}, errSetupUnsupported
}
func (unsupportedACLController) Harden(string, ACLHardenOptions) (ACLState, error) {
	return ACLState{}, errSetupUnsupported
}
func (unsupportedACLController) Restore(string, ACLState) error { return errSetupUnsupported }

type unsupportedSetupRegistry struct{}

func (unsupportedSetupRegistry) Read() (SrtContract, bool, error) {
	return SrtContract{}, false, errSetupUnsupported
}
func (unsupportedSetupRegistry) EnsureKey() (bool, error)         { return false, errSetupUnsupported }
func (unsupportedSetupRegistry) WriteDWORD(string, uint32) error  { return errSetupUnsupported }
func (unsupportedSetupRegistry) WriteString(string, string) error { return errSetupUnsupported }
func (unsupportedSetupRegistry) DeleteKey() error                 { return errSetupUnsupported }

func NewPlatformElevationChecker() ElevationChecker { return unsupportedElevationChecker{} }
func NewPlatformACLController() ACLController       { return unsupportedACLController{} }
func NewPlatformSetupRegistry() SetupRegistry       { return unsupportedSetupRegistry{} }

func DefaultPlatformSIDDiscoverer() func(string) (string, error) {
	return func(string) (string, error) { return "", errSetupUnsupported }
}

func DefaultPlatformExeStatusQuerier() func(string) (SrtWinStatus, error) {
	return func(string) (SrtWinStatus, error) { return SrtWinStatus{}, errSetupUnsupported }
}

type unsupportedGrantCleaner struct{}

func (unsupportedGrantCleaner) ListPersistentGrants(string) (PersistentGrantStatus, error) {
	return PersistentGrantStatus{}, errSetupUnsupported
}
func (unsupportedGrantCleaner) ForgetPersistentGrant(string, string) (GrantForgetResult, error) {
	return GrantForgetResult{}, errSetupUnsupported
}

func DefaultPlatformGrantCleaner() PersistentGrantManager { return unsupportedGrantCleaner{} }
