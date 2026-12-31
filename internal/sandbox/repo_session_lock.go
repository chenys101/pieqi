package sandbox

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Task 2.3: same-repo single-session lock keyed by canonical git-common-dir.
// The lock is held from before sandbox lease materialization through the active
// turn, and is released when the task reaches a terminal state (idle retained
// resources may still exist for resume) or when cleanup/destroy confirms the
// agent session process exited. A second sandbox session for the same repository
// waits up to the configured timeout and then fails closed with
// sandbox_repo_session_busy carrying the holder task id. Host git writes also
// check the same lock and fail closed with sandbox_repo_session_active while a
// session turn is active.

const (
	// RepoSessionCodeBusy another sandbox session holds the same repository lock.
	RepoSessionCodeBusy = "sandbox_repo_session_busy"
	// RepoSessionCodeHostGitBlocked host git write rejected while a sandbox session is active.
	RepoSessionCodeHostGitBlocked = "sandbox_repo_session_active"
	// DefaultRepoSessionLockTimeout default queue/wait limit for a second session.
	// 同仓会话锁改为排队等待（不再 30s 直接 fail-closed）；上限保留，超时仍
	// 返回 sandbox_repo_session_busy 并携带持有者 task id（不无限挂起）。
	DefaultRepoSessionLockTimeout = 10 * time.Minute
	repoSessionPollInterval       = 20 * time.Millisecond
	repoSessionMetaOffset         = 16
	repoSessionMetaMaxBytes       = 4096
)

// ErrNotGitRepository reports that no git common dir is associated with a path.
var ErrNotGitRepository = errors.New("not a git repository")

// RepoSessionError is a structured repo-session lock error (fail-closed).
type RepoSessionError struct {
	Code         string
	HolderTaskID string
	Detail       string
	Err          error
}

func (e *RepoSessionError) Error() string {
	if e == nil {
		return "sandbox repo session error"
	}
	msg := e.Code
	if e.Detail != "" {
		msg += ": " + e.Detail
	}
	if e.HolderTaskID != "" {
		msg += " (active task " + e.HolderTaskID + ")"
	}
	if e.Err != nil {
		msg += ": " + e.Err.Error()
	}
	return msg
}

