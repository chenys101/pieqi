package sandbox

import "os"

func writeTestFile(path, content string) error {
	return os.WriteFile(path, []byte(content), 0o600)
}

func ensureTestDir(path string) error {
	return os.MkdirAll(path, 0o755)
}
