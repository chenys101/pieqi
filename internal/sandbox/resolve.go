package sandbox

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
)

// M2-5：Resolve 路径规范化（真实目标解析）。
//
// 冻结口径（v5 / M0-0 G9）：
//   - 不存在路径按「最近存在祖先 realpath + 规范化后缀」解析；
//   - 拒绝 .. 段、8.3 短名（~N）、UNC/设备路径（\?\ / \.\）、冒号/ADS、Windows 保留设备名；
//   - 任一祖先 reparse point 未授权时拒绝（显式 AuthorizedReparsePaths 链接路径双授）；
//   - 结果保留 RequestedPath / CanonicalPath / FileIdentity / IsReparse；
//   - 包含关系一律以解析后的真实目标判断。

// 路径/策略原因码（供结构化拒绝与 reason_code 复用）。
const (
	ReasonInvalidPath         = "invalid_path"
	ReasonPathTraversal       = "path_traversal"
	ReasonShortName           = "short_name_8_3"
	ReasonUNCDevicePath       = "unc_device_path"
	ReasonColonADS            = "colon_ads"
	ReasonReservedDeviceName  = "windows_reserved_device_name"
	ReasonUnauthorizedReparse = "unauthorized_reparse_point"
	ReasonResolveFailed       = "resolve_failed"
	ReasonForbiddenPath       = "forbidden_path"
	ReasonForbiddenGitPointer = "forbidden_git_pointer"
	ReasonLeaseIntersection   = "active_lease_intersection"
	ReasonGitDirMismatch      = "git_dir_mismatch"
)

// ReasonError 带稳定原因码的路径/策略错误（可 errors.As 取码）。
type ReasonError struct {
	Code          string
	RequestedPath string
	Detail        string
	Err           error
}

func (e *ReasonError) Error() string {
	if e == nil {
		return ""
	}
	parts := []string{"sandbox: " + e.Code}
	if e.RequestedPath != "" {
		parts = append(parts, fmt.Sprintf("path=%q", e.RequestedPath))
	}
	if e.Detail != "" {
		parts = append(parts, e.Detail)
	}
	if e.Err != nil {
		parts = append(parts, e.Err.Error())
	}
	return strings.Join(parts, ": ")
}

