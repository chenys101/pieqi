package lifecycle

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// SchemaVersion 是持久化状态文件 schema 版本。
	SchemaVersion = 1

	stateFileName  = "lifecycle-state.json"
	lockDirName    = "lifecycle.lock"
	payloadDirName = "payload"
)

// PersistedState 是每用户后台进程的持久化状态（原子写 JSON）。
type PersistedState struct {
	SchemaVersion           int                `json:"schema_version"`
	State                   State              `json:"state"`
	InstalledVersion        string             `json:"installed_version,omitempty"`
	ContractVersion         int                `json:"contract_version,omitempty"`
	PreviousVersion         string             `json:"previous_version,omitempty"`
	PreviousContractVersion int                `json:"previous_contract_version,omitempty"`
	PID                     int                `json:"pid,omitempty"`
	Consent                 *ConsentRecord     `json:"consent,omitempty"`
	AutostartMechanism      AutostartMechanism `json:"autostart_mechanism,omitempty"`
	AutostartRegistered     bool               `json:"autostart_registered,omitempty"`
	AutostartExecutable     string             `json:"autostart_executable,omitempty"`
	AutostartConfigPath     string             `json:"autostart_config_path,omitempty"`
	AutostartArgs           []string           `json:"autostart_args,omitempty"`
	AutostartDelayedStart   bool               `json:"autostart_delayed_start,omitempty"`
	PendingAction           string             `json:"pending_action,omitempty"`
	PendingTargetVersion    string             `json:"pending_target_version,omitempty"`
	PendingTargetContract   int                `json:"pending_target_contract,omitempty"`
	LastError               string             `json:"last_error,omitempty"`
	UpdatedAt               time.Time          `json:"updated_at,omitempty"`
}

// NewDefaultState 返回未安装的初始状态。
func NewDefaultState() PersistedState {
	return PersistedState{SchemaVersion: SchemaVersion, State: StateNotInstalled}
}

// Validate 校验持久化状态结构；非法状态视为损坏（fail-closed，由 Store 隔离）。
func (s PersistedState) Validate() error {
	if s.SchemaVersion != SchemaVersion {
		return fmt.Errorf("schema_version %d != %d", s.SchemaVersion, SchemaVersion)
	}
	if !s.State.Valid() {
		return fmt.Errorf("invalid state %q", s.State)
	}
	if s.PID < 0 {
		return fmt.Errorf("negative pid %d", s.PID)
	}
	if s.InstalledVersion != "" {
		if _, err := parseSemVersion(s.InstalledVersion); err != nil {
			return fmt.Errorf("invalid installed_version: %v", err)
		}
		if s.ContractVersion < 1 {
			return fmt.Errorf("invalid contract_version %d", s.ContractVersion)
		}
	}
	if s.PreviousVersion != "" {
		if _, err := parseSemVersion(s.PreviousVersion); err != nil {
			return fmt.Errorf("invalid previous_version: %v", err)
		}
		if s.PreviousContractVersion < 1 {
			return fmt.Errorf("invalid previous_contract_version %d", s.PreviousContractVersion)
		}
	}
	if s.Consent != nil {
		if s.Consent.Version < 1 || strings.TrimSpace(s.Consent.User) == "" || s.Consent.GrantedAt.IsZero() {
			return fmt.Errorf("invalid consent record")
		}
	}
	if s.AutostartMechanism != "" && !s.AutostartMechanism.Valid() {
		return fmt.Errorf("invalid autostart mechanism %q", s.AutostartMechanism)
	}
	if s.PendingAction != "" && s.PendingAction != "upgrade" && s.PendingAction != "uninstall" && s.PendingAction != "rollback" {
		return fmt.Errorf("invalid pending action %q", s.PendingAction)
	}
	return nil
}

// Store 管理状态文件/锁/载荷目录（全部位于独立 RootDir 下）。
// 内部互斥串行化读写/原子替换（Windows 并发 Rename 同目标会失败）。
type Store struct {
	mu  sync.Mutex
	dir string
}

// NewStore 创建 Store 并确保 RootDir 存在（0700）。
func NewStore(dir string) (*Store, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, fmt.Errorf("lifecycle: root dir is required")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("lifecycle: create root dir: %w", err)
	}
	return &Store{dir: dir}, nil
}

// Dir 返回根目录。
func (s *Store) Dir() string { return s.dir }

// StatePath 返回状态文件路径。
func (s *Store) StatePath() string { return filepath.Join(s.dir, stateFileName) }

// LockPath 返回单实例锁目录路径。
func (s *Store) LockPath() string { return filepath.Join(s.dir, lockDirName) }

