package lifecycle

import (
	"fmt"
	"strings"
)

// IdentityConfig 描述后台进程应以哪个用户身份运行。v1 只允许当前登录用户：
// 不设 LocalSystem 常驻守护，也拒绝 LocalService/NetworkService/服务账户配置。
type IdentityConfig struct {
	User      string `json:"user"`
	IsService bool   `json:"is_service"`
}

// IsReservedSystemAccount 报告名称是否属于系统/服务/机器账户（大小写不敏感）。
func IsReservedSystemAccount(user string) bool {
	u := strings.ToLower(strings.TrimSpace(user))
	if u == "" {
		return false
	}
	switch u {
	case "system", "localsystem", "local system", "localservice", "networkservice",
		`nt authority\system`, `nt authority\localservice`, `nt authority\networkservice`,
		"s-1-5-18", "s-1-5-19", "s-1-5-20":
		return true
	}
	if strings.HasPrefix(u, `nt authority\`) || strings.HasPrefix(u, `nt service\`) {
		return true
	}
	if strings.HasSuffix(u, `\system`) || strings.HasSuffix(u, `\localsystem`) {
		return true
	}
	// Windows 机器账户（以 $ 结尾）不属普通登录用户，禁止作为后台进程身份。
	if strings.HasSuffix(u, "$") {
		return true
	}
	return false
}

// ValidatePerUserIdentity 校验配置身份只能是当前用户，且不是服务/系统账户。
func ValidatePerUserIdentity(user string, isService bool, currentUser string) error {
	u := strings.TrimSpace(user)
	cu := strings.TrimSpace(currentUser)
	if u == "" || cu == "" {
		return fmt.Errorf("%w: user and current user are required", ErrInvalidIdentity)
	}
	if isService {
		return fmt.Errorf("%w: service account configuration is forbidden", ErrSystemIdentityForbidden)
	}
	if IsReservedSystemAccount(u) {
		return fmt.Errorf("%w: account %q", ErrSystemIdentityForbidden, u)
	}
	if IsReservedSystemAccount(cu) {
		return fmt.Errorf("%w: current account %q is a system/service account", ErrSystemIdentityForbidden, cu)
	}
	if !strings.EqualFold(u, cu) {
		return fmt.Errorf("%w: configured %q, current %q", ErrNonCurrentUser, u, cu)
	}
	return nil
}
