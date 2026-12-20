package doctor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// CacheStore is the pluggable doctor result cache backend.
type CacheStore interface {
	Load(ctx context.Context) ([]byte, error)
	Save(ctx context.Context, data []byte) error
	Delete(ctx context.Context) error
}

// MemoryCache is an in-memory CacheStore for tests.
type MemoryCache struct {
	mu          sync.Mutex
	data        []byte
	loadErr     error
	saveErr     error
	deleteErr   error
	loadCalls   int
	saveCalls   int
	deleteCalls int
}

// NewMemoryCache returns an empty memory cache.
func NewMemoryCache() *MemoryCache { return &MemoryCache{} }

// SetData seeds raw cache bytes.
func (m *MemoryCache) SetData(b []byte) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.data = append([]byte(nil), b...)
}

// Data returns a copy of current cache bytes.
func (m *MemoryCache) Data() []byte {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]byte(nil), m.data...)
}

// SetLoadErr injects a load error (nil clears).
func (m *MemoryCache) SetLoadErr(err error) { m.mu.Lock(); m.loadErr = err; m.mu.Unlock() }

// SetSaveErr injects a save error (nil clears).
func (m *MemoryCache) SetSaveErr(err error) { m.mu.Lock(); m.saveErr = err; m.mu.Unlock() }

// SetDeleteErr injects a delete error (nil clears).
func (m *MemoryCache) SetDeleteErr(err error) { m.mu.Lock(); m.deleteErr = err; m.mu.Unlock() }

// Calls returns (load, save, delete) call counts.
func (m *MemoryCache) Calls() (int, int, int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.loadCalls, m.saveCalls, m.deleteCalls
}

// Load implements CacheStore.
func (m *MemoryCache) Load(ctx context.Context) ([]byte, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.loadCalls++
	if m.loadErr != nil {
		return nil, m.loadErr
	}
	return append([]byte(nil), m.data...), nil
}

// Save implements CacheStore.
func (m *MemoryCache) Save(ctx context.Context, data []byte) error {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.saveCalls++
	if m.saveErr != nil {
		return m.saveErr
	}
	m.data = append([]byte(nil), data...)
	return nil
}

// Delete implements CacheStore.
func (m *MemoryCache) Delete(ctx context.Context) error {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.deleteCalls++
	if m.deleteErr != nil {
		return m.deleteErr
	}
	m.data = nil
	return nil
}

// FileCache stores one cache envelope file atomically (temp file + rename).
type FileCache struct {
	Path string
}

// NewFileCache returns a file-backed cache at path.
func NewFileCache(path string) *FileCache { return &FileCache{Path: path} }

