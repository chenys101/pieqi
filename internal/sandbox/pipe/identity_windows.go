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
		if ct, ok := processCreationTime(pe.ProcessID); ok {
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
