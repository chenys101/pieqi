//go:build !windows

package sandbox

import (
	"errors"
	"time"
)

// g3cProbeUnsupported 非 Windows 平台占位：G3-C 诊断只支持 Windows 宿主。
type g3cProbeUnsupported struct{}

func newG3CHostProbe() G3CHostProbe {
	return g3cProbeUnsupported{}
}

func (g3cProbeUnsupported) PolicyFailureEnabled(string, string) (bool, error) {
	return false, errors.New("g3c host probe is only supported on windows")
}

func (g3cProbeUnsupported) SACLFailureAuditConfigured(string) (bool, error) {
	return false, errors.New("g3c host probe is only supported on windows")
}

func (g3cProbeUnsupported) PrepareProbeFile(string) (string, func(), error) {
	return "", nil, errors.New("g3c host probe is only supported on windows")
}

func (g3cProbeUnsupported) TriggerDeniedOpen(string) error {
	return errors.New("g3c host probe is only supported on windows")
}

func (g3cProbeUnsupported) Count4656Failure(time.Time, time.Time) (int, error) {
	return 0, errors.New("g3c host probe is only supported on windows")
}