// Load implements CacheStore. Missing file is a cache miss (nil, nil).
func (f *FileCache) Load(ctx context.Context) ([]byte, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	b, err := os.ReadFile(f.Path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return b, nil
}

// Save implements CacheStore atomically with private permissions.
func (f *FileCache) Save(ctx context.Context, data []byte) error {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	dir := filepath.Dir(f.Path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".doctor-cache-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	_ = os.Chmod(tmpName, 0o600)
	if err := os.Rename(tmpName, f.Path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// Delete implements CacheStore.
func (f *FileCache) Delete(ctx context.Context) error {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	err := os.Remove(f.Path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// CacheEnvelope is the versioned, fingerprinted cache file schema.
type CacheEnvelope struct {
	SchemaVersion   int       `json:"schema_version"`
	Fingerprint     string    `json:"fingerprint"`
	DoctorVersion   string    `json:"doctor_version"`
	ContractVersion int       `json:"contract_version"`
	Backend         string    `json:"backend,omitempty"`
	BackendVersion  string    `json:"backend_version,omitempty"`
	PolicyVersion   string    `json:"policy_version,omitempty"`
	TTLSeconds      int64     `json:"ttl_seconds"`
	CheckedAt       time.Time `json:"checked_at"`
	WrittenAt       time.Time `json:"written_at"`
	ExpiresAt       time.Time `json:"expires_at"`
	Report          Report    `json:"report"`
}

func decodeStrictJSON(data []byte, out any) error {
	if len(bytes.TrimSpace(data)) == 0 {
		return errors.New("empty JSON")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(out); err != nil {
		return err
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		if err == nil {
			return errors.New("trailing JSON data")
		}
		return err
	}
	return nil
}

func encodeCacheEnvelope(env CacheEnvelope) ([]byte, error) {
	return json.MarshalIndent(env, "", "  ")
}

// validateCacheEnvelope enforces TTL, version, fingerprint, clock rollback and
// fail-closed rejection rules. It returns an empty reason when the entry is
// fresh and safe to serve.
func validateCacheEnvelope(env CacheEnvelope, now time.Time, fp string,
	doctorVersion string, contractVersion int, backend, backendVersion, policyVersion string,
	cfgTTL time.Duration) string {
	if env.SchemaVersion != DoctorSchemaVersion {
		return "schema_mismatch"
	}
	if env.Fingerprint == "" || env.Fingerprint != fp {
		return "fingerprint_mismatch"
	}
	if env.DoctorVersion != doctorVersion || env.ContractVersion != contractVersion ||
		env.Backend != backend || env.BackendVersion != backendVersion ||
		env.PolicyVersion != policyVersion {
		return "version_mismatch"
	}
	rep := env.Report
	if rep.DoctorVersion != doctorVersion || rep.ContractVersion != contractVersion ||
		rep.Backend != backend || rep.BackendVersion != backendVersion ||
		rep.PolicyVersion != policyVersion {
		return "version_mismatch"
	}
	if env.CheckedAt.IsZero() || env.WrittenAt.IsZero() || env.ExpiresAt.IsZero() ||
		rep.CheckedAt.IsZero() || rep.StartedAt.IsZero() {
		return "corrupt"
	}
	if !env.CheckedAt.Equal(rep.CheckedAt) || env.WrittenAt.Before(env.CheckedAt) {
		return "corrupt"
	}
	if env.TTLSeconds <= 0 || time.Duration(env.TTLSeconds)*time.Second > MaxCacheTTL {
		return "ttl_invalid"
	}
	entryTTL := time.Duration(env.TTLSeconds) * time.Second
	if entryTTL != cfgTTL {
		return "ttl_changed"
	}
	if !env.ExpiresAt.Equal(env.CheckedAt.Add(entryTTL)) {
		return "corrupt"
	}
	if rep.Canceled || rep.Health != HealthHealthy || rep.Summary.RequiredFailed != 0 ||
		len(rep.Checks) == 0 {
		return "unhealthy_cached"
	}
	// Clock rollback: cache was written/checked in the future relative to now.
	if now.Before(env.WrittenAt) || now.Before(env.CheckedAt) {
		return "clock_rollback"
	}
	if !now.Before(env.ExpiresAt) || !now.Before(env.CheckedAt.Add(cfgTTL)) {
		return "stale"
	}
	return ""
}

func cacheAgeMS(now, checkedAt time.Time) int64 {
	if now.Before(checkedAt) {
		return 0
	}
	return now.Sub(checkedAt).Milliseconds()
}

func buildCacheEnvelope(rep Report, fp string, written time.Time, ttl time.Duration) CacheEnvelope {
	return CacheEnvelope{
		SchemaVersion:   DoctorSchemaVersion,
		Fingerprint:     fp,
		DoctorVersion:   rep.DoctorVersion,
		ContractVersion: rep.ContractVersion,
		Backend:         rep.Backend,
		BackendVersion:  rep.BackendVersion,
		PolicyVersion:   rep.PolicyVersion,
		TTLSeconds:      int64(ttl / time.Second),
		CheckedAt:       rep.CheckedAt,
		WrittenAt:       written,
		ExpiresAt:       rep.CheckedAt.Add(ttl),
		Report:          rep,
	}
}
