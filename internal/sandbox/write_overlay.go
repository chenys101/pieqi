package sandbox

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"pieqi/internal/model"
)

// LayoutKind identifies the sandbox write layout (MVP §0.6 / task 2.1–2.2).
type LayoutKind string

const (
	LayoutProjectRoot LayoutKind = "project_root"
	LayoutWorktree    LayoutKind = "worktree"
	// LayoutCodeWorktreeRequired is the fail-closed code when a requirement
	// delivery task is not running in a worktree.
	LayoutCodeWorktreeRequired = "sandbox_worktree_required"
)

// LayoutError is a structured layout failure.
type LayoutError struct {
	Code   string
	Detail string
}

func (e *LayoutError) Error() string {
	if e == nil {
		return "sandbox layout error"
	}
	if e.Detail == "" {
		return "sandbox layout failed [" + e.Code + "]"
	}
	return "sandbox layout failed [" + e.Code + "]: " + e.Detail
}

// Placeholder describes a host-created deny-overlay placeholder path.
type Placeholder struct {
	Path  string
	IsDir bool
}

// WriteOverlay is the deny-write overlay for a sandbox task layout.
type WriteOverlay struct {
	Layout       LayoutKind
	DenyPaths    []string
	Placeholders []Placeholder
}

func absClean(p string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "" {
		return "", errors.New("empty path")
	}
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	return filepath.Clean(p), nil
}

// ProjectRootOverlay returns the 9 deny-write items for the project-root layout.
func ProjectRootOverlay(repoRoot string) (WriteOverlay, error) {
	root, err := absClean(repoRoot)
	if err != nil {
		return WriteOverlay{}, &LayoutError{Code: "invalid_repo_root", Detail: err.Error()}
	}
	gitDir := filepath.Join(root, ".git")
	items := []Placeholder{
		{Path: filepath.Join(gitDir, "config"), IsDir: false},
		{Path: filepath.Join(gitDir, "hooks"), IsDir: true},
		{Path: filepath.Join(gitDir, "info"), IsDir: true},
		{Path: filepath.Join(gitDir, "objects", "info"), IsDir: true},
		{Path: filepath.Join(gitDir, "modules"), IsDir: true},
		{Path: filepath.Join(gitDir, "worktrees"), IsDir: true},
		{Path: filepath.Join(gitDir, "config.worktree"), IsDir: false},
		{Path: filepath.Join(gitDir, "packed-refs"), IsDir: false},
		{Path: filepath.Join(root, ".worktrees"), IsDir: true},
	}
	out := WriteOverlay{Layout: LayoutProjectRoot, Placeholders: items, DenyPaths: make([]string, 0, len(items))}
	for _, it := range items {
		out.DenyPaths = append(out.DenyPaths, it.Path)
	}
	return out, nil
}

// WorktreeOverlay returns the 5 deny-write items for the worktree layout:
// wt/.git, commonDir/objects/info, gitdir/commondir, gitdir/gitdir,
// gitdir/config.worktree.
func WorktreeOverlay(worktreePath, repoRoot string) (WriteOverlay, error) {
	wt, err := absClean(worktreePath)
	if err != nil {
		return WriteOverlay{}, &LayoutError{Code: "invalid_worktree", Detail: err.Error()}
	}
	gitDir, err := ResolveWorktreeGitDir(wt)
	if err != nil {
		return WriteOverlay{}, &LayoutError{Code: LayoutCodeWorktreeRequired, Detail: err.Error()}
	}
	commonDir := gitDir
	if b, rerr := os.ReadFile(filepath.Join(gitDir, "commondir")); rerr == nil {
		rel := strings.TrimSpace(string(b))
		if rel != "" {
			if filepath.IsAbs(rel) {
				commonDir = filepath.Clean(rel)
			} else {
				commonDir = filepath.Clean(filepath.Join(gitDir, rel))
			}
		}
	}
	items := []Placeholder{
		{Path: filepath.Join(wt, ".git"), IsDir: false},
		{Path: filepath.Join(commonDir, "objects", "info"), IsDir: true},
		{Path: filepath.Join(gitDir, "commondir"), IsDir: false},
		{Path: filepath.Join(gitDir, "gitdir"), IsDir: false},
		{Path: filepath.Join(gitDir, "config.worktree"), IsDir: false},
	}
	out := WriteOverlay{Layout: LayoutWorktree, Placeholders: items, DenyPaths: make([]string, 0, len(items))}
	for _, it := range items {
		out.DenyPaths = append(out.DenyPaths, it.Path)
	}
	return out, nil
}

