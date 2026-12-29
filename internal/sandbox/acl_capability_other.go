//go:build !windows

package sandbox

import "errors"

// 非 Windows 平台无 srt-win capability SID ACE 能力（沙箱仅在 Windows 生效）。

func CapabilitySIDsInDACL(path string) ([]string, error) { return nil, nil }

func ExplicitCapabilitySIDsInDACL(path string) ([]string, error) { return nil, nil }

func AddCapabilityWriteACE(path, sid string) error {
	return errors.New("sandbox: capability ACE is only supported on Windows")
}

func RemoveCapabilityWriteACE(path, sid string) error {
	return errors.New("sandbox: capability ACE is only supported on Windows")
}
