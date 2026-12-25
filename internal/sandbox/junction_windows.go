//go:build windows

package sandbox

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

const (
	fsctlSetReparsePoint    = 0x000900A4
	ioReparseTagMountPoint  = 0xA0000003
	mountPointHeaderBytes   = 16 // REPARSE_DATA_BUFFER 8 + MountPointReparseBuffer 8
)

// ensureDirJunction 在 link 处创建指向 target 的 Windows 目录 junction（无特权要求）。
// 已存在且指向同一 target 时幂等成功；已存在其它 reparse/目录/文件一律 fail-closed。
func ensureDirJunction(link, target string) error {
	link = strings.TrimSpace(link)
	target = strings.TrimSpace(target)
	if link == "" || target == "" {
		return errors.New("sandbox junction: link and target are required")
	}
	linkAbs, err := filepathAbsClean(link)
	if err != nil {
		return errors.New("sandbox junction: link path invalid")
	}
	targetAbs, err := filepathAbsClean(target)
	if err != nil {
		return errors.New("sandbox junction: target path invalid")
	}
	if strings.ContainsAny(linkAbs, "\x00") || strings.ContainsAny(targetAbs, "\x00") {
		return errors.New("sandbox junction: path contains NUL")
	}
	if st, serr := os.Stat(targetAbs); serr != nil || !st.IsDir() {
		return errors.New("sandbox junction: target directory unavailable")
	}
	if _, lerr := os.Lstat(linkAbs); lerr == nil {
		rep, rerr := pathIsReparsePoint(linkAbs)
		if rerr != nil || !rep {
			return errors.New("sandbox junction: link path exists and is not a reparse point")
		}
		realLink, rlerr := ResolveHostRealPath(linkAbs)
		realTarget, rterr := ResolveHostRealPath(targetAbs)
		if rlerr != nil || rterr != nil || !sameResolvedPath(realLink, realTarget) {
			return errors.New("sandbox junction: existing link points elsewhere")
		}
		return nil
	} else if !os.IsNotExist(lerr) {
		return errors.New("sandbox junction: inspect link path failed")
	}
	if err := os.MkdirAll(parentDir(linkAbs), 0o700); err != nil {
		return fmt.Errorf("sandbox junction: mkdir parent: %w", err)
	}
	if err := os.Mkdir(linkAbs, 0o700); err != nil {
		return fmt.Errorf("sandbox junction: mkdir link: %w", err)
	}
	cleanup := func() { _ = os.Remove(linkAbs) }
	if err := setMountPointJunction(linkAbs, targetAbs); err != nil {
		cleanup()
		return err
	}
	return nil
}

func parentDir(p string) string {
	i := strings.LastIndexAny(p, `/\`)
	if i <= 0 {
		return p
	}
	return p[:i]
}

func filepathAbsClean(p string) (string, error) {
	abs, err := filepath.Abs(filepath.Clean(p))
	if err != nil {
		return "", err
	}
	return filepath.Clean(abs), nil
}

func setMountPointJunction(link, target string) error {
	subst := `\??\` + target
	substU16, err := windows.UTF16FromString(subst)
	if err != nil {
		return errors.New("sandbox junction: encode substitute name failed")
	}
	printU16, err := windows.UTF16FromString(target)
	if err != nil {
		return errors.New("sandbox junction: encode print name failed")
	}
	// UTF16FromString 末尾含 NUL；保留 NUL，offset/length 以字节计且不含末尾 NUL。
	substLen := (len(substU16) - 1) * 2
	printLen := (len(printU16) - 1) * 2
	pathBufBytes := (len(substU16) + len(printU16)) * 2
	dataLen := 8 + pathBufBytes
	total := 8 + dataLen
	buf := make([]byte, total)
	binary.LittleEndian.PutUint32(buf[0:4], ioReparseTagMountPoint)
	binary.LittleEndian.PutUint16(buf[4:6], uint16(dataLen))
	binary.LittleEndian.PutUint16(buf[6:8], 0)
	binary.LittleEndian.PutUint16(buf[8:10], 0)
	binary.LittleEndian.PutUint16(buf[10:12], uint16(substLen))
	binary.LittleEndian.PutUint16(buf[12:14], uint16(substLen+2))
	binary.LittleEndian.PutUint16(buf[14:16], uint16(printLen))
	pos := 16
	for _, v := range substU16 {
		binary.LittleEndian.PutUint16(buf[pos:pos+2], v)
		pos += 2
	}
	for _, v := range printU16 {
		binary.LittleEndian.PutUint16(buf[pos:pos+2], v)
		pos += 2
	}
	if pos != total {
		return errors.New("sandbox junction: reparse buffer size mismatch")
	}
	p, err := windows.UTF16PtrFromString(link)
	if err != nil {
		return errors.New("sandbox junction: encode link path failed")
	}
	h, err := windows.CreateFile(p,
		windows.GENERIC_WRITE,
		0,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT,
		0,
	)
	if err != nil {
		return fmt.Errorf("sandbox junction: open link failed: %w", err)
	}
	defer windows.CloseHandle(h)
	var ret uint32
	if err := windows.DeviceIoControl(h, fsctlSetReparsePoint,
		&buf[0], uint32(len(buf)), nil, 0, &ret, nil); err != nil {
		return fmt.Errorf("sandbox junction: set reparse point failed: %w", err)
	}
	return nil
}

// removeDirJunction 删除 link 的 junction 本身，不跟随目标（幂等：不存在返回 nil）。
func removeDirJunction(link string) error {
	link = strings.TrimSpace(link)
	if link == "" {
		return nil
	}
	if _, err := os.Lstat(link); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	rep, rerr := pathIsReparsePoint(link)
	if rerr != nil {
		return rerr
	}
	if !rep {
		return errors.New("sandbox junction: refusing to remove non-reparse path")
	}
	if err := os.Remove(link); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}
