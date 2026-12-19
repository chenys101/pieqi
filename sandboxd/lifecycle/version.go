package lifecycle

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/chenys101/pieqi/sandboxd/version"
)

// VersionInfo 是安装/运行版本与 M5-1 契约版本的组合。
type VersionInfo struct {
	Version         string `json:"version"`
	ContractVersion int    `json:"contract_version"`
}

// VersionPolicy 冻结升级/降级/回滚兼容策略，与 M5-1 sandboxd 版本/契约单一来源对齐。
type VersionPolicy struct {
	// ContractVersion 必须等于 M5-1 contract.ContractVersion（默认取 version.ContractVersion()）。
	ContractVersion int
}

// DefaultVersionPolicy 返回与当前 sandboxd module 对齐的版本策略。
func DefaultVersionPolicy() VersionPolicy {
	return VersionPolicy{ContractVersion: version.ContractVersion()}
}

// CurrentVersionInfo 返回当前制品/契约版本。
func CurrentVersionInfo() VersionInfo {
	return VersionInfo{Version: version.Version, ContractVersion: version.ContractVersion()}
}

type semVersion struct {
	major, minor, patch int
	pre                 []string
}

func parseSemVersion(s string) (semVersion, error) {
	var out semVersion
	s = strings.TrimSpace(s)
	if s == "" {
		return out, fmt.Errorf("empty version")
	}
	if i := strings.IndexByte(s, '+'); i >= 0 {
		s = s[:i]
	}
	pre := ""
	if i := strings.IndexByte(s, '-'); i >= 0 {
		pre = s[i+1:]
		if pre == "" {
			return out, fmt.Errorf("version %q has empty prerelease", s)
		}
		s = s[:i]
	}
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return out, fmt.Errorf("version %q must be MAJOR.MINOR.PATCH", s)
	}
	nums := []*int{&out.major, &out.minor, &out.patch}
	for i, p := range parts {
		if p == "" {
			return out, fmt.Errorf("version %q has empty component", s)
		}
		for _, r := range p {
			if r < '0' || r > '9' {
				return out, fmt.Errorf("version %q has non-numeric component %q", s, p)
			}
		}
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return out, fmt.Errorf("version %q component %q invalid", s, p)
		}
		*nums[i] = n
	}
	if pre != "" {
		out.pre = strings.Split(pre, ".")
		for _, id := range out.pre {
			if id == "" {
				return out, fmt.Errorf("version %q has empty prerelease identifier", s)
			}
		}
	}
	return out, nil
}

// CompareVersions 比较两个语义化版本（a<b 返回 -1，相等 0，a>b 返回 1）。
func CompareVersions(a, b string) (int, error) {
	va, err := parseSemVersion(a)
	if err != nil {
		return 0, fmt.Errorf("%w: %v", ErrVersionInvalid, err)
	}
	vb, err := parseSemVersion(b)
	if err != nil {
		return 0, fmt.Errorf("%w: %v", ErrVersionInvalid, err)
	}
	if va.major != vb.major {
		return cmpInt(va.major, vb.major), nil
	}
	if va.minor != vb.minor {
		return cmpInt(va.minor, vb.minor), nil
	}
	if va.patch != vb.patch {
		return cmpInt(va.patch, vb.patch), nil
	}
	if len(va.pre) == 0 && len(vb.pre) == 0 {
		return 0, nil
	}
	if len(va.pre) == 0 {
		return 1, nil // release > prerelease
	}
	if len(vb.pre) == 0 {
		return -1, nil
	}
	for i := 0; i < len(va.pre) && i < len(vb.pre); i++ {
		x, y := va.pre[i], vb.pre[i]
		xn, xerr := strconv.Atoi(x)
		yn, yerr := strconv.Atoi(y)
		switch {
		case xerr == nil && yerr == nil:
			if xn != yn {
				return cmpInt(xn, yn), nil
			}
		case xerr == nil:
			return -1, nil // numeric identifiers have lower precedence
		case yerr == nil:
			return 1, nil
		default:
			if x != y {
				if x < y {
					return -1, nil
				}
				return 1, nil
			}
		}
	}
	if len(va.pre) != len(vb.pre) {
		return cmpInt(len(va.pre), len(vb.pre)), nil
	}
	return 0, nil
}

func cmpInt(a, b int) int {
	if a < b {
		return -1
	}
	if a > b {
		return 1
	}
	return 0
}

// CheckInstall 校验待安装版本与当前契约兼容且版本号合法。
func (p VersionPolicy) CheckInstall(v VersionInfo) error {
	if p.ContractVersion < 1 {
		return fmt.Errorf("%w: policy contract version %d invalid", ErrContractIncompatible, p.ContractVersion)
	}
	if _, err := parseSemVersion(v.Version); err != nil {
		return fmt.Errorf("%w: %v", ErrVersionInvalid, err)
	}
	if v.ContractVersion != p.ContractVersion {
		return fmt.Errorf("%w: target contract %d != policy %d", ErrContractIncompatible, v.ContractVersion, p.ContractVersion)
	}
	return nil
}

// CheckUpgrade 校验升级策略：
//   - 双方契约版本必须等于策略（与 M5-1 contract 版本对齐）；
//   - 必须同 major（跨 major 需安装器迁移，不走在线升级）；
//   - target >= current（相等为幂等；降级必须走显式 Rollback）。
func (p VersionPolicy) CheckUpgrade(current, target VersionInfo) error {
	if err := p.CheckInstall(current); err != nil {
		return err
	}
	if err := p.CheckInstall(target); err != nil {
		return err
	}
	vc, err := parseSemVersion(current.Version)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrVersionInvalid, err)
	}
	vt, err := parseSemVersion(target.Version)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrVersionInvalid, err)
	}
	if vc.major != vt.major {
		return fmt.Errorf("%w: major %d -> %d requires installer migration", ErrVersionIncompatible, vc.major, vt.major)
	}
	cmp, err := CompareVersions(target.Version, current.Version)
	if err != nil {
		return err
	}
	if cmp < 0 {
		return fmt.Errorf("%w: %s -> %s", ErrDowngradeNotAllowed, current.Version, target.Version)
	}
	return nil
}

// CheckRollback 校验显式回滚：目标必须是已记录的旧版本，契约/主版本兼容且不高于当前版本。
func (p VersionPolicy) CheckRollback(current, previous VersionInfo) error {
	if err := p.CheckInstall(current); err != nil {
		return err
	}
	if err := p.CheckInstall(previous); err != nil {
		return err
	}
	vc, err := parseSemVersion(current.Version)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrVersionInvalid, err)
	}
	vp, err := parseSemVersion(previous.Version)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrVersionInvalid, err)
	}
	if vc.major != vp.major {
		return fmt.Errorf("%w: rollback major %d -> %d", ErrVersionIncompatible, vc.major, vp.major)
	}
	cmp, err := CompareVersions(previous.Version, current.Version)
	if err != nil {
		return err
	}
	if cmp > 0 {
		return fmt.Errorf("%w: rollback target %s newer than current %s", ErrVersionIncompatible, previous.Version, current.Version)
	}
	return nil
}
