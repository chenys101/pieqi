package installer

import (
	"fmt"
	"path/filepath"
	"strings"
)

type FilePlan struct {
	RelativePath string `json:"relative_path"`
	Path         string `json:"path"`
	Size         int64  `json:"size"`
	SHA256       string `json:"sha256"`
}

type LayoutPlan struct {
	RootDir     string     `json:"root_dir"`
	VersionsDir string     `json:"versions_dir"`
	VersionDir  string     `json:"version_dir"`
	StatePath   string     `json:"state_path"`
	Directories []string   `json:"directories"`
	Files       []FilePlan `json:"files"`
	ACLs        []ACLPlan  `json:"acls"`
}

// BuildACLPlan builds the per-path ACL plan: current user full control and
// the sandbox account SID explicitly denied access to the host-private tree.
func BuildACLPlan(path, user, sandboxSID string, isDir bool) ACLPlan {
	if strings.TrimSpace(user) == "" {
		user = "<current-user>"
	}
	if strings.TrimSpace(sandboxSID) == "" {
		sandboxSID = "<pending-sandbox-sid>"
	}
	return ACLPlan{
		Path: path,
		Entries: []ACLEntry{
			{Principal: user, Type: "allow", Rights: []string{"read", "write", "execute", "delete"}, Inherit: isDir},
			{Principal: sandboxSID, Type: "deny", Rights: []string{"read", "write", "execute", "delete"}, Inherit: isDir},
		},
	}
}

// BuildLayoutPlan computes the per-user layout and ACL plan for one version.
func BuildLayoutPlan(root, version, user, sandboxSID string, manifest Manifest) (LayoutPlan, error) {
	if strings.TrimSpace(root) == "" {
		return LayoutPlan{}, fmt.Errorf("installer: install root required")
	}
	if err := validateRelativePath(manifest.EntryPoint); err != nil {
		return LayoutPlan{}, err
	}
	plan := LayoutPlan{
		RootDir:     root,
		VersionsDir: versionsDir(root),
		VersionDir:  versionDir(root, version),
		StatePath:   statePath(root),
		Directories: []string{root, versionsDir(root), versionDir(root, version)},
	}
	for _, d := range plan.Directories {
		plan.ACLs = append(plan.ACLs, BuildACLPlan(d, user, sandboxSID, true))
	}
	for _, f := range manifest.Files {
		if err := validateRelativePath(f.Path); err != nil {
			return LayoutPlan{}, err
		}
		norm, _ := normalizeSHA256(f.SHA256)
		full := filepath.Join(plan.VersionDir, filepath.FromSlash(f.Path))
		plan.Files = append(plan.Files, FilePlan{
			RelativePath: f.Path,
			Path:         full,
			Size:         f.Size,
			SHA256:       norm,
		})
		plan.ACLs = append(plan.ACLs, BuildACLPlan(full, user, sandboxSID, false))
	}
	return plan, nil
}
