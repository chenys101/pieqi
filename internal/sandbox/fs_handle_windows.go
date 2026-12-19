//go:build windows

package sandbox

import (
	"bytes"
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	accessDeleteRight = 0x00010000 // DELETE
)

type fsHandle struct {
	h      windows.Handle
	closed bool
}

func (h *fsHandle) Close() error {
	if h == nil || h.closed || h.h == 0 || h.h == windows.InvalidHandle {
		return nil
	}
	h.closed = true
	hh := h.h
	h.h = 0
	return windows.CloseHandle(hh)
}

func flagsForAccess(access fsAccessLevel) uint32 {
	switch access {
	case fsAccessRead:
		return windows.FILE_GENERIC_READ
	case fsAccessWrite:
		return windows.FILE_GENERIC_READ | windows.FILE_GENERIC_WRITE
	case fsAccessDelete:
		return accessDeleteRight | windows.FILE_READ_ATTRIBUTES | windows.SYNCHRONIZE
	case fsAccessDir:
		return windows.FILE_GENERIC_READ | windows.FILE_GENERIC_WRITE
	default:
		return 0
	}
}

// platformOpenExisting 以 FILE_FLAG_OPEN_REPARSE_POINT 打开已存在路径（不跟随末尾 reparse）。
func platformOpenExisting(path string, access fsAccessLevel, isDir bool) (*fsHandle, error) {
	p16, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	flags := uint32(windows.FILE_FLAG_OPEN_REPARSE_POINT | windows.FILE_FLAG_BACKUP_SEMANTICS)
	_ = isDir
	h, err := windows.CreateFile(p16, flagsForAccess(access),
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, flags, 0)
	if err != nil {
		return nil, err
	}
	return &fsHandle{h: h}, nil
}

// platformOpenChild 以父目录句柄为根，用 NtCreateFile 相对打开/创建子项（同句柄语义）。
func platformOpenChild(parent *fsHandle, name string, access fsAccessLevel, create bool) (*fsHandle, error) {
	if parent == nil || parent.closed || parent.h == 0 {
		return nil, fmt.Errorf("sandbox: invalid parent handle")
	}
	if !validSingleChildName(name) {
		return nil, fmt.Errorf("sandbox: invalid child name %q", name)
	}
	ntName, err := windows.NewNTUnicodeString(name)
	if err != nil {
		return nil, err
	}
	oa := &windows.OBJECT_ATTRIBUTES{
		RootDirectory: parent.h,
		ObjectName:    ntName,
	}
	oa.Length = uint32(unsafe.Sizeof(*oa))
	var iosb windows.IO_STATUS_BLOCK
	var allocSize int64
	disposition := uint32(windows.FILE_OPEN)
	options := uint32(windows.FILE_OPEN_REPARSE_POINT | windows.FILE_SYNCHRONOUS_IO_NONALERT)
	if create {
		disposition = windows.FILE_CREATE
		options |= windows.FILE_NON_DIRECTORY_FILE
	}
	var h windows.Handle
	err = windows.NtCreateFile(&h, flagsForAccess(access), oa, &iosb, &allocSize, 0,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		disposition, options, 0, 0)
	if err != nil {
		return nil, err
	}
	if h == 0 || h == windows.InvalidHandle {
		return nil, fmt.Errorf("sandbox: NtCreateFile returned invalid handle for %q", name)
	}
	return &fsHandle{h: h}, nil
}

// platformCreateDirChild 以父目录句柄为根用 NtCreateFile 创建子目录（FILE_CREATE + FILE_DIRECTORY_FILE）。
func platformCreateDirChild(parent *fsHandle, name string) (*fsHandle, error) {
	if parent == nil || parent.closed || parent.h == 0 {
		return nil, fmt.Errorf("sandbox: invalid parent handle")
	}
	if !validSingleChildName(name) {
		return nil, fmt.Errorf("sandbox: invalid child name %q", name)
	}
	ntName, err := windows.NewNTUnicodeString(name)
	if err != nil {
		return nil, err
	}
	oa := &windows.OBJECT_ATTRIBUTES{
		RootDirectory: parent.h,
		ObjectName:    ntName,
	}
	oa.Length = uint32(unsafe.Sizeof(*oa))
	var iosb windows.IO_STATUS_BLOCK
	var allocSize int64
	options := uint32(windows.FILE_OPEN_REPARSE_POINT | windows.FILE_SYNCHRONOUS_IO_NONALERT | windows.FILE_DIRECTORY_FILE)
	var h windows.Handle
	err = windows.NtCreateFile(&h, flagsForAccess(fsAccessDir), oa, &iosb, &allocSize, 0,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		windows.FILE_CREATE, options, 0, 0)
	if err != nil {
		return nil, err
	}
	if h == 0 || h == windows.InvalidHandle {
		return nil, fmt.Errorf("sandbox: NtCreateFile returned invalid directory handle for %q", name)
	}
	return &fsHandle{h: h}, nil
}

