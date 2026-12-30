package doctor

import "testing"

func TestIsAccountLockoutText(t *testing.T) {
	locked := []string{
		`CreateProcessWithLogonW(srt-sandbox): 拒绝访问。 (0x80070775)`,
		`WIN32_ERROR(0x00000775)`,
		`ERROR_ACCOUNT_LOCKED_OUT`,
		`引用的账户当前已锁定，且可能无法登录。`,
	}
	for _, s := range locked {
		if !isAccountLockoutText(s) {
			t.Errorf("should detect lockout: %q", s)
		}
	}
	notLocked := []string{
		`WIN32_ERROR(5)`,
		`seclogon_disabled`,
		`wfp_loopback_mismatch exit 19`,
		``,
	}
	for _, s := range notLocked {
		if isAccountLockoutText(s) {
			t.Errorf("should not detect lockout: %q", s)
		}
	}
}