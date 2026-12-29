//go:build !windows

package winwinsta

import (
	"fmt"
	"os"
)

// RunHelper is unsupported outside Windows.
func RunHelper(args []string) int {
	fmt.Fprintln(os.Stderr, "sandbox-winsta-exec: windows only")
	return 2
}