// PayloadDir 返回模拟载荷目录（仅测试/生命周期清理用，不执行真实安装）。
func (s *Store) PayloadDir() string { return filepath.Join(s.dir, payloadDirName) }

// PrivateModeOK 报告权限位是否仅 owner 可读写执行（group/other 无权限）。
func PrivateModeOK(mode os.FileMode) bool {
	return mode.Perm()&0o077 == 0
}

// Load 读取并校验状态文件：
//   - 不存在：返回默认 not_installed；
//   - JSON/schema/状态非法：隔离为 .corrupt.<ns> 并返回默认状态 + ErrStateCorrupt；
//   - 非 Windows 平台权限位非私有：返回默认状态 + ErrInsecurePermissions（fail-closed）。
func (s *Store) Load() (PersistedState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	data, err := os.ReadFile(s.StatePath())
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return NewDefaultState(), nil
		}
		return NewDefaultState(), fmt.Errorf("lifecycle: read state: %w", err)
	}
	if runtime.GOOS != "windows" {
		info, statErr := os.Stat(s.StatePath())
		if statErr != nil {
			return NewDefaultState(), fmt.Errorf("lifecycle: stat state: %w", statErr)
		}
		if !PrivateModeOK(info.Mode()) {
			return NewDefaultState(), fmt.Errorf("%w: %s mode %o", ErrInsecurePermissions, s.StatePath(), info.Mode().Perm())
		}
	}
	var st PersistedState
	if err := json.Unmarshal(data, &st); err != nil {
		q, qerr := s.quarantine()
		if qerr != nil {
			return NewDefaultState(), fmt.Errorf("%w: %v (quarantine failed: %v)", ErrStateCorrupt, err, qerr)
		}
		return NewDefaultState(), fmt.Errorf("%w: %v (quarantined to %s)", ErrStateCorrupt, err, q)
	}
	if err := st.Validate(); err != nil {
		q, qerr := s.quarantine()
		if qerr != nil {
			return NewDefaultState(), fmt.Errorf("%w: %v (quarantine failed: %v)", ErrStateCorrupt, err, qerr)
		}
		return NewDefaultState(), fmt.Errorf("%w: %v (quarantined to %s)", ErrStateCorrupt, err, q)
	}
	return st, nil
}

func (s *Store) quarantine() (string, error) {
	dst := s.StatePath() + ".corrupt." + strconv.FormatInt(time.Now().UnixNano(), 10)
	if err := os.Rename(s.StatePath(), dst); err != nil {
		return "", err
	}
	return dst, nil
}

// Save 校验并以原子写（同目录临时文件 + fsync + rename）写入状态文件（0600）。
func (s *Store) Save(st PersistedState) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	st.SchemaVersion = SchemaVersion
	if err := st.Validate(); err != nil {
		return fmt.Errorf("lifecycle: invalid state: %w", err)
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return fmt.Errorf("lifecycle: marshal state: %w", err)
	}
	if err := atomicWriteFile(s.StatePath(), data, 0o600); err != nil {
		return fmt.Errorf("lifecycle: save state: %w", err)
	}
	return nil
}

// Delete 删除状态文件（不存在不报错）。
func (s *Store) Delete() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.Remove(s.StatePath()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("lifecycle: delete state: %w", err)
	}
	return nil
}

// WritePayloadManifest 写入模拟载荷 manifest（验证/清理用；不执行真实安装）。
func (s *Store) WritePayloadManifest(v VersionInfo, user string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.MkdirAll(s.PayloadDir(), 0o700); err != nil {
		return fmt.Errorf("lifecycle: create payload dir: %w", err)
	}
	manifest := map[string]any{
		"version":          v.Version,
		"contract_version": v.ContractVersion,
		"user":             user,
		"updated_at":       time.Now().UTC().Format(time.RFC3339),
	}
	data, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	if err := atomicWriteFile(filepath.Join(s.PayloadDir(), "manifest.json"), data, 0o600); err != nil {
		return fmt.Errorf("lifecycle: write payload manifest: %w", err)
	}
	return nil
}

// RemovePayload 删除模拟载荷目录（幂等；只删 RootDir/payload 特定目录）。
func (s *Store) RemovePayload() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.RemoveAll(s.PayloadDir()); err != nil {
		return fmt.Errorf("lifecycle: remove payload: %w", err)
	}
	return nil
}

// atomicWriteFile 写入同目录临时文件、Chmod、Sync、Close 后 Rename 覆盖目标。
func atomicWriteFile(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	fail := func(err error) error {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		return fail(err)
	}
	if _, err := tmp.Write(data); err != nil {
		return fail(err)
	}
	if err := tmp.Sync(); err != nil {
		return fail(err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}
