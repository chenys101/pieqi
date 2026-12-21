//go:build !windows

package doctor

// Token-probe staging ACL hardening is Windows-only; the real probes already
// reject non-Windows platforms before staging runs.
func hardenStageDir(path, sandboxSID string) error  { return nil }
func hardenStageFile(path, sandboxSID string) error { return nil }
