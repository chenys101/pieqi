//go:build windows

package trust

import (
	"encoding/binary"
	"errors"

	"golang.org/x/sys/windows"
)

type platformSrtRegistryReader struct{}

// NewPlatformSrtRegistryReader returns the machine-level registry contract
// reader (explicit 64-bit view on Windows). Setup/doctor wiring uses it to
// share the same read semantics as the resolver.
func NewPlatformSrtRegistryReader() SrtRegistryReader { return platformSrtRegistryReader{} }

// ReadSrtContract reads HKLM\SOFTWARE\pieqi\srt using the explicit 64-bit
// registry view (KEY_WOW64_64KEY). It only reads; it never writes or creates
// keys.
func (platformSrtRegistryReader) ReadSrtContract() (SrtContract, bool, error) {
	subkey, err := windows.UTF16PtrFromString(SrtRegistrySubkey)
	if err != nil {
		return SrtContract{}, true, &ResolverError{
			Code:   ResolverCodeContractInvalid,
			Reason: "srt registry key name is invalid",
		}
	}
	var h windows.Handle
	if err := windows.RegOpenKeyEx(
		windows.HKEY_LOCAL_MACHINE,
		subkey,
		0,
		windows.KEY_READ|windows.KEY_WOW64_64KEY,
		&h,
	); err != nil {
		if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || errors.Is(err, windows.ERROR_PATH_NOT_FOUND) {
			return SrtContract{}, false, nil
		}
		return SrtContract{}, true, err
	}
	defer func() { _ = windows.RegCloseKey(h) }()

	var c SrtContract
	schema, err := regReadDWORD(h, "Schema")
	if err != nil {
		return SrtContract{}, true, err
	}
	c.Schema = schema
	complete, err := regReadDWORD(h, "Complete")
	if err != nil {
		return SrtContract{}, true, err
	}
	c.Complete = complete
	installPath, err := regReadString(h, "InstallPath")
	if err != nil {
		return SrtContract{}, true, err
	}
	c.InstallPath = installPath
	version, err := regReadString(h, "Version")
	if err != nil {
		return SrtContract{}, true, err
	}
	c.Version = version
	exeSHA, err := regReadString(h, "ExeSHA256")
	if err != nil {
		return SrtContract{}, true, err
	}
	c.ExeSHA256 = exeSHA
	return c, true, nil
}

func regReadDWORD(h windows.Handle, name string) (uint32, error) {
	namePtr, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return 0, &ResolverError{Code: ResolverCodeContractInvalid, Reason: "registry value name is invalid"}
	}
	var typ uint32
	var buf [4]byte
	size := uint32(len(buf))
	err = windows.RegQueryValueEx(h, namePtr, nil, &typ, &buf[0], &size)
	if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if typ != windows.REG_DWORD || size != 4 {
		return 0, &ResolverError{
			Code:   ResolverCodeContractInvalid,
			Reason: "registry DWORD value has an invalid type",
		}
	}
	return binary.LittleEndian.Uint32(buf[:]), nil
}

func regReadString(h windows.Handle, name string) (string, error) {
	namePtr, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return "", &ResolverError{Code: ResolverCodeContractInvalid, Reason: "registry value name is invalid"}
	}
	var typ uint32
	var size uint32
	err = windows.RegQueryValueEx(h, namePtr, nil, &typ, nil, &size)
	if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if typ != windows.REG_SZ {
		return "", &ResolverError{
			Code:   ResolverCodeContractInvalid,
			Reason: "registry string value has an invalid type",
		}
	}
	if size == 0 {
		return "", nil
	}
	if size > 1<<20 {
		return "", &ResolverError{
			Code:   ResolverCodeContractInvalid,
			Reason: "registry string value is too large",
		}
	}
	buf := make([]byte, size)
	if err := windows.RegQueryValueEx(h, namePtr, nil, &typ, &buf[0], &size); err != nil {
		return "", err
	}
	u16 := make([]uint16, 0, size/2)
	for i := 0; i+1 < int(size); i += 2 {
		v := uint16(buf[i]) | uint16(buf[i+1])<<8
		if v == 0 {
			break
		}
		u16 = append(u16, v)
	}
	return windows.UTF16ToString(u16), nil
}