func (e *RepoSessionError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// RepoSessionErrorCode extracts the structured repo-session error code.
func RepoSessionErrorCode(err error) string {
	if err == nil {
		return ""
	}
	var re *RepoSessionError
	if errors.As(err, &re) && re != nil {
		return re.Code
	}
	return ""
}

// RepoSessionHolder describes the session currently holding a repo lock.
type RepoSessionHolder struct {
	TaskID     string `json:"task_id,omitempty"`
	PID        int    `json:"pid,omitempty"`
	AcquiredAt string `json:"acquired_at,omitempty"`
}

func repoSessionAbsClean(p string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "" {
		return "", errors.New("empty path")
	}
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	return filepath.Clean(p), nil
}

func repoSessionCanonical(p string) string {
	p = filepath.Clean(p)
	if resolved, err := filepath.EvalSymlinks(p); err == nil && resolved != "" {
		p = filepath.Clean(resolved)
	}
	if runtime.GOOS == "windows" {
		p = strings.ToLower(p)
	}
	return p
}

func readGitDirPointer(wtDir, dotGit string) (string, error) {
	b, err := os.ReadFile(dotGit)
	if err != nil {
		return "", err
	}
	line := strings.TrimSpace(string(b))
	const prefix = "gitdir:"
	if len(line) < len(prefix) || !strings.EqualFold(line[:len(prefix)], prefix) {
		return "", fmt.Errorf("malformed .git pointer in %s", wtDir)
	}
	target := strings.TrimSpace(line[len(prefix):])
	if target == "" {
		return "", fmt.Errorf("empty gitdir pointer in %s", wtDir)
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(wtDir, target)
	}
	target = filepath.Clean(target)
	if st, err := os.Stat(target); err != nil || !st.IsDir() {
		return "", fmt.Errorf("gitdir pointer target missing: %s", target)
	}
	return target, nil
}

// CanonicalGitCommonDir resolves the canonical git common dir for a repo root,
// linked worktree, or any directory inside them. It reads .git files directly
// (no git subprocess) and fails closed on malformed worktree pointers.
func CanonicalGitCommonDir(path string) (string, error) {
	start, err := repoSessionAbsClean(path)
	if err != nil {
		return "", err
	}
	if st, statErr := os.Stat(start); statErr != nil {
		return "", statErr
	} else if !st.IsDir() {
		start = filepath.Dir(start)
	}
	cur := start
	for {
		dotGit := filepath.Join(cur, ".git")
		st, err := os.Stat(dotGit)
		if err == nil {
			if st.IsDir() {
				return repoSessionCanonical(dotGit), nil
			}
			gitDir, perr := readGitDirPointer(cur, dotGit)
			if perr != nil {
				return "", perr
			}
			common := gitDir
			commondirPath := filepath.Join(gitDir, "commondir")
			if b, rerr := os.ReadFile(commondirPath); rerr == nil {
				rel := strings.TrimSpace(string(b))
				if rel != "" {
					if filepath.IsAbs(rel) {
						common = filepath.Clean(rel)
					} else {
						common = filepath.Clean(filepath.Join(gitDir, rel))
					}
				}
			} else if !os.IsNotExist(rerr) {
				return "", rerr
			}
			if cst, cerr := os.Stat(common); cerr != nil || !cst.IsDir() {
				return "", fmt.Errorf("git common dir invalid: %s", common)
			}
			return repoSessionCanonical(common), nil
		}
		if !os.IsNotExist(err) {
			return "", err
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	return "", ErrNotGitRepository
}

func repoSessionLockKey(path string) (string, error) {
	common, err := CanonicalGitCommonDir(path)
	if err == nil {
		return "git-common:" + common, nil
	}
	if errors.Is(err, ErrNotGitRepository) || errors.Is(err, os.ErrNotExist) {
		abs, aerr := repoSessionAbsClean(path)
		if aerr != nil {
			return "", aerr
		}
		return "path:" + repoSessionCanonical(abs), nil
	}
	return "", err
}

func repoSessionLockFilePath(dataRoot, key string) string {
	sum := sha1.Sum([]byte(key))
	name := hex.EncodeToString(sum[:]) + ".lock"
	return filepath.Join(strings.TrimSpace(dataRoot), "sandbox", "repo-sessions", name)
}

var (
	repoSessionRegistryMu sync.Mutex
	repoSessionRegistry   = make(map[string]uint64)
	repoSessionTokenSeq   atomic.Uint64
)

func releaseRepoSessionToken(lockPath string, token uint64) {
	repoSessionRegistryMu.Lock()
	if cur, ok := repoSessionRegistry[lockPath]; ok && cur == token {
		delete(repoSessionRegistry, lockPath)
	}
	repoSessionRegistryMu.Unlock()
}

// RepoSessionLockSet manages per-repository sandbox session locks under dataRoot.
type RepoSessionLockSet struct {
	dataRoot string
}

// NewRepoSessionLockSet creates a lock set rooted at dataRoot.
func NewRepoSessionLockSet(dataRoot string) *RepoSessionLockSet {
	return &RepoSessionLockSet{dataRoot: strings.TrimSpace(dataRoot)}
}

// RepoSessionLock is an acquired exclusive repository session lock. Release is idempotent.
type RepoSessionLock struct {
	key       string
	lockPath  string
	taskID    string
	token     uint64
	file      *os.File
	once      sync.Once
	releaseEr error
}

// Key returns the canonical lock key (git-common:<path> or path:<path>).
func (l *RepoSessionLock) Key() string {
	if l == nil {
		return ""
	}
	return l.key
}

// TaskID returns the holder task id recorded for this lock.
func (l *RepoSessionLock) TaskID() string {
	if l == nil {
		return ""
	}
	return l.taskID
}

// LockFilePath returns the lock file path (for diagnostics/tests).
func (l *RepoSessionLock) LockFilePath() string {
	if l == nil {
		return ""
	}
	return l.lockPath
}

func (l *RepoSessionLock) writeHolder() error {
	b, err := json.Marshal(RepoSessionHolder{
		TaskID:     l.taskID,
		PID:        os.Getpid(),
		AcquiredAt: time.Now().UTC().Format(time.RFC3339Nano),
	})
	if err != nil {
		return err
	}
	if err := l.file.Truncate(repoSessionMetaOffset); err != nil {
		return err
	}
	if _, err := l.file.WriteAt(b, repoSessionMetaOffset); err != nil {
		return err
	}
	return l.file.Sync()
}

func readRepoSessionHolder(f *os.File) RepoSessionHolder {
	if f == nil {
		return RepoSessionHolder{}
	}
	buf := make([]byte, repoSessionMetaMaxBytes)
	n, err := f.ReadAt(buf, repoSessionMetaOffset)
	if n <= 0 {
		_ = err
		return RepoSessionHolder{}
	}
	data := buf[:n]
	if i := bytes.IndexByte(data, 0); i >= 0 {
		data = data[:i]
	}
	var h RepoSessionHolder
	if json.Unmarshal(bytes.TrimSpace(data), &h) != nil {
		return RepoSessionHolder{}
	}
	return h
}

func readRepoSessionHolderFile(lockPath string) RepoSessionHolder {
	f, err := os.Open(lockPath)
	if err != nil {
		return RepoSessionHolder{}
	}
	defer f.Close()
	return readRepoSessionHolder(f)
}

// Acquire takes the exclusive same-repo lock for path (repo or worktree) on
// behalf of taskID. It queues until timeout or ctx cancellation; if still
// held it returns *RepoSessionError with Code RepoSessionCodeBusy and the
// holder task id when available.
func (s *RepoSessionLockSet) Acquire(ctx context.Context, path, taskID string, timeout time.Duration) (*RepoSessionLock, error) {
	if s == nil || strings.TrimSpace(s.dataRoot) == "" {
		return nil, errors.New("sandbox repo session lock: data root required")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	key, err := repoSessionLockKey(path)
	if err != nil {
		return nil, err
	}
	if timeout <= 0 {
		timeout = DefaultRepoSessionLockTimeout
	}
	lockPath := repoSessionLockFilePath(s.dataRoot, key)
	if err := os.MkdirAll(filepath.Dir(lockPath), 0o700); err != nil {
		return nil, fmt.Errorf("sandbox repo session lock: create lock dir: %w", err)
	}
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("sandbox repo session lock: open lock file: %w", err)
	}
	token := repoSessionTokenSeq.Add(1)
	deadline := time.Now().Add(timeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	// repo_lock_wait 的起点：首次发现争用的时刻。未等待（一次成功）时保持零值，
	// 不打点；口径与毫秒换算都在 core 侧（sandbox_pool_metrics.go）。
	waitStart := time.Time{}
	for {
		if cerr := ctx.Err(); cerr != nil {
			_ = f.Close()
			return nil, cerr
		}
		claimed := false
		repoSessionRegistryMu.Lock()
		if _, held := repoSessionRegistry[lockPath]; !held {
			repoSessionRegistry[lockPath] = token
			claimed = true
		}
		repoSessionRegistryMu.Unlock()
		if !claimed && waitStart.IsZero() {
			waitStart = time.Now() // 进程内已有别的会话登记：开始等仓库会话锁
		}
		if claimed {
			lerr := lockRepoSessionFile(f)
			if lerr == nil {
				l := &RepoSessionLock{key: key, lockPath: lockPath, taskID: strings.TrimSpace(taskID), token: token, file: f}
				if werr := l.writeHolder(); werr != nil {
					_ = unlockRepoSessionFile(f)
					_ = f.Close()
					releaseRepoSessionToken(lockPath, token)
					return nil, fmt.Errorf("sandbox repo session lock: write holder metadata: %w", werr)
				}
				if !waitStart.IsZero() {
					notifyRepoSessionLockWait(taskID, waitStart, time.Now()) // 终点：拿到锁
				}
				return l, nil
			}
			releaseRepoSessionToken(lockPath, token)
			if !isRepoSessionLockBusy(lerr) {
				_ = f.Close()
				return nil, fmt.Errorf("sandbox repo session lock: %w", lerr)
			}
			if waitStart.IsZero() {
				waitStart = time.Now() // OS 锁被别的进程持有：开始等仓库会话锁
			}
		}
		if !time.Now().Before(deadline) {
			if cerr := ctx.Err(); cerr != nil {
				_ = f.Close()
				return nil, cerr
			}
			// context deadline and our wait timer may expire in the same tick;
			// never misreport a ctx deadline as sandbox_repo_session_busy.
			if d, ok := ctx.Deadline(); ok && !time.Now().Before(d) {
				_ = f.Close()
				return nil, context.DeadlineExceeded
			}
			holder := readRepoSessionHolder(f)
			if holder.TaskID == "" {
				holder = readRepoSessionHolderFile(lockPath)
			}
			_ = f.Close()
			return nil, &RepoSessionError{
				Code:         RepoSessionCodeBusy,
				HolderTaskID: strings.TrimSpace(holder.TaskID),
				Detail:       "another sandbox session is active on this repository",
			}
		}
		wait := repoSessionPollInterval
		if rem := time.Until(deadline); rem < wait {
			wait = rem
		}
		if wait <= 0 {
			continue
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			_ = f.Close()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}

// Release unlocks and closes the lock file (idempotent).
func (l *RepoSessionLock) Release() error {
	if l == nil {
		return nil
	}
	l.once.Do(func() {
		if l.file != nil {
			_ = l.file.Truncate(0)
			_ = l.file.Sync()
			l.releaseEr = unlockRepoSessionFile(l.file)
			if cerr := l.file.Close(); l.releaseEr == nil {
				l.releaseEr = cerr
			}
		}
		releaseRepoSessionToken(l.lockPath, l.token)
	})
	return l.releaseEr
}

// RepoSessionActive reports the active session holder for path, or nil when no
// sandbox session holds the repo lock. Errors are fail-closed for callers that
// gate host operations.
func RepoSessionActive(dataRoot, path string) (*RepoSessionHolder, error) {
	if strings.TrimSpace(dataRoot) == "" {
		return nil, errors.New("sandbox repo session: data root required")
	}
	key, err := repoSessionLockKey(path)
	if err != nil {
		return nil, err
	}
	lockPath := repoSessionLockFilePath(dataRoot, key)
	if _, err := os.Stat(lockPath); err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	repoSessionRegistryMu.Lock()
	_, heldInProc := repoSessionRegistry[lockPath]
	repoSessionRegistryMu.Unlock()
	if heldInProc {
		holder := readRepoSessionHolderFile(lockPath)
		return &RepoSessionHolder{TaskID: holder.TaskID, PID: holder.PID, AcquiredAt: holder.AcquiredAt}, nil
	}
	f, err := os.OpenFile(lockPath, os.O_RDWR, 0)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	defer f.Close()
	lerr := lockRepoSessionFile(f)
	if lerr == nil {
		_ = unlockRepoSessionFile(f)
		return nil, nil
	}
	if !isRepoSessionLockBusy(lerr) {
		return nil, lerr
	}
	holder := readRepoSessionHolder(f)
	if holder.TaskID == "" {
		holder = readRepoSessionHolderFile(lockPath)
	}
	return &RepoSessionHolder{TaskID: holder.TaskID, PID: holder.PID, AcquiredAt: holder.AcquiredAt}, nil
}