func (e *ReasonError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

func (e *ReasonError) ReasonCode() string {
	if e == nil {
		return ""
	}
	return e.Code
}

func newReasonError(code, path, detail string, err error) *ReasonError {
	return &ReasonError{Code: code, RequestedPath: path, Detail: detail, Err: err}
}

// ReasonCode 从错误中提取稳定原因码（无则返回空串）。
func ReasonCode(err error) string {
	if err == nil {
		return ""
	}
	var re *ReasonError
	if errors.As(err, &re) && re.Code != "" {
		return re.Code
	}
	var rc interface{ ReasonCode() string }
	if errors.As(err, &rc) {
		return rc.ReasonCode()
	}
	return ""
}

// FileIdentity 卷 ID / 文件 ID（能取则取；Valid=false 表示当前平台/对象不可取）。
type FileIdentity struct {
	VolumeSerial uint64 `json:"volume_serial,omitempty"`
	FileID       uint64 `json:"file_id,omitempty"`
	Valid        bool   `json:"valid,omitempty"`
}

// Same 报告两份文件身份是否指向同一对象（硬链接/真实目标同一性判据）。
func (id FileIdentity) Same(other FileIdentity) bool {
	return id.Valid && other.Valid &&
		id.VolumeSerial == other.VolumeSerial &&
		id.FileID == other.FileID
}

// ResolveOptions Resolve 的上下文。
type ResolveOptions struct {
	// BaseDir 相对路径的基准目录（相对路径必须给出）。
	BaseDir string
	// AuthorizedReparsePaths 显式授权的 reparse point 链接路径（按词法绝对路径精确匹配，
	// Windows 大小写不敏感）；未列出的祖先/自身 reparse 一律拒绝。
	AuthorizedReparsePaths []string
}

// ResolveResult 一次 Resolve 结果。
type ResolveResult struct {
	RequestedPath    string       `json:"requested_path"`
	AbsolutePath     string       `json:"absolute_path,omitempty"`
	CanonicalPath    string       `json:"canonical_path"`
	FileIdentity     FileIdentity `json:"file_identity"`
	IsReparse        bool         `json:"is_reparse"`
	ReparseAncestors []string     `json:"reparse_ancestors,omitempty"`
	Exists           bool         `json:"exists"`
}

// ResolvePath 规范化路径并解析真实目标（不跟随未授权 reparse）。
func ResolvePath(requested string, opts ResolveOptions) (ResolveResult, error) {
	res := ResolveResult{RequestedPath: requested}
	abs, err := normalizeRequestedAbsolute(requested, opts.BaseDir)
	if err != nil {
		return res, withRequestedPath(err, requested)
	}
	res.AbsolutePath = abs

	root, comps, err := splitAbsComponents(abs)
	if err != nil {
		return res, withRequestedPath(err, requested)
	}

	cur := root
	var reparsePaths []string
	for i, comp := range comps {
		next := filepath.Join(cur, comp)
		isRep, rerr := pathIsReparsePoint(next)
		if rerr != nil {
			if isNotExistFS(rerr) {
				// 最近存在祖先必须是目录（防把文件当目录继续写）。
				if fi, serr := os.Stat(cur); serr == nil && !fi.IsDir() {
					return res, newReasonError(ReasonResolveFailed, requested,
						fmt.Sprintf("existing ancestor %q is not a directory", cur), serr)
				}
				baseReal, perr := resolveExistingRealPath(cur)
				if perr != nil {
					return res, newReasonError(ReasonResolveFailed, requested,
						fmt.Sprintf("resolve nearest existing ancestor %q failed", cur), perr)
				}
				canon := baseReal
				for _, tail := range comps[i:] {
					canon = filepath.Join(canon, tail)
				}
				res.CanonicalPath = filepath.Clean(canon)
				res.Exists = false
				res.FileIdentity = FileIdentity{}
				res.IsReparse = len(reparsePaths) > 0
				res.ReparseAncestors = reparsePaths
				return res, nil
			}
			return res, newReasonError(ReasonResolveFailed, requested,
				fmt.Sprintf("inspect %q failed", next), rerr)
		}
		if isRep {
			reparsePaths = append(reparsePaths, next)
			if !opts.reparseAuthorized(next) {
				return res, newReasonError(ReasonUnauthorizedReparse, requested,
					fmt.Sprintf("unauthorized reparse point %q", next), nil)
			}
		}
		cur = next
	}

	real, err := resolveExistingRealPath(abs)
	if err != nil {
		return res, newReasonError(ReasonResolveFailed, requested, "resolve real path failed", err)
	}
	res.CanonicalPath = filepath.Clean(real)
	res.Exists = true
	res.IsReparse = len(reparsePaths) > 0
	res.ReparseAncestors = reparsePaths
	if id, ierr := fileIdentityForPath(abs); ierr == nil {
		res.FileIdentity = id
	}
	return res, nil
}

func withRequestedPath(err error, requested string) error {
	var re *ReasonError
	if errors.As(err, &re) {
		if re.RequestedPath == "" {
			re.RequestedPath = requested
		}
		return re
	}
	return err
}

func normalizeRequestedAbsolute(requested, baseDir string) (string, error) {
	if err := validateRawPathSyntax(requested); err != nil {
		return "", err
	}
	p := requested
	if !filepath.IsAbs(p) {
		if strings.TrimSpace(baseDir) == "" {
			return "", newReasonError(ReasonInvalidPath, requested, "relative path requires base dir", nil)
		}
		if err := validateRawPathSyntax(baseDir); err != nil {
			return "", err
		}
		baseAbs, err := filepath.Abs(baseDir)
		if err != nil {
			return "", newReasonError(ReasonResolveFailed, requested, "abs base dir failed", err)
		}
		p = filepath.Join(baseAbs, p)
	} else {
		p = filepath.Clean(p)
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", newReasonError(ReasonResolveFailed, requested, "abs path failed", err)
	}
	return filepath.Clean(abs), nil
}

// validateRawPathSyntax 拒绝可疑原始路径形态（保守侧；宁拒）。
func validateRawPathSyntax(p string) error {
	if p == "" || strings.TrimSpace(p) == "" {
		return newReasonError(ReasonInvalidPath, p, "empty path", nil)
	}
	if strings.ContainsRune(p, 0) {
		return newReasonError(ReasonInvalidPath, p, "NUL byte in path", nil)
	}
	bs := string(rune(92))
	if strings.HasPrefix(p, bs+bs) || strings.HasPrefix(p, "//") ||
		strings.HasPrefix(p, bs+bs+"."+bs) || strings.HasPrefix(p, bs+bs+"?"+bs) {
		return newReasonError(ReasonUNCDevicePath, p, "UNC/device path rejected", nil)
	}

	check := p
	if len(check) >= 2 && isASCIIAlpha(check[0]) && check[1] == ':' {
		if len(check) > 2 && check[2] != byte(92) && check[2] != '/' {
			return newReasonError(ReasonColonADS, p, "drive-relative path rejected", nil)
		}
		check = check[2:]
	}
	norm := strings.ReplaceAll(check, string(rune(92)), "/")
	if strings.Contains(norm, ":") {
		return newReasonError(ReasonColonADS, p, "colon/ADS segment rejected", nil)
	}
	for _, seg := range strings.Split(norm, "/") {
		if seg == "" || seg == "." {
			continue
		}
		if seg == ".." {
			return newReasonError(ReasonPathTraversal, p, "path traversal segment rejected", nil)
		}
		if looksLike8Dot3Segment(seg) {
			return newReasonError(ReasonShortName, p, fmt.Sprintf("8.3 short name segment rejected: %q", seg), nil)
		}
		base := seg
		if i := strings.IndexByte(base, '.'); i >= 0 {
			base = base[:i]
		}
		if isWindowsDeviceName(base) {
			return newReasonError(ReasonReservedDeviceName, p, fmt.Sprintf("reserved device name rejected: %q", seg), nil)
		}
	}
	return nil
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func looksLike8Dot3Segment(seg string) bool {
	idx := strings.IndexByte(seg, '~')
	if idx < 0 || idx == len(seg)-1 {
		return false
	}
	i, digits := idx+1, 0
	for i < len(seg) && seg[i] >= '0' && seg[i] <= '9' {
		i++
		digits++
	}
	if digits == 0 || digits > 6 {
		return false
	}
	return i == len(seg) || seg[i] == '.'
}

func isWindowsDeviceName(name string) bool {
	n := strings.ToUpper(strings.TrimSpace(name))
	switch n {
	case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$":
		return true
	}
	if len(n) == 4 && (strings.HasPrefix(n, "COM") || strings.HasPrefix(n, "LPT")) {
		return n[3] >= '1' && n[3] <= '9'
	}
	return false
}

func splitAbsComponents(abs string) (string, []string, error) {
	vol := filepath.VolumeName(abs)
	root := vol + string(filepath.Separator)
	if runtime.GOOS != "windows" && vol == "" {
		root = string(filepath.Separator)
	}
	if !strings.HasPrefix(abs, root) {
		abs = filepath.Clean(abs)
		if !strings.HasPrefix(abs, root) {
			return "", nil, newReasonError(ReasonResolveFailed, abs, "path is outside volume root", nil)
		}
	}
	rel := strings.TrimPrefix(abs, root)
	if rel == "" || rel == "." {
		return root, nil, nil
	}
	parts := strings.FieldsFunc(rel, func(r rune) bool { return r == '/' || r == rune(92) })
	return root, parts, nil
}

func (o ResolveOptions) reparseAuthorized(p string) bool {
	key := pathCompareKey(p)
	for _, a := range o.AuthorizedReparsePaths {
		a = strings.TrimSpace(a)
		if a == "" {
			continue
		}
		ap := a
		if !filepath.IsAbs(ap) {
			if strings.TrimSpace(o.BaseDir) == "" {
				continue
			}
			baseAbs, err := filepath.Abs(o.BaseDir)
			if err != nil {
				continue
			}
			ap = filepath.Join(baseAbs, ap)
		}
		if pathCompareKey(ap) == key {
			return true
		}
	}
	return false
}

func pathCompareKey(p string) string {
	p = filepath.Clean(p)
	if runtime.GOOS == "windows" {
		p = strings.ToLower(p)
	}
	return p
}

func sameResolvedPath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	return pathCompareKey(a) == pathCompareKey(b)
}

// pathWithin 报告 child 是否等于 root 或位于 root 子树内（按规范化真实路径）。
func pathWithin(child, root string) bool {
	if child == "" || root == "" {
		return false
	}
	c := pathCompareKey(child)
	r := pathCompareKey(root)
	if c == r {
		return true
	}
	sep := string(filepath.Separator)
	if !strings.HasSuffix(r, sep) {
		r += sep
	}
	return strings.HasPrefix(c, r)
}

// resolvedIntersects 报告两个已解析目标子树是否相交（含同路径/祖先/硬链接同身份）。
func resolvedIntersects(a, b ResolveResult) bool {
	if a.CanonicalPath == "" || b.CanonicalPath == "" {
		return false
	}
	if a.FileIdentity.Same(b.FileIdentity) {
		return true
	}
	return pathWithin(a.CanonicalPath, b.CanonicalPath) ||
		pathWithin(b.CanonicalPath, a.CanonicalPath)
}

func isNotExistFS(err error) bool {
	if err == nil {
		return false
	}
	if os.IsNotExist(err) || errors.Is(err, os.ErrNotExist) {
		return true
	}
	var errno syscall.Errno
	if errors.As(err, &errno) && runtime.GOOS == "windows" {
		// Windows ERROR_FILE_NOT_FOUND(2) / ERROR_PATH_NOT_FOUND(3)
		if errno == 2 || errno == 3 {
			return true
		}
	}
	return false
}
