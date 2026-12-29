//go:build !windows

package doctor

import "context"

// runInPrivateWindowStation is Windows-only; non-Windows always falls back.
func runInPrivateWindowStation(ctx context.Context, name string, args []string, stdin string, env []string, sandboxSID string) (CommandResult, error, bool) {
	return CommandResult{}, nil, false
}
