package sandbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

// SharedRootsForRepo returns git shared write roots that must be granted
// persistently once per repo and never included in task ClaimRoot/cleanup:
// .git/objects, .git/refs/heads/task (branch parent) and
// .git/logs/refs/heads/task.
func SharedRootsForRepo(repoRoot string) ([]string, error) {
	repo, err := absClean(repoRoot)
	if err != nil {
		return nil, err
	}
	gitDir := filepath.Join(repo, ".git")
	return []string{
		filepath.Join(gitDir, "objects"),
		filepath.Join(gitDir, "refs", "heads", "task"),
		filepath.Join(gitDir, "logs", "refs", "heads", "task"),
	}, nil
}

// SharedRootLedger persists which repos have already received persistent ACL
// grants for shared roots. It is intentionally separate from task LeasePlan:
// shared roots are not claimed by AttemptRegistry and are never forgotten by
// task cleanup.
type SharedRootLedger struct {
	mu   sync.Mutex
	path string
	// Repos maps canonical repo root -> granted shared root paths.
	Repos map[string][]string `json:"repos"`
}

// OpenSharedRootLedger loads (or initializes) the ledger at path.
func OpenSharedRootLedger(path string) (*SharedRootLedger, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil, errors.New("sandbox shared roots: ledger path required")
	}
	l := &SharedRootLedger{path: path, Repos: make(map[string][]string)}
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return l, nil
		}
		return nil, err
	}
	if len(strings.TrimSpace(string(b))) == 0 {
		return l, nil
	}
	if err := json.Unmarshal(b, l); err != nil {
		return nil, fmt.Errorf("sandbox shared roots: parse ledger: %w", err)
	}
	if l.Repos == nil {
		l.Repos = make(map[string][]string)
	}
	return l, nil
}

func (l *SharedRootLedger) saveLocked() error {
	if err := os.MkdirAll(filepath.Dir(l.path), 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(l, "", "  ")
	if err != nil {
		return err
	}
	tmp := l.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, l.path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// EnsureSharedRoots grants persistent write ACLs for repo shared roots once
// per repo. Newly granted paths are appended to the ledger; failures before a
// path is recorded leave it to be retried on the next call (fail-closed).
func (l *SharedRootLedger) EnsureSharedRoots(ctx context.Context, backend ACLBackend, repoRoot, principal string) ([]string, error) {
	if l == nil || backend == nil {
		return nil, errors.New("sandbox shared roots: ledger and backend required")
	}
	repo, err := absClean(repoRoot)
	if err != nil {
		return nil, err
	}
	principal = strings.TrimSpace(principal)
	if principal == "" {
		return nil, errors.New("sandbox shared roots: principal required")
	}
	roots, err := SharedRootsForRepo(repo)
	if err != nil {
		return nil, err
	}
	key := repo
	if runtimeIsWindows() {
		key = strings.ToLower(repo)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	done := make(map[string]struct{})
	for _, p := range l.Repos[key] {
		done[strings.ToLower(p)] = struct{}{}
	}
	var granted []string
	_, realSrtWin := backend.(*SrtWinACLBackend)
	for _, root := range roots {
		_, doneAlready := done[strings.ToLower(root)]
		st, statErr := os.Stat(root)
		exists := statErr == nil && st.IsDir()
		if !exists {
			if err := os.MkdirAll(root, 0o755); err != nil {
				return granted, fmt.Errorf("sandbox shared roots: mkdir %s: %w", root, err)
			}
		}
		if doneAlready {
			if exists && (!realSrtWin || sharedRootGrantIntact(root)) {
				continue
			}
			// 目录曾被 git 清理（如删除最后一个 task/* 分支会一并删掉空的
			// refs/heads/task、logs/refs/heads/task）后又被重建：新目录没有 capability
			// ACE；或目录直接缺失。两种情况都重新授予持久写根（srt-win 同路径幂等）。
			if ctx != nil {
				if err := ctx.Err(); err != nil {
					return granted, err
				}
			}
			if err := backend.GrantWrite(principal, root); err != nil {
				return granted, fmt.Errorf("sandbox shared roots: regrant %s: %w", root, err)
			}
			continue
		}
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return granted, err
			}
		}
		if err := backend.GrantWrite(principal, root); err != nil {
			return granted, fmt.Errorf("sandbox shared roots: grant %s: %w", root, err)
		}
		l.Repos[key] = append(l.Repos[key], root)
		done[strings.ToLower(root)] = struct{}{}
		granted = append(granted, root)
	}
	if len(granted) > 0 {
		if err := l.saveLocked(); err != nil {
			return granted, fmt.Errorf("sandbox shared roots: save ledger: %w", err)
		}
	}
	return granted, nil
}

// sharedRootGrantIntact 报告已有 ledger 记录的共享根是否仍有效：Windows 上要求路径
// 存在且 DACL 仍带**自身显式**的 srt-win 写根 capability SID（S-1-0-…）；重建的空目录
// 不带该 ACE。只看显式 ACE：祖先目录（project_root 布局的任务租约写根即项目根）上的
// (OI)(CI) capability ACE 会继承到子目录，但不是该子路径自己的持久授权，srt-win exec
// --write-root 仍会拒绝。
func sharedRootGrantIntact(root string) bool {
	if !runtimeIsWindows() {
		return true
	}
	sids, err := ExplicitCapabilitySIDsInDACL(root)
	return err == nil && len(sids) > 0
}

// Granted returns a sorted copy of the granted shared roots for repoRoot.
func (l *SharedRootLedger) Granted(repoRoot string) []string {
	if l == nil {
		return nil
	}
	repo, err := absClean(repoRoot)
	if err != nil {
		return nil
	}
	key := repo
	if runtimeIsWindows() {
		key = strings.ToLower(repo)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	out := append([]string(nil), l.Repos[key]...)
	sort.Strings(out)
	return out
}
