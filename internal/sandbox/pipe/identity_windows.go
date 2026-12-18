//go:build windows

package pipe

import (
	"errors"
	"fmt"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

type winProcessSnapshot struct {
	procs map[uint32]ProcessNode
}

func (s *winProcessSnapshot) Process(pid uint32) (ProcessNode, bool) {
	n, ok := s.procs[pid]
	return n, ok
}

// NewProcessSnapshot captures the current process list (Toolhelp32) with
// kernel creation timestamps (GetProcessTimes, the same timestamp exposed by
// CIM Win32_Process.CreationDate) for ancestry / PID-reuse checks.
func NewProcessSnapshot() (ProcessSnapshot, error) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, fmt.Errorf("pipe: CreateToolhelp32Snapshot: %w", err)
	}
	defer windows.CloseHandle(snap)

	// NtQuerySystemInformation returns kernel creation timestamps for every
	// process without opening a process handle, so sandbox-account processes
	// (cmd.exe / srt-win runner) are readable from a non-elevated host too.
	// This is the same kernel timestamp exposed by CIM Win32_Process.CreationDate.
	creationTimes := systemProcessCreationTimes()

	procs := make(map[uint32]ProcessNode)
	var pe windows.ProcessEntry32
	pe.Size = uint32(unsafe.Sizeof(pe))
	if err := windows.Process32First(snap, &pe); err != nil {
		return nil, fmt.Errorf("pipe: Process32First: %w", err)
	}
	for {
		node := ProcessNode{
			PID:  pe.ProcessID,
			PPID: pe.ParentProcessID,
			Name: syscall.UTF16ToString(pe.ExeFile[:]),
		}
		if ct, ok := creationTimes[node.PID]; ok {
			node.CreationTime = ct
		} else if ct, ok := processCreationTime(node.PID); ok {
			node.CreationTime = ct
		}
		procs[node.PID] = node
		if err := windows.Process32Next(snap, &pe); err != nil {
			if errors.Is(err, windows.ERROR_NO_MORE_FILES) {
				break
			}
			return nil, fmt.Errorf("pipe: Process32Next: %w", err)
		}
	}
	return &winProcessSnapshot{procs: procs}, nil
}

func processCreationTime(pid uint32) (time.Time, bool) {
	if pid == 0 {
		return time.Time{}, false
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return time.Time{}, false
	}
	defer windows.CloseHandle(h)
	var creation, exit, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(h, &creation, &exit, &kernel, &user); err != nil {
		return time.Time{}, false
	}
	return time.Unix(0, creation.Nanoseconds()), true
}

var (
	modNtdll                     = syscall.NewLazyDLL("ntdll.dll")
	procNtQuerySystemInformation = modNtdll.NewProc("NtQuerySystemInformation")
)

const (
	systemProcessInformationClass = 5
	statusInfoLengthMismatch      = uintptr(0xC0000004)
)

// systemProcessInformation mirrors the 64-bit SYSTEM_PROCESS_INFORMATION
// prefix needed for PID/PPID/CreateTime/ImageName.
type systemProcessInformation struct {
	NextEntryOffset              uint32
	NumberOfThreads              uint32
	WorkingSetPrivateSize        int64
	HardFaultCount               uint32
	NumberOfThreadsHighWatermark uint32
	CycleTime                    uint64
	CreateTime                   int64
	UserTime                     int64
	KernelTime                   int64
	ImageName                    struct {
		Length        uint16
		MaximumLength uint16
		Buffer        *uint16
	}
	BasePriority                 int32
	_                            uint32
	UniqueProcessId              uintptr
	InheritedFromUniqueProcessId uintptr
}

func systemProcessCreationTimes() map[uint32]time.Time {
	out := make(map[uint32]time.Time)
	size := uint32(1 << 20)
	for attempt := 0; attempt < 6; attempt++ {
		buf := make([]byte, size)
		var retLen uint32
		r1, _, _ := procNtQuerySystemInformation.Call(
			uintptr(systemProcessInformationClass),
			uintptr(unsafe.Pointer(&buf[0])),
			uintptr(len(buf)),
			uintptr(unsafe.Pointer(&retLen)),
		)
		if r1 == statusInfoLengthMismatch {
			if retLen > size {
				size = retLen + 64*1024
			} else {
				size *= 2
			}
			continue
		}
		if r1 != 0 {
			return out
		}
		offset := uintptr(0)
		for {
			if offset+unsafe.Sizeof(systemProcessInformation{}) > uintptr(len(buf)) {
				break
			}
			info := (*systemProcessInformation)(unsafe.Pointer(&buf[offset]))
			pid := uint32(info.UniqueProcessId)
			if pid != 0 && info.CreateTime != 0 {
				ft := windows.Filetime{
					LowDateTime:  uint32(uint64(info.CreateTime) & 0xffffffff),
					HighDateTime: uint32(uint64(info.CreateTime) >> 32),
				}
				out[pid] = time.Unix(0, ft.Nanoseconds())
			}
			if info.NextEntryOffset == 0 {
				break
			}
			offset += uintptr(info.NextEntryOffset)
		}
		return out
	}
	return out
}
