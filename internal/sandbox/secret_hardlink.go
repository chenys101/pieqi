package sandbox

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// M2-11 硬链接缺口修复（2026-12-16）：秘密路径登记/规划/Doctor/ACL adapter 的 fail-closed 硬链接检查。
//
// 策略（与实测约束对齐，见 docs/notes/sandbox-m2-11-hardlink-fix.md）：
//   - 多硬链接文件：srt-win acl stamp 对 NumberOfLinks>1 的文件路径整批拒绝/回滚；
//     因此登记阶段直接 fail-closed（拒绝物化 deny），并枚举全部硬链接路径用于诊断；
//   - 目录目标：目录 deny ACE 不能覆盖目录外既有硬链接读取；登记时递归枚举目录子树内文件，
//     发现任一文件硬链接数 > 1 即 fail-closed（不静默继续，不宣称自动闭合）；
//   - 无法确认/枚举失败/平台不支持：一律 fail-closed 返回结构化 HardLinkError；
//   - 单链接文件/目录（子树内全为单链接普通文件）保持原有行为。
const (
	// ReasonHardLinkDetected 检测到硬链接数 > 1 的秘密文件（或目录子树内含硬链接文件）。
	ReasonHardLinkDetected = "secret_hardlink_detected"
	// ReasonHardLinkEnumFailed 无法确认硬链接数或枚举全部硬链接路径失败（含数量不一致）。
	ReasonHardLinkEnumFailed = "secret_hardlink_enum_failed"
	// ReasonHardLinkUnsupported 当前平台不支持硬链接枚举/确认（fail-closed）。
	ReasonHardLinkUnsupported = "secret_hardlink_unsupported"
	// ReasonHardLinkInspectFailed 硬链接检查基础设施失败（打开/stat/遍历/不支持的后代类型）。
	ReasonHardLinkInspectFailed = "secret_hardlink_inspect_failed"
)

// HardLinkError 硬链接安全检查的结构化错误（fail-closed；含路径、链接数、枚举到的别名）。
type HardLinkError struct {
	Code      string   `json:"code"`
	Path      string   `json:"path,omitempty"`
	LinkCount int      `json:"link_count,omitempty"`
	Aliases   []string `json:"aliases,omitempty"`
	Detail    string   `json:"detail,omitempty"`
	Err       error    `json:"-"`
}

func (e *HardLinkError) Error() string {
	if e == nil {
		return ""
	}
	parts := []string{"sandbox: " + e.Code}
	if e.Path != "" {
		parts = append(parts, fmt.Sprintf("path=%q", e.Path))
	}
	if e.LinkCount > 0 {
		parts = append(parts, fmt.Sprintf("link_count=%d", e.LinkCount))
	}
	if len(e.Aliases) > 0 {
		parts = append(parts, fmt.Sprintf("aliases=%v", e.Aliases))
	}
	if e.Detail != "" {
		parts = append(parts, e.Detail)
	}
	if e.Err != nil {
		parts = append(parts, e.Err.Error())
	}
	return strings.Join(parts, ": ")
}

