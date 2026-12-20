package lifecycle

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

type lockOwner struct {
	PID       int       `json:"pid"`
	Token     string    `json:"token"`
	CreatedAt time.Time `json:"created_at"`
}

// InstanceLock 是基于目录原子重命名的单实例互斥锁；带 PID 与 token，支持陈旧 PID 恢复。
type InstanceLock struct {
	path     string
	token    string
	released bool
	mu       sync.Mutex
}

func randomToken() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

// AcquireLock 尝试获取锁；若现有锁的 PID 已死或锁内容损坏则视为陈旧并回收一次。
func AcquireLock(path string, probe SystemProbe) (*InstanceLock, error) {
	if probe == nil {
		return nil, fmt.Errorf("lifecycle: probe is required")
	}
	parent := filepath.Dir(path)
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return nil, err
	}
	for attempt := 0; attempt < 4; attempt++ {
		token, err := randomToken()
		if err != nil {
			return nil, err
		}
		owner := lockOwner{PID: probe.CurrentPID(), Token: token, CreatedAt: time.Now().UTC()}
		if err := createLockDir(path, owner); err == nil {
			return &InstanceLock{path: path, token: token}, nil
		} else if !lockExists(path) {
			return nil, err
		}
		existing, readErr := readLockOwner(path)
		if readErr != nil || existing.PID <= 0 || !probe.ProcessAlive(existing.PID) {
			// 损坏或陈旧 PID：回收锁目录后重试。
			if err := removeLockPath(path); err != nil && !errors.Is(err, os.ErrNotExist) {
				return nil, err
			}
			continue
		}
		return nil, fmt.Errorf("%w: pid %d", ErrAlreadyRunning, existing.PID)
	}
	return nil, ErrAlreadyRunning
}

func lockExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// createLockDir 先在临时目录写入 owner.json，再原子重命名到锁目录名。
func createLockDir(path string, owner lockOwner) error {
	parent := filepath.Dir(path)
	tmpDir, err := os.MkdirTemp(parent, ".lock-*")
	if err != nil {
		return err
	}
	cleanup := func() { _ = os.RemoveAll(tmpDir) }
	data, err := json.Marshal(owner)
	if err != nil {
		cleanup()
		return err
	}
	if err := os.WriteFile(filepath.Join(tmpDir, "owner.json"), data, 0o600); err != nil {
		cleanup()
		return err
	}
	if err := os.Rename(tmpDir, path); err != nil {
		cleanup()
		return err
	}
	return nil
}

func readLockOwner(path string) (lockOwner, error) {
	var owner lockOwner
	info, err := os.Stat(path)
	if err != nil {
		return owner, err
	}
	if !info.IsDir() {
		return owner, fmt.Errorf("lock path is not a directory")
	}
	data, err := os.ReadFile(filepath.Join(path, "owner.json"))
	if err != nil {
		return owner, err
	}
	if err := json.Unmarshal(data, &owner); err != nil {
		return owner, err
	}
	if owner.PID <= 0 || owner.Token == "" {
		return owner, fmt.Errorf("invalid lock owner")
	}
	return owner, nil
}

func removeLockPath(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return os.Remove(path)
	}
	if err := os.Remove(filepath.Join(path, "owner.json")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.Remove(path); err != nil {
		return err
	}
	return nil
}

// Release 释放锁；token 不匹配时返回 ErrLockNotOwned 且不删除他人锁。
func (l *InstanceLock) Release() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.released {
		return nil
	}
	owner, err := readLockOwner(l.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			l.released = true
			return nil
		}
		return err
	}
	if owner.Token != l.token {
		return fmt.Errorf("%w: expected %s, owner %s", ErrLockNotOwned, l.token, owner.Token)
	}
	if err := removeLockPath(l.path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	l.released = true
	return nil
}

// Released 报告锁是否已释放（测试用）。
func (l *InstanceLock) Released() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.released
}
