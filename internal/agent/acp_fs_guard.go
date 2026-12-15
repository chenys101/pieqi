package agent

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// FsPathGuard 是 ACP 会话代读/代写路径的临时防线接口（M0-5）。
//
// 默认实现 realFsPathGuard 做真实路径（EvalSymlinks/junction）校验与 app 内写盘；
// 它不是 G7 的关闭条件（G7 需 M2 fs-helper 同句柄受控写入），M0–M1 期间不得启用
// 沙箱模式。M2 接入 fs-helper 时通过 ACPAgent.SetFsPathGuard 替换本接口，
// ReadTextFile/WriteTextFile 调用点不变。
type FsPathGuard interface {
	// ResolvePath 把 agent 给出的路径规范化并校验其真实目标落在
	// workDir 或 extraRoots 内；返回规范化后的真实绝对路径。
	ResolvePath(workDir string, extraRoots []string, p string) (string, error)
	// WriteTextFile 校验并写入（默认实现内含建目录后的二次校验）。
	WriteTextFile(workDir string, extraRoots []string, p, content string) (string, error)
}

var defaultFsPathGuard FsPathGuard = realFsPathGuard{}

func (a *ACPAgent) fsPathGuard() FsPathGuard {
	if a != nil && a.fsGuard != nil {
		return a.fsGuard
	}
	return defaultFsPathGuard
}

// SetFsPathGuard 替换会话 FS 路径防线（M2 fs-helper 接入预留 / 测试注入）。
func (a *ACPAgent) SetFsPathGuard(g FsPathGuard) {
	if a == nil {
		return
	}
	a.fsGuard = g
}

type realFsPathGuard struct{}

func (realFsPathGuard) ResolvePath(workDir string, extraRoots []string, p string) (string, error) {
	workDir = strings.TrimSpace(workDir)
	if workDir == "" {
		return "", fmt.Errorf("no workspace yet for fs path %q", p)
	}
	p = strings.TrimSpace(p)
	if p == "" {
		return "", fmt.Errorf("empty file path")
	}
	workAbs, err := filepath.Abs(workDir)
	if err != nil {
		return "", fmt.Errorf("resolve workDir: %w", err)
	}
	if err := validateRawSessionPath(p); err != nil {
		return "", &fsPathError{path: p, workDir: workAbs, roots: extraRoots}
	}
	abs := p
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(workAbs, filepath.FromSlash(p))
	}
	abs = filepath.Clean(abs)
	roots := append([]string{workAbs}, extraRoots...)
	// 目标按真实路径（解析 symlink/junction）逐根校验：目标不存在时按
	// 「最近存在祖先 realpath + 剩余后缀」解析，避免父目录 junction 逃逸。
	targetReal, targetErr := resolveRealPathAllowMissing(abs)
	for _, root := range roots {
		if strings.TrimSpace(root) == "" {
			continue
		}
		rootReal, rerr := resolveRealPathAllowMissing(root)
		if rerr != nil {
			continue
		}
		if targetErr != nil {
			continue
		}
		if cursorPathWithin(rootReal, targetReal) {
			return targetReal, nil
		}
	}
	return "", &fsPathError{path: abs, workDir: workAbs, roots: extraRoots}
}

func (g realFsPathGuard) WriteTextFile(workDir string, extraRoots []string, p, content string) (string, error) {
	resolved, err := g.ResolvePath(workDir, extraRoots, p)
	if err != nil {
		return "", err
	}
	dir := filepath.Dir(resolved)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("mkdir %s: %w", dir, err)
	}
	// 创建目录后再校验一次真实路径（防建目录瞬间被 junction/symlink 替换）。
	resolved2, err := g.ResolvePath(workDir, extraRoots, resolved)
	if err != nil {
		return "", err
	}
	if !sameCleanPath(resolved, resolved2) {
		return "", fmt.Errorf("path changed during write: %q -> %q", resolved, resolved2)
	}
	body := restoreLineEndings(resolved2, content)
	if err := os.WriteFile(resolved2, []byte(body), 0o644); err != nil {
		return "", fmt.Errorf("write %s: %w", resolved2, err)
	}
	return resolved2, nil
}

func sameCleanPath(a, b string) bool {
	a, b = filepath.Clean(a), filepath.Clean(b)
	if a == b {
		return true
	}
	return strings.EqualFold(a, b)
}

// validateRawSessionPath 拒绝 UNC/设备路径、.. 段、卷相对路径、冒号/ADS、
// 8.3 短名形态与 Windows 保留设备名（保守侧；宁拒可疑路径）。
func validateRawSessionPath(p string) error {
	if strings.ContainsRune(p, 0) {
		return fmt.Errorf("invalid NUL in path")
	}
	if strings.HasPrefix(p, `\\`) || strings.HasPrefix(p, `//`) ||
		strings.HasPrefix(p, `\\.\`) || strings.HasPrefix(p, `\\?\`) {
		return fmt.Errorf("UNC/device path rejected")
	}
	check := p
	if vol := filepath.VolumeName(p); vol != "" {
		if !filepath.IsAbs(p) {
			return fmt.Errorf("drive-relative/device path rejected")
		}
		check = strings.TrimPrefix(check, vol)
	}
	if strings.HasPrefix(check, `\\`) || strings.HasPrefix(check, `//`) {
		return fmt.Errorf("UNC/device path rejected")
	}
	norm := strings.ReplaceAll(check, `\`, `/`)
	for _, seg := range strings.Split(norm, "/") {
		if seg == "" || seg == "." {
			continue
		}
		if seg == ".." {
			return fmt.Errorf("path traversal segment rejected")
		}
		if strings.Contains(seg, ":") {
			return fmt.Errorf("colon/ADS/device segment rejected: %q", seg)
		}
		if looksLike8Dot3Segment(seg) {
			return fmt.Errorf("8.3 short name segment rejected: %q", seg)
		}
		base := seg
		if i := strings.IndexByte(base, '.'); i >= 0 {
			base = base[:i]
		}
		if isWindowsDeviceName(base) {
			return fmt.Errorf("windows device name segment rejected: %q", seg)
		}
	}
	return nil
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

// resolveRealPathAllowMissing 解析路径真实目标；尾部不存在的组件按
// 「最近存在祖先的 EvalSymlinks 结果 + 剩余组件」拼回。存在的 symlink/junction
// 若无法解析（断链/无权限），直接返回 error（fail-closed，不按词法放行）。
func resolveRealPathAllowMissing(p string) (string, error) {
	p = filepath.Clean(p)
	cur := p
	var tail []string
	for {
		fi, lerr := os.Lstat(cur)
		if lerr == nil {
			if fi.Mode()&os.ModeSymlink != 0 {
				real, err := resolveExistingRealPath(cur)
				if err != nil {
					return "", err
				}
				return joinPathTail(real, tail), nil
			}
			real, err := resolveExistingRealPath(cur)
			if err != nil {
				return "", err
			}
			return joinPathTail(real, tail), nil
		}
		if !os.IsNotExist(lerr) {
			// 存在但无法 Lstat（权限等）：不猜
			return "", lerr
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", lerr
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
	}
}

func joinPathTail(base string, tail []string) string {
	out := base
	for i := len(tail) - 1; i >= 0; i-- {
		out = filepath.Join(out, tail[i])
	}
	return filepath.Clean(out)
}