func (e *HardLinkError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

func (e *HardLinkError) ReasonCode() string {
	if e == nil {
		return ""
	}
	return e.Code
}

func newHardLinkError(code, path string, linkCount int, aliases []string, detail string, err error) *HardLinkError {
	return &HardLinkError{
		Code:      code,
		Path:      path,
		LinkCount: linkCount,
		Aliases:   normalizeHardLinkAliases(aliases),
		Detail:    detail,
		Err:       err,
	}
}

// hardLinkFileInfo 单路径的平台硬链接信息。
type hardLinkFileInfo struct {
	Path      string
	IsDir     bool
	LinkCount int
	Identity  FileIdentity
	Aliases   []string // 仅 !IsDir && LinkCount>1 时使用；必须包含全部硬链接绝对路径
}

// enumerateHardLinkAliases 平台硬链接枚举钩子（Windows 使用 FindFirstFileNameW/FindNextFileNameW；
// 测试可覆盖以注入枚举失败/数量不一致）。
var enumerateHardLinkAliases = defaultEnumerateHardLinkAliases

// inspectHardLinkPlatform 平台硬链接信息读取钩子（测试可覆盖）。
var inspectHardLinkPlatform = defaultInspectHardLinkPlatform

func normalizeHardLinkAliases(aliases []string) []string {
	if len(aliases) == 0 {
		return nil
	}
	seen := make(map[string]string, len(aliases))
	for _, a := range aliases {
		a = strings.TrimSpace(a)
		if a == "" {
			continue
		}
		a = filepath.Clean(a)
		key := pathCompareKey(a)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = a
	}
	out := make([]string, 0, len(seen))
	for _, a := range seen {
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool { return pathCompareKey(out[i]) < pathCompareKey(out[j]) })
	return out
}

func asHardLinkError(path string, err error) error {
	if err == nil {
		return nil
	}
	var hle *HardLinkError
	if errors.As(err, &hle) {
		return err
	}
	return newHardLinkError(ReasonHardLinkInspectFailed, path, 0, nil, "hardlink inspection failed (fail-closed)", err)
}

// secretHardLinkScan 一次秘密路径硬链接检查结果。
type secretHardLinkScan struct {
	// LinkCount 顶层文件目标的硬链接数；目录目标为 0（目录 NumberOfLinks 受子目录影响，不用于硬链接判定）。
	LinkCount int
	// FilesChecked 目录子树内检查的普通文件数（文件目标为 1）。
	FilesChecked int
}

// scanSecretPathHardLinks 检查单个秘密文件/目录子树是否满足硬链接安全约束。
// 任何硬链接 > 1、无法确认、枚举失败、reparse 后代均返回 *HardLinkError（fail-closed）。
func scanSecretPathHardLinks(path string) (secretHardLinkScan, error) {
	var scan secretHardLinkScan
	if strings.TrimSpace(path) == "" {
		return scan, newHardLinkError(ReasonHardLinkInspectFailed, path, 0, nil, "empty path for hardlink inspection", nil)
	}
	clean := filepath.Clean(path)
	info, err := inspectHardLinkPlatform(clean)
	if err != nil {
		return scan, asHardLinkError(clean, err)
	}
	if info.IsDir {
		if err := scanSecretDirTree(clean, &scan, 0); err != nil {
			return scan, err
		}
		return scan, nil
	}
	if info.LinkCount <= 0 {
		return scan, newHardLinkError(ReasonHardLinkEnumFailed, clean, info.LinkCount, nil,
			"cannot confirm hardlink count for file (fail-closed)", nil)
	}
	if info.LinkCount > 1 {
		if len(info.Aliases) == 0 {
			return scan, newHardLinkError(ReasonHardLinkEnumFailed, clean, info.LinkCount, nil,
				"multi-hardlink file detected but hardlink paths were not enumerated (fail-closed)", nil)
		}
		return scan, newHardLinkError(ReasonHardLinkDetected, clean, info.LinkCount, info.Aliases,
			fmt.Sprintf("file has %d hard links; srt-win acl stamp rejects multi-hardlink files and directory deny cannot cover aliases (fail-closed)", info.LinkCount), nil)
	}
	scan.LinkCount = info.LinkCount
	scan.FilesChecked = 1
	return scan, nil
}

const maxSecretHardLinkDepth = 256

func scanSecretDirTree(dir string, scan *secretHardLinkScan, depth int) error {
	if depth > maxSecretHardLinkDepth {
		return newHardLinkError(ReasonHardLinkInspectFailed, dir, 0, nil, "secret directory nesting exceeds hardlink scan depth (fail-closed)", nil)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return newHardLinkError(ReasonHardLinkInspectFailed, dir, 0, nil, "read secret directory for hardlink scan failed (fail-closed)", err)
	}
	for _, entry := range entries {
		child := filepath.Join(dir, entry.Name())
		rep, rerr := pathIsReparsePoint(child)
		if rerr != nil {
			return newHardLinkError(ReasonHardLinkInspectFailed, child, 0, nil, "cannot confirm reparse status inside secret directory (fail-closed)", rerr)
		}
		if rep {
			return newHardLinkError(ReasonHardLinkInspectFailed, child, 0, nil,
				"reparse point inside secret directory cannot be confirmed hardlink-safe (fail-closed)", nil)
		}
		info, ierr := inspectHardLinkPlatform(child)
		if ierr != nil {
			return asHardLinkError(child, ierr)
		}
		if info.IsDir {
			if err := scanSecretDirTree(child, scan, depth+1); err != nil {
				return err
			}
			continue
		}
		if info.LinkCount <= 0 {
			return newHardLinkError(ReasonHardLinkEnumFailed, child, info.LinkCount, nil,
				"cannot confirm hardlink count inside secret directory (fail-closed)", nil)
		}
		if info.LinkCount > 1 {
			if len(info.Aliases) == 0 {
				return newHardLinkError(ReasonHardLinkEnumFailed, child, info.LinkCount, nil,
					"multi-hardlink file inside secret directory detected but hardlink paths were not enumerated (fail-closed)", nil)
			}
			return newHardLinkError(ReasonHardLinkDetected, child, info.LinkCount, info.Aliases,
				fmt.Sprintf("secret directory subtree contains file with %d hard links; directory deny cannot cover aliases outside subtree (fail-closed)", info.LinkCount), nil)
		}
		scan.FilesChecked++
	}
	return nil
}

// preflightSecretHardLinks 供 ACL adapter 在调用真实 stamp 之前做同样的 fail-closed 检查：
// 存在的路径必须可确认硬链接安全；不存在的路径交给后端命令处理（避免改变缺失路径的行为）。
func preflightSecretHardLinks(path string) error {
	p := strings.TrimSpace(path)
	if p == "" {
		return nil
	}
	if _, err := os.Stat(p); err != nil {
		if os.IsNotExist(err) || isNotExistFS(err) {
			return nil
		}
		return newHardLinkError(ReasonHardLinkInspectFailed, p, 0, nil,
			"stat failed during hardlink preflight (fail-closed)", err)
	}
	_, err := scanSecretPathHardLinks(p)
	return err
}

// SecretHardLinkFinding Doctor/自检报告中的硬链接检查项（结构化可诊断）。
type SecretHardLinkFinding struct {
	Path      string   `json:"path"`
	Code      string   `json:"code"`
	LinkCount int      `json:"link_count,omitempty"`
	Aliases   []string `json:"aliases,omitempty"`
	Detail    string   `json:"detail,omitempty"`
}

func secretHardLinkFindingFromError(path string, err error) SecretHardLinkFinding {
	f := SecretHardLinkFinding{Path: path, Code: ReasonCode(err), Detail: err.Error()}
	var hle *HardLinkError
	if errors.As(err, &hle) {
		if hle.Path != "" {
			f.Path = hle.Path
		}
		f.Code = hle.Code
		f.LinkCount = hle.LinkCount
		f.Aliases = append([]string(nil), hle.Aliases...)
	}
	return f
}
