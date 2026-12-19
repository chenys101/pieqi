//go:build !windows

package sandbox

// fsHandle 非 Windows 占位：不提供同句柄写实现，明确 unsupported（不静默降级）。
type fsHandle struct{}

func (h *fsHandle) Close() error { return nil }

func platformOpenExisting(string, fsAccessLevel, bool) (*fsHandle, error) {
	return nil, errFsUnsupported
}

func platformOpenChild(*fsHandle, string, fsAccessLevel, bool) (*fsHandle, error) {
	return nil, errFsUnsupported
}

func platformCreateDirChild(*fsHandle, string) (*fsHandle, error) {
	return nil, errFsUnsupported
}

func (h *fsHandle) platformFinalPath() (string, error) { return "", errFsUnsupported }

func (h *fsHandle) platformIdentity() (FileIdentity, error) { return FileIdentity{}, errFsUnsupported }

func (h *fsHandle) platformIsReparse() (bool, error) { return false, errFsUnsupported }

func (h *fsHandle) platformIsDir() (bool, error) { return false, errFsUnsupported }

func (h *fsHandle) platformWrite([]byte) error { return errFsUnsupported }

func (h *fsHandle) platformReadAll() ([]byte, error) { return nil, errFsUnsupported }

func (h *fsHandle) platformDelete() error { return errFsUnsupported }

func (h *fsHandle) platformRename(*fsHandle, string, bool) error { return errFsUnsupported }
