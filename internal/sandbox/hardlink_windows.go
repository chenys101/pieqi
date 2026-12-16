//go:build windows

package sandbox

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	modKernel32HardLink    = windows.NewLazySystemDLL("kernel32.dll")
	procFindFirstFileNameW = modKernel32HardLink.NewProc("FindFirstFileNameW")
	procFindNextFileNameW  = modKernel32HardLink.NewProc("FindNextFileNameW")
)

const maxHardLinkNameUnits = 32768

func defaultInspectHardLinkPlatform(path string) (hardLinkFileInfo, error) {
	clean := filepath.Clean(path)
	p16, err := windows.UTF16PtrFromString(clean)
	if err != nil {
		return hardLinkFileInfo{}, newHardLinkError(ReasonHardLinkInspectFailed, clean, 0, nil, "encode path for hardlink inspection failed (fail-closed)", err)
	}
	h, err := windows.CreateFile(p16, 0,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return hardLinkFileInfo{}, newHardLinkError(ReasonHardLinkInspectFailed, clean, 0, nil, "open path for hardlink inspection failed (fail-closed)", err)
	}
	defer windows.CloseHandle(h)
	var bi windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &bi); err != nil {
		return hardLinkFileInfo{}, newHardLinkError(ReasonHardLinkInspectFailed, clean, 0, nil, "GetFileInformationByHandle failed (fail-closed)", err)
	}
	info := hardLinkFileInfo{
		Path:      clean,
		IsDir:     bi.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0,
		LinkCount: int(bi.NumberOfLinks),
		Identity: FileIdentity{
			VolumeSerial: uint64(bi.VolumeSerialNumber),
			FileID:       uint64(bi.FileIndexHigh)<<32 | uint64(bi.FileIndexLow),
			Valid:        true,
		},
	}
	if info.IsDir {
		// 目录 NumberOfLinks 受子目录影响（含子目录回链），不用于硬链接判定。
		info.LinkCount = 0
		return info, nil
	}
	if info.LinkCount <= 0 {
		return info, newHardLinkError(ReasonHardLinkEnumFailed, clean, info.LinkCount, nil,
			"GetFileInformationByHandle reported invalid hardlink count (fail-closed)", nil)
	}
	if info.LinkCount > 1 {
		aliases, aerr := enumerateHardLinkAliases(clean, info.LinkCount)
		if aerr != nil {
			var hle *HardLinkError
			if errors.As(aerr, &hle) {
				return info, aerr
			}
			return info, newHardLinkError(ReasonHardLinkEnumFailed, clean, info.LinkCount, nil,
				"enumerate hardlink paths failed (fail-closed)", aerr)
		}
		aliases = normalizeHardLinkAliases(aliases)
		if len(aliases) != info.LinkCount {
			return info, newHardLinkError(ReasonHardLinkEnumFailed, clean, info.LinkCount, aliases,
				fmt.Sprintf("enumerated %d hardlink path(s), expected %d (fail-closed)", len(aliases), info.LinkCount), nil)
		}
		info.Aliases = aliases
	}
	return info, nil
}

func defaultEnumerateHardLinkAliases(path string, expected int) ([]string, error) {
	clean := filepath.Clean(path)
	p16, err := windows.UTF16PtrFromString(clean)
	if err != nil {
		return nil, newHardLinkError(ReasonHardLinkEnumFailed, clean, expected, nil, "encode path for FindFirstFileNameW failed", err)
	}
	volBuf := make([]uint16, maxHardLinkNameUnits)
	if err := windows.GetVolumePathName(p16, &volBuf[0], uint32(len(volBuf))); err != nil {
		return nil, newHardLinkError(ReasonHardLinkEnumFailed, clean, expected, nil, "GetVolumePathName failed during hardlink enumeration (fail-closed)", err)
	}
	volumeRoot := windows.UTF16ToString(volBuf)

	buf := make([]uint16, maxHardLinkNameUnits)
	length := uint32(len(buf))
	r1, _, callErr := procFindFirstFileNameW.Call(
		uintptr(unsafe.Pointer(p16)),
		0,
		uintptr(unsafe.Pointer(&length)),
		uintptr(unsafe.Pointer(&buf[0])),
	)
	if r1 == uintptr(windows.InvalidHandle) {
		if callErr == nil || callErr == windows.ERROR_SUCCESS {
			callErr = windows.GetLastError()
		}
		return nil, newHardLinkError(ReasonHardLinkEnumFailed, clean, expected, nil, "FindFirstFileNameW failed (fail-closed)", callErr)
	}
	handle := windows.Handle(r1)
	defer func() { _ = windows.FindClose(handle) }()

	aliases := make([]string, 0, expected)
	appendAlias := func() error {
		if length > uint32(len(buf)) {
			return fmt.Errorf("FindFirstFileNameW returned StringLength=%d exceeding buffer %d", length, len(buf))
		}
		name := windows.UTF16ToString(buf[:length])
		abs, convErr := absolutizeHardLinkName(volumeRoot, name)
		if convErr != nil {
			return convErr
		}
		aliases = append(aliases, abs)
		return nil
	}
	if err := appendAlias(); err != nil {
		return nil, newHardLinkError(ReasonHardLinkEnumFailed, clean, expected, nil, "hardlink name conversion failed (fail-closed)", err)
	}
	for {
		length = uint32(len(buf))
		nr1, _, nextErr := procFindNextFileNameW.Call(
			uintptr(handle),
			uintptr(unsafe.Pointer(&length)),
			uintptr(unsafe.Pointer(&buf[0])),
		)
		if nr1 == 0 {
			if nextErr == nil || nextErr == windows.ERROR_SUCCESS {
				nextErr = windows.GetLastError()
			}
			if nextErr == windows.ERROR_NO_MORE_FILES || nextErr == windows.ERROR_HANDLE_EOF {
				break
			}
			return nil, newHardLinkError(ReasonHardLinkEnumFailed, clean, expected, aliases, "FindNextFileNameW failed (fail-closed)", nextErr)
		}
		if err := appendAlias(); err != nil {
			return nil, newHardLinkError(ReasonHardLinkEnumFailed, clean, expected, aliases, "hardlink name conversion failed (fail-closed)", err)
		}
	}
	aliases = normalizeHardLinkAliases(aliases)
	// 提前校验数量：枚举结果必须与 NumberOfLinks 一致，否则无法确认全部硬链接已枚举。
	if expected > 0 && len(aliases) != expected {
		return aliases, newHardLinkError(ReasonHardLinkEnumFailed, clean, expected, aliases,
			fmt.Sprintf("FindFirstFileNameW enumerated %d path(s), expected %d (fail-closed)", len(aliases), expected), nil)
	}
	return aliases, nil
}

func absolutizeHardLinkName(volumeRoot, name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", fmt.Errorf("empty hardlink name from FindFirstFileNameW")
	}
	if strings.HasPrefix(name, `\\?\`) || strings.HasPrefix(name, `\\.\`) {
		return filepath.Clean(name), nil
	}
	if vol := filepath.VolumeName(name); vol != "" {
		return filepath.Clean(name), nil
	}
	rel := strings.TrimLeft(name, `\/`)
	root := strings.TrimSpace(volumeRoot)
	if root == "" {
		return "", fmt.Errorf("empty volume root for hardlink name %q", name)
	}
	return filepath.Clean(filepath.Join(root, rel)), nil
}
