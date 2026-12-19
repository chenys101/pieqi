//go:build windows

package pipe

import (
	"fmt"
	"time"

	"golang.org/x/sys/windows"
)

const (
	killTreeWait     = 3 * time.Second
	killTreePoll     = 20 * time.Millisecond
	killTreeExitCode = 1
)

func sameCreation(a, b time.Time) bool {
	if a.IsZero() || b.IsZero() {
		return a.Equal(b)
	}
	return a.Equal(b)
}

func terminateIfSame(pid uint32, expected time.Time) {
	h, err := windows.OpenProcess(windows.PROCESS_TERMINATE|windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return
	}
	defer windows.CloseHandle(h)
	if !expected.IsZero() {
		var c, e, k, u windows.Filetime
		if err := windows.GetProcessTimes(h, &c, &e, &k, &u); err != nil {
			return
		}
		ct := time.Unix(0, c.Nanoseconds())
		if !sameCreation(ct, expected) {
			return // PID reused; do not terminate an unrelated process
		}
	}
	_ = windows.TerminateProcess(h, uint32(killTreeExitCode))
}

func collectTree(procs map[uint32]ProcessNode, root uint32, out map[uint32]time.Time) {
	children := make(map[uint32][]uint32)
	for pid, n := range procs {
		children[n.PPID] = append(children[n.PPID], pid)
	}
	queue := []uint32{root}
	seen := map[uint32]bool{}
	for len(queue) > 0 {
		pid := queue[0]
		queue = queue[1:]
		if seen[pid] {
			continue
		}
		seen[pid] = true
		n, ok := procs[pid]
		if !ok {
			continue
		}
		if _, exists := out[pid]; !exists {
			out[pid] = n.CreationTime
		}
		queue = append(queue, children[pid]...)
	}
}

// killProcessTree terminates rootPID and all of its descendants, confirming
// via fresh Toolhelp32 snapshots that the tree is gone. Creation timestamps are
// checked before termination to avoid killing a process that reused a PID.
func killProcessTree(rootPID int) error {
	if rootPID <= 0 {
		return nil
	}
	root := uint32(rootPID)
	snap, err := NewProcessSnapshot()
	if err != nil {
		return fmt.Errorf("pipe: kill tree snapshot: %w", err)
	}
	ws, ok := snap.(*winProcessSnapshot)
	if !ok {
		return fmt.Errorf("pipe: unexpected snapshot type %T", snap)
	}
	if _, alive := ws.procs[root]; !alive {
		return nil // root already exited
	}
	targets := make(map[uint32]time.Time)
	collectTree(ws.procs, root, targets)
	for pid, ct := range targets {
		terminateIfSame(pid, ct)
	}

	deadline := time.Now().Add(killTreeWait)
	for {
		snap, err := NewProcessSnapshot()
		if err != nil {
			return fmt.Errorf("pipe: kill tree confirm snapshot: %w", err)
		}
		ws, ok = snap.(*winProcessSnapshot)
		if !ok {
			return fmt.Errorf("pipe: unexpected snapshot type %T", snap)
		}
		// Re-collect any newly spawned descendants while root is still alive.
		if rootNode, alive := ws.procs[root]; alive {
			if rootCT, tracked := targets[root]; tracked && sameCreation(rootNode.CreationTime, rootCT) {
				collectTree(ws.procs, root, targets)
			}
		}
		alive := false
		for pid, ct := range targets {
			if n, ok := ws.procs[pid]; ok && sameCreation(n.CreationTime, ct) {
				alive = true
				terminateIfSame(pid, ct)
			}
		}
		if !alive {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("pipe: process tree of pid %d still alive after %s", rootPID, killTreeWait)
		}
		time.Sleep(killTreePoll)
	}
}