func (h *fsHandle) platformFinalPath() (string, error) {
	if h == nil || h.closed {
		return "", fmt.Errorf("sandbox: handle is closed")
	}
	return finalPathByHandle(h.h)
}

func (h *fsHandle) platformIdentity() (FileIdentity, error) {
	if h == nil || h.closed {
		return FileIdentity{}, fmt.Errorf("sandbox: handle is closed")
	}
	return fileIdentityFromHandle(h.h)
}

func (h *fsHandle) platformAttributes() (uint32, error) {
	if h == nil || h.closed {
		return 0, fmt.Errorf("sandbox: handle is closed")
	}
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h.h, &info); err != nil {
		return 0, err
	}
	return info.FileAttributes, nil
}

func (h *fsHandle) platformIsReparse() (bool, error) {
	attrs, err := h.platformAttributes()
	if err != nil {
		return false, err
	}
	return attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0, nil
}

func (h *fsHandle) platformIsDir() (bool, error) {
	attrs, err := h.platformAttributes()
	if err != nil {
		return false, err
	}
	return attrs&windows.FILE_ATTRIBUTE_DIRECTORY != 0, nil
}

func (h *fsHandle) platformWrite(data []byte) error {
	if h == nil || h.closed {
		return fmt.Errorf("sandbox: handle is closed")
	}
	if _, err := windows.SetFilePointer(h.h, 0, nil, windows.FILE_BEGIN); err != nil {
		return err
	}
	if err := windows.SetEndOfFile(h.h); err != nil {
		return err
	}
	remaining := data
	for len(remaining) > 0 {
		var written uint32
		if err := windows.WriteFile(h.h, remaining, &written, nil); err != nil {
			return err
		}
		if written == 0 {
			return fmt.Errorf("sandbox: WriteFile wrote zero bytes")
		}
		remaining = remaining[written:]
	}
	return windows.FlushFileBuffers(h.h)
}

func (h *fsHandle) platformReadAll() ([]byte, error) {
	if h == nil || h.closed || h.h == 0 || h.h == windows.InvalidHandle {
		return nil, fmt.Errorf("sandbox: handle is closed")
	}
	var out bytes.Buffer
	buf := make([]byte, 64*1024)
	for {
		var n uint32
		err := windows.ReadFile(h.h, buf, &n, nil)
		if n > 0 {
			out.Write(buf[:n])
		}
		if err != nil {
			if err == windows.ERROR_HANDLE_EOF || err == windows.ERROR_BROKEN_PIPE {
				break
			}
			return nil, err
		}
		if n == 0 {
			break
		}
	}
	return out.Bytes(), nil
}

func (h *fsHandle) platformDelete() error {
	if h == nil || h.closed {
		return fmt.Errorf("sandbox: handle is closed")
	}
	var del byte = 1
	return windows.SetFileInformationByHandle(h.h, windows.FileDispositionInfo, &del, 1)
}

type ntFileRenameInfo struct {
	ReplaceIfExists uint32
	RootDirectory   windows.Handle
	FileNameLength  uint32
	FileName        [1]uint16
}

func (h *fsHandle) platformRename(parent *fsHandle, newName string, replace bool) error {
	if h == nil || h.closed {
		return fmt.Errorf("sandbox: handle is closed")
	}
	if parent == nil || parent.closed || parent.h == 0 {
		return fmt.Errorf("sandbox: invalid destination parent handle")
	}
	if !validSingleChildName(newName) {
		return fmt.Errorf("sandbox: invalid destination child name %q", newName)
	}
	utf16Name, err := windows.UTF16FromString(newName)
	if err != nil {
		return err
	}
	if len(utf16Name) <= 1 {
		return fmt.Errorf("sandbox: empty destination name")
	}
	nameCount := len(utf16Name) - 1
	nameLen := nameCount * 2
	var dummy ntFileRenameInfo
	size := int(unsafe.Offsetof(dummy.FileName)) + nameLen
	buf := make([]byte, size)
	info := (*ntFileRenameInfo)(unsafe.Pointer(&buf[0]))
	info.RootDirectory = parent.h
	if replace {
		info.ReplaceIfExists = windows.FILE_RENAME_REPLACE_IF_EXISTS
	}
	info.FileNameLength = uint32(nameLen)
	dst := unsafe.Slice(&info.FileName[0], nameCount)
	copy(dst, utf16Name[:nameCount])
	var iosb windows.IO_STATUS_BLOCK
	return windows.NtSetInformationFile(h.h, &iosb, &buf[0], uint32(size), windows.FileRenameInformation)
}
