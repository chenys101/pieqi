package installer

import "path/filepath"

// baseName keeps error messages free of directory/user path details.
func baseName(path string) string {
	if path == "" {
		return ""
	}
	return filepath.Base(path)
}