// ResolveWorktreeGitDir reads <wt>/.git (gitdir pointer file) and returns the
// absolute worktree gitdir path. Missing/dir .git or malformed pointer fails.
func ResolveWorktreeGitDir(worktreePath string) (string, error) {
	wt, err := absClean(worktreePath)
	if err != nil {
		return "", err
	}
	dotGit := filepath.Join(wt, ".git")
	st, err := os.Stat(dotGit)
	if err != nil {
		return "", fmt.Errorf("worktree .git missing: %w", err)
	}
	if st.IsDir() {
		return "", errors.New("worktree .git is a directory, not a gitdir pointer file")
	}
	b, err := os.ReadFile(dotGit)
	if err != nil {
		return "", err
	}
	line := strings.TrimSpace(string(b))
	const prefix = "gitdir:"
	if !strings.HasPrefix(strings.ToLower(line), prefix) {
		return "", fmt.Errorf("worktree .git pointer malformed: %q", line)
	}
	gitDir := strings.TrimSpace(line[len(prefix):])
	if gitDir == "" {
		return "", errors.New("worktree .git pointer has empty gitdir")
	}
	if !filepath.IsAbs(gitDir) {
		gitDir = filepath.Join(wt, gitDir)
	}
	gitDir = filepath.Clean(gitDir)
	if st, err := os.Stat(gitDir); err != nil || !st.IsDir() {
		return "", fmt.Errorf("worktree gitdir missing: %s", gitDir)
	}
	return gitDir, nil
}

// ValidateWorktreeGitDir verifies <wt>/.git points at a worktree gitdir under
// <repo>/.git/worktrees/<id> when repoRoot is provided.
func ValidateWorktreeGitDirPointer(worktreePath, repoRoot string) error {
	gitDir, err := ResolveWorktreeGitDir(worktreePath)
	if err != nil {
		return &LayoutError{Code: LayoutCodeWorktreeRequired, Detail: err.Error()}
	}
	if strings.TrimSpace(repoRoot) == "" {
		return nil
	}
	repo, err := absClean(repoRoot)
	if err != nil {
		return &LayoutError{Code: "invalid_repo_root", Detail: err.Error()}
	}
	wantRoot := filepath.Join(repo, ".git", "worktrees")
	rel, err := filepath.Rel(wantRoot, gitDir)
	if err != nil || rel == ".." || filepath.IsAbs(rel) || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return &LayoutError{Code: LayoutCodeWorktreeRequired,
			Detail: fmt.Sprintf("worktree gitdir %q is not under %q", gitDir, wantRoot)}
	}
	return nil
}

// EnsurePlaceholders creates missing deny-overlay placeholders (empty dir or
// 0-byte file). Existing paths are left untouched; wrong-type existing paths
// fail closed; real .git pointers/config are never overwritten.
func (o WriteOverlay) EnsurePlaceholders() error {
	for _, it := range o.Placeholders {
		st, err := os.Stat(it.Path)
		if err == nil {
			if it.IsDir && !st.IsDir() {
				return fmt.Errorf("sandbox overlay placeholder %q exists as non-directory", it.Path)
			}
			if !it.IsDir && st.IsDir() {
				return fmt.Errorf("sandbox overlay placeholder %q exists as directory", it.Path)
			}
			continue
		}
		if !os.IsNotExist(err) {
			return err
		}
		if it.IsDir {
			if err := os.MkdirAll(it.Path, 0o755); err != nil {
				return fmt.Errorf("create overlay placeholder dir %q: %w", it.Path, err)
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(it.Path), 0o755); err != nil {
			return fmt.Errorf("create overlay placeholder parent %q: %w", filepath.Dir(it.Path), err)
		}
		f, err := os.OpenFile(it.Path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil && !os.IsExist(err) {
			return fmt.Errorf("create overlay placeholder file %q: %w", it.Path, err)
		}
		if f != nil {
			_ = f.Close()
		}
	}
	return nil
}

// DenySpecs converts overlay deny paths into deny-write specs.
func (o WriteOverlay) DenySpecs() []DenySpec {
	out := make([]DenySpec, 0, len(o.DenyPaths))
	for _, p := range o.DenyPaths {
		out = append(out, DenySpec{Path: p, DenyWrite: true, Reason: overlayDenyReason})
	}
	return out
}

// OverlayForTask computes the layout overlay for a sandbox task.
func OverlayForTask(task *model.Task, layout LayoutKind) (WriteOverlay, error) {
	if task == nil {
		return WriteOverlay{}, &LayoutError{Code: "task_invalid", Detail: "nil task"}
	}
	if layout == LayoutWorktree {
		return WorktreeOverlay(task.WorktreePath, task.ProjectPath)
	}
	// Project-root layout overlay always anchors at ProjectPath; WorktreePath may
	// be empty or stale and must not redirect the overlay to another directory.
	root := strings.TrimSpace(task.ProjectPath)
	if root == "" {
		root = task.WorktreePath
	}
	return ProjectRootOverlay(root)
}

func samePathForOverlay(a, b string) bool {
	aa, err1 := absClean(a)
	bb, err2 := absClean(b)
	if err1 != nil || err2 != nil {
		return false
	}
	return strings.EqualFold(aa, bb)
}

// LayoutErrorCode extracts the structured layout error code ("" if none).
func LayoutErrorCode(err error) string {
	if err == nil {
		return ""
	}
	if le, ok := err.(*LayoutError); ok && le != nil {
		return le.Code
	}
	return ""
}
