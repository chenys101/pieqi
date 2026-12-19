package installer

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/chenys101/pieqi/sandboxd/lifecycle"
)

const (
	StateSchemaVersion = 1
	stateFileName      = "installer-state.json"
	versionsDirName    = "versions"
)

type InstallerState string

const (
	InstallerAbsent    InstallerState = "absent"
	InstallerInstalled InstallerState = "installed"
)

var ErrIllegalTransition = errors.New("installer: illegal state transition")

type InstalledFile struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

type VersionRecord struct {
	Version         string          `json:"version"`
	ContractVersion int             `json:"contract_version"`
	Publisher       string          `json:"publisher"`
	Dir             string          `json:"dir"`
	EntryPoint      string          `json:"entry_point"`
	Files           []InstalledFile `json:"files"`
	Thumbprint      string          `json:"thumbprint,omitempty"`
	InstalledAt     time.Time       `json:"installed_at"`
}

type InstallerStateRecord struct {
	SchemaVersion int            `json:"schema_version"`
	State         InstallerState `json:"state"`
	Current       *VersionRecord `json:"current,omitempty"`
	Previous      *VersionRecord `json:"previous,omitempty"`
	SandboxSID    string         `json:"sandbox_sid,omitempty"`
	LastOperation string         `json:"last_operation,omitempty"`
	UpdatedAt     time.Time      `json:"updated_at,omitempty"`
}

func defaultInstallerState() InstallerStateRecord {
	return InstallerStateRecord{SchemaVersion: StateSchemaVersion, State: InstallerAbsent}
}

func (s InstallerStateRecord) Validate() error {
	if s.SchemaVersion != StateSchemaVersion {
		return fmt.Errorf("schema_version %d != %d", s.SchemaVersion, StateSchemaVersion)
	}
	if s.State != InstallerAbsent && s.State != InstallerInstalled {
		return fmt.Errorf("invalid state %q", s.State)
	}
	if s.State == InstallerInstalled && s.Current == nil {
		return errors.New("installed state requires current version")
	}
	if s.State == InstallerAbsent && s.Current != nil {
		return errors.New("absent state must not have current version")
	}
	for _, rec := range []*VersionRecord{s.Current, s.Previous} {
		if rec == nil {
			continue
		}
		if _, err := lifecycle.CompareVersions(rec.Version, rec.Version); err != nil {
			return fmt.Errorf("invalid version %q", rec.Version)
		}
		if rec.ContractVersion < 1 {
			return fmt.Errorf("invalid contract_version %d", rec.ContractVersion)
		}
		if strings.TrimSpace(rec.Dir) == "" || filepath.IsAbs(rec.Dir) || strings.Contains(rec.Dir, "..") {
			return fmt.Errorf("invalid dir %q", rec.Dir)
		}
		if len(rec.Files) == 0 {
			return fmt.Errorf("version %s has no files", rec.Version)
		}
	}
	return nil
}

func statePath(root string) string {
	return filepath.Join(root, stateFileName)
}

func versionsDir(root string) string {
	return filepath.Join(root, versionsDirName)
}

func versionDir(root, version string) string {
	return filepath.Join(versionsDir(root), version)
}

func versionRelDir(version string) string {
	return filepath.ToSlash(filepath.Join(versionsDirName, version))
}

func loadState(osAdapter OSAdapter, root string) (InstallerStateRecord, error) {
	if osAdapter == nil {
		return defaultInstallerState(), ErrSystemMutationDisabled
	}
	data, err := osAdapter.ReadFile(statePath(root))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return defaultInstallerState(), nil
		}
		return defaultInstallerState(), fmt.Errorf("installer: read state: %w", err)
	}
	var st InstallerStateRecord
	if err := json.Unmarshal(data, &st); err != nil {
		return defaultInstallerState(), coded(ErrStateCorrupt, "state_corrupt", statePath(root), "state json invalid", err)
	}
	if err := st.Validate(); err != nil {
		return defaultInstallerState(), coded(ErrStateCorrupt, "state_corrupt", statePath(root), err.Error(), nil)
	}
	return st, nil
}

func saveState(osAdapter OSAdapter, root string, st InstallerStateRecord, now time.Time) error {
	st.SchemaVersion = StateSchemaVersion
	st.UpdatedAt = now.UTC()
	if err := st.Validate(); err != nil {
		return coded(ErrStateCorrupt, "state_invalid", statePath(root), err.Error(), nil)
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	if err := osAdapter.MkdirAll(root, 0o700); err != nil {
		return err
	}
	tmp := statePath(root) + fmt.Sprintf(".tmp-%d", now.UnixNano())
	if err := osAdapter.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	if err := osAdapter.Rename(tmp, statePath(root)); err != nil {
		_ = osAdapter.RemoveAll(tmp)
		return err
	}
	return nil
}

func transitionInstallerState(current InstallerState, operation string) (InstallerState, error) {
	switch operation {
	case "install":
		if current != InstallerAbsent {
			return "", fmt.Errorf("%w: %s + %s", ErrIllegalTransition, current, operation)
		}
		return InstallerInstalled, nil
	case "upgrade", "rollback", "repair":
		if current != InstallerInstalled {
			return "", fmt.Errorf("%w: %s + %s", ErrIllegalTransition, current, operation)
		}
		return InstallerInstalled, nil
	case "uninstall":
		if current != InstallerAbsent && current != InstallerInstalled {
			return "", fmt.Errorf("%w: %s + %s", ErrIllegalTransition, current, operation)
		}
		return InstallerAbsent, nil
	default:
		return "", fmt.Errorf("%w: unknown operation %q", ErrIllegalTransition, operation)
	}
}

func recordPath(root string, rec *VersionRecord, rel string) string {
	return filepath.Join(root, filepath.FromSlash(rec.Dir), filepath.FromSlash(rel))
}

func recordEntryPointPath(root string, rec *VersionRecord) string {
	return recordPath(root, rec, rec.EntryPoint)
}

func recordFromVerified(root string, vb *VerifiedBundle, now time.Time) *VersionRecord {
	files := make([]InstalledFile, 0, len(vb.Manifest.Files))
	for _, f := range vb.Manifest.Files {
		norm, _ := normalizeSHA256(f.SHA256)
		files = append(files, InstalledFile{Path: f.Path, Size: f.Size, SHA256: norm})
	}
	return &VersionRecord{
		Version:         vb.Manifest.Version,
		ContractVersion: vb.Manifest.ContractVersion,
		Publisher:       vb.Manifest.Publisher,
		Dir:             versionRelDir(vb.Manifest.Version),
		EntryPoint:      vb.Manifest.EntryPoint,
		Files:           files,
		Thumbprint:      vb.Signature.Thumbprint,
		InstalledAt:     now.UTC(),
	}
}
