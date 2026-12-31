package core

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"go.uber.org/zap"
)

// DefaultProjectLockTimeout 等锁上限（排队等待，不是 30s 到点就直接判死）。
// 同项目长 turn 可能持续数分钟，30s 上限会把正常排队误报为失败；
// 提高到 15min 让请求/重试路径排队等待，超出上限仍 fail-closed（不无限挂起）。
const DefaultProjectLockTimeout = 15 * time.Minute

// projectLockPollInterval 抢锁重试间隔。只做退避轮询，不做进程内排队：
// 锁的事实由 OS 文件锁提供（AC-6.4），进程内再加一层队列会在多进程时出现
// "本进程排到了、但别的进程还占着"的假象，反而更难解释。
const projectLockPollInterval = 20 * time.Millisecond

// ErrProjectLockTimeout 等待同一 ProjectPath 的锁超时（前面还有任务的 turn 在跑）。
var ErrProjectLockTimeout = errors.New("project lock timeout")

// ProjectLock 是项目级执行锁（UC-6）：同一 ProjectPath 同一时刻只允许一个
// turn 执行，跨进程有效。
//
// 锁文件落 <dataRoot>/locks/<sha1(clean path)>.lock —— 文件名只留哈希，
// 不把项目路径明文写进磁盘（路径可能含用户名等隐私）。
//
// 为什么是 OS 文件锁而不是进程内 mutex：pieqi 存在重启、发版、多 worktree
// 等场景，进程内互斥无法约束另一个进程（AC-6.4 明确要求跨进程）。
// 句柄关闭 / 进程崩溃即自动释放，不需要租约与过期时间（design §2.2）。
type ProjectLock struct {
	dir    string
	logger *zap.Logger
	poll   time.Duration
}

// NewProjectLock 创建锁管理器。dataRoot 是运行时数据根（~/.pieqi 或
// PIEQI_HOME），锁文件统一放在其下的 locks/ 子目录。
func NewProjectLock(dataRoot string, logger *zap.Logger) *ProjectLock {
	if logger == nil {
		logger = zap.NewNop()
	}
	return &ProjectLock{
		dir:    filepath.Join(dataRoot, "locks"),
		logger: logger,
		poll:   projectLockPollInterval,
	}
}

// ProjectLockHandle 是一次成功持有的锁。Release 幂等（重复调用只生效一次）。
type ProjectLockHandle struct {
	file    *os.File
	path    string
	project string
	logger  *zap.Logger
	once    sync.Once
}

// ProjectPath 返回加锁时规范化后的项目路径（clean + abs；Windows 小写）。
func (h *ProjectLockHandle) ProjectPath() string {
	if h == nil {
		return ""
	}
	return h.project
}

// Release 释放锁并关闭句柄。Close 本身也会释放 OS 锁，这里显式 unlock 是为了
// 让"释放"发生在调用点、便于日志定位；崩溃时由内核兜底。
func (h *ProjectLockHandle) Release() {
	if h == nil {
		return
	}
	h.once.Do(func() {
		if err := unlockFile(h.file); err != nil {
			h.logger.Warn("project lock unlock failed",
				zap.String("project", h.project), zap.String("lock", h.path), zap.Error(err))
		}
		if err := h.file.Close(); err != nil {
			h.logger.Warn("project lock close failed",
				zap.String("project", h.project), zap.Error(err))
		}
		h.logger.Debug("project lock released", zap.String("project", h.project))
	})
}

// Acquire 获取 projectPath 的执行锁。timeout<=0 用 DefaultProjectLockTimeout。
//
// 拿不到时按 poll 间隔重试；超时返回 ErrProjectLockTimeout（调用方据此提示
// 「前面还有任务」而不是静默失败），ctx 取消则返回 ctx.Err()。
func (pl *ProjectLock) Acquire(ctx context.Context, projectPath string, timeout time.Duration) (*ProjectLockHandle, error) {
	return pl.AcquireWithWait(ctx, projectPath, timeout, nil)
}

// AcquireWithWait 与 Acquire 相同，但在**首次发现锁被占用**时回调一次 onWait
// （用于「排队中」回执：只提示一次，不轮询刷屏）。onWait 可为 nil。
func (pl *ProjectLock) AcquireWithWait(ctx context.Context, projectPath string, timeout time.Duration, onWait func()) (*ProjectLockHandle, error) {
	if pl == nil {
		return nil, errors.New("project lock not configured")
	}
	if strings.TrimSpace(projectPath) == "" {
		return nil, errors.New("project lock: empty project path")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if timeout <= 0 {
		timeout = DefaultProjectLockTimeout
	}
	deadline := time.Now().Add(timeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}

	if err := os.MkdirAll(pl.dir, 0o700); err != nil {
		return nil, fmt.Errorf("project lock: create lock dir: %w", err)
	}
	clean, key := projectLockKey(projectPath)
	path := filepath.Join(pl.dir, key+".lock")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("project lock: open %s: %w", path, err)
	}

	start := time.Now()
	notified := false
	for {
		err := lockFileExclusive(f)
		if err == nil {
			h := &ProjectLockHandle{file: f, path: path, project: clean, logger: pl.logger}
			if waited := time.Since(start); waited > pl.poll {
				pl.logger.Info("project lock acquired after wait",
					zap.String("project", clean), zap.Duration("waited", waited))
			}
			return h, nil
		}
		if !isLockBusy(err) {
			_ = f.Close()
			return nil, fmt.Errorf("project lock: %s: %w", clean, err)
		}
		if !notified {
			notified = true
			if onWait != nil {
				onWait()
			}
		}
		if !time.Now().Before(deadline) {
			_ = f.Close()
			return nil, fmt.Errorf("%w: %s", ErrProjectLockTimeout, clean)
		}
		wait := pl.poll
		if remaining := time.Until(deadline); remaining < wait {
			wait = remaining
		}
		if wait <= 0 {
			_ = f.Close()
			return nil, fmt.Errorf("%w: %s", ErrProjectLockTimeout, clean)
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

// projectLockKey 把项目路径归一成锁键：abs + clean；Windows 不区分大小写，
// 同一目录写成 C:\Foo 与 c:\foo 必须落到同一把锁上（否则 AC-6.1 会被绕过）。
func projectLockKey(projectPath string) (clean, key string) {
	abs, err := filepath.Abs(projectPath)
	if err != nil {
		abs = projectPath
	}
	clean = filepath.Clean(abs)
	if runtime.GOOS == "windows" {
		clean = strings.ToLower(clean)
	}
	sum := sha1.Sum([]byte(clean))
	return clean, hex.EncodeToString(sum[:])
}
