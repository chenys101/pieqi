package installer

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/chenys101/pieqi/sandboxd/lifecycle"
)

const (
	// BundleSchemaVersion is the offline bundle manifest schema version.
	BundleSchemaVersion = 1
	manifestFileName    = "manifest.json"
)

// ManifestFile is one payload file entry in the offline bundle manifest.
type ManifestFile struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// Manifest is the offline bundle manifest: version, contract version,
// publisher, entry point and SHA-256 file list.
type Manifest struct {
	SchemaVersion   int            `json:"schema_version"`
	Version         string         `json:"version"`
	ContractVersion int            `json:"contract_version"`
	Publisher       string         `json:"publisher"`
	EntryPoint      string         `json:"entry_point"`
	Files           []ManifestFile `json:"files"`
}

// VerifiedBundle is a fully verified bundle whose file bytes have been read
// and hashed from the (unprivileged) bundle directory.
type VerifiedBundle struct {
	Dir            string
	Manifest       Manifest
	EntryPointPath string
	Files          map[string][]byte
	Signature      SignatureInfo
}

// LoadManifest reads and structurally validates manifest.json in bundleDir.
func LoadManifest(bundleDir string) (Manifest, error) {
	var m Manifest
	manifestPath := filepath.Join(bundleDir, manifestFileName)
	data, err := os.ReadFile(manifestPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return m, coded(ErrBundleInvalid, "bundle_invalid", manifestPath, "manifest missing", err)
		}
		return m, coded(ErrBundleInvalid, "bundle_invalid", manifestPath, "manifest unreadable", err)
	}
	if err := json.Unmarshal(data, &m); err != nil {
		return m, coded(ErrBundleInvalid, "bundle_invalid", manifestPath, "manifest json invalid", err)
	}
	if err := validateManifest(m); err != nil {
		return Manifest{}, err
	}
	return m, nil
}

func validateManifest(m Manifest) error {
	if m.SchemaVersion != BundleSchemaVersion {
		return coded(ErrBundleInvalid, "bundle_invalid", manifestFileName, "unsupported schema_version", nil)
	}
	if strings.TrimSpace(m.Version) == "" {
		return coded(ErrBundleInvalid, "bundle_invalid", manifestFileName, "version missing", nil)
	}
	if _, err := lifecycle.CompareVersions(m.Version, m.Version); err != nil {
		return coded(ErrBundleInvalid, "bundle_invalid", manifestFileName, "version invalid", err)
	}
	if m.ContractVersion < 1 {
		return coded(ErrBundleInvalid, "bundle_invalid", manifestFileName, "contract_version invalid", nil)
	}
	if strings.TrimSpace(m.Publisher) == "" {
		return coded(ErrBundleInvalid, "bundle_invalid", manifestFileName, "publisher missing", nil)
	}
	if strings.TrimSpace(m.EntryPoint) == "" {
		return coded(ErrBundleInvalid, "bundle_invalid", manifestFileName, "entry_point missing", nil)
	}
	if err := validateRelativePath(m.EntryPoint); err != nil {
		return err
	}
	if len(m.Files) == 0 {
		return coded(ErrBundleInvalid, "bundle_invalid", manifestFileName, "files list empty", nil)
	}
	seen := make(map[string]bool, len(m.Files))
	entryFound := false
	for _, f := range m.Files {
		if err := validateRelativePath(f.Path); err != nil {
			return err
		}
		key := strings.ToLower(f.Path)
		if seen[key] {
			return coded(ErrBundleInvalid, "bundle_invalid", f.Path, "duplicate file entry", nil)
		}
		seen[key] = true
		if f.Size < 0 {
			return coded(ErrBundleInvalid, "bundle_invalid", f.Path, "negative size", nil)
		}
		if _, err := normalizeSHA256(f.SHA256); err != nil {
			return coded(ErrBundleInvalid, "bundle_invalid", f.Path, "invalid sha256", err)
		}
		if strings.EqualFold(f.Path, m.EntryPoint) {
			entryFound = true
		}
	}
	if !entryFound {
		return coded(ErrBundleInvalid, "bundle_invalid", m.EntryPoint, "entry_point not listed in files", nil)
	}
	return nil
}

func validateRelativePath(p string) error {
	if p == "" || strings.Contains(p, "\\") || strings.Contains(p, ":") || strings.HasPrefix(p, "/") {
		return coded(ErrBundleInvalid, "bundle_invalid", p, "path must be relative slash path", nil)
	}
	clean := filepath.ToSlash(filepath.Clean(p))
	if clean != p || clean == "." || clean == ".." || strings.HasPrefix(clean, "../") || strings.Contains(clean, "/../") {
		return coded(ErrBundleInvalid, "bundle_invalid", p, "path traversal rejected", nil)
	}
	return nil
}

func normalizeSHA256(s string) (string, error) {
	v := strings.TrimSpace(s)
	if len(v) >= 7 && strings.EqualFold(v[:7], "sha256:") {
		v = v[7:]
	}
	v = strings.ToLower(strings.TrimSpace(v))
	if len(v) != 64 {
		return "", errors.New("sha256 must be 64 hex characters")
	}
	if _, err := hex.DecodeString(v); err != nil {
		return "", err
	}
	return v, nil
}

// VerifyBundle performs the offline fail-closed preflight: manifest schema,
// file list SHA-256/size verification, Authenticode signature verification on
// the entry point, and publisher pin/signer match.
func VerifyBundle(ctx context.Context, bundleDir string, verifier AuthenticodeVerifier, policy SigningPolicy) (*VerifiedBundle, error) {
	if strings.TrimSpace(bundleDir) == "" {
		return nil, coded(ErrBundleInvalid, "bundle_invalid", "", "bundle dir required", nil)
	}
	m, err := LoadManifest(bundleDir)
	if err != nil {
		return nil, err
	}
	files := make(map[string][]byte, len(m.Files))
	for _, entry := range m.Files {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		full := filepath.Join(bundleDir, filepath.FromSlash(entry.Path))
		data, readErr := os.ReadFile(full)
		if readErr != nil {
			return nil, coded(ErrHashMismatch, "hash_mismatch", entry.Path, "payload file missing or unreadable", readErr)
		}
		if int64(len(data)) != entry.Size {
			return nil, coded(ErrHashMismatch, "hash_mismatch", entry.Path, "size mismatch", nil)
		}
		want, _ := normalizeSHA256(entry.SHA256)
		sum := sha256.Sum256(data)
		got := hex.EncodeToString(sum[:])
		if got != want {
			return nil, coded(ErrHashMismatch, "hash_mismatch", entry.Path, "sha256 mismatch", nil)
		}
		files[entry.Path] = data
	}
	entryPath := filepath.Join(bundleDir, filepath.FromSlash(m.EntryPoint))
	info, err := VerifySignature(ctx, verifier, entryPath, policy)
	if err != nil {
		return nil, err
	}
	if err := ValidatePublisherPin(m.Publisher, info.Publisher, policy); err != nil {
		return nil, err
	}
	return &VerifiedBundle{
		Dir:            bundleDir,
		Manifest:       m,
		EntryPointPath: entryPath,
		Files:          files,
		Signature:      info,
	}, nil
}
