package pipe

import (
	"errors"
	"fmt"
	"time"
)

// ProcessNode is one process snapshot entry.
type ProcessNode struct {
	PID          uint32
	PPID         uint32
	CreationTime time.Time
	Name         string
}

// ProcessSnapshot provides process metadata for ancestry verification.
type ProcessSnapshot interface {
	Process(pid uint32) (ProcessNode, bool)
}

// IdentityPolicy defines which process trees may connect to a task pipe.
type IdentityPolicy struct {
	// RootPIDs are the exec broker/runner PIDs owned by this task.
	RootPIDs []uint32
	// RootCreationTimes optionally binds a root PID to its expected creation
	// time (defends against PID reuse of an exited broker).
	RootCreationTimes map[uint32]time.Time
	// BrokerStart is when the broker was started. Descendant processes must
	// have been created at/after this instant (with a small clock tolerance).
	BrokerStart time.Time
	// MaxDepth bounds the PPID walk; 0 uses 64.
	MaxDepth int
}

// IdentityVerifier adapts VerifyClient to the Server Verifier callback. A
// fresh process snapshot is taken on every verification.
type IdentityVerifier struct {
	Policy   IdentityPolicy
	Snapshot func() (ProcessSnapshot, error) // nil uses NewProcessSnapshot
}

// Verify implements Verifier. It never terminates the client or any holder
// process; rejection is signaled purely by returning an error.
func (v *IdentityVerifier) Verify(info ClientInfo) error {
	snapFn := v.Snapshot
	if snapFn == nil {
		snapFn = NewProcessSnapshot
	}
	snap, err := snapFn()
	if err != nil {
		return fmt.Errorf("pipe: process snapshot: %w", err)
	}
	return VerifyClient(snap, v.Policy, info.PID)
}

// creationTolerance absorbs clock rounding between recording BrokerStart and
// the kernel process creation timestamp.
const creationTolerance = 2 * time.Second

// VerifyClient walks the client's PPID chain and requires it to reach one of
// policy.RootPIDs. It rejects:
//   - zero/unknown client PID;
//   - cycles or chains deeper than MaxDepth;
//   - missing process metadata;
//   - processes created before BrokerStart (with tolerance);
//   - a root PID whose creation time does not match RootCreationTimes (PID reuse).
func VerifyClient(snap ProcessSnapshot, policy IdentityPolicy, clientPID uint32) error {
	if snap == nil {
		return errors.New("pipe: nil process snapshot")
	}
	if clientPID == 0 {
		return errors.New("pipe: client pid is 0")
	}
	if len(policy.RootPIDs) == 0 {
		return errors.New("pipe: no allowed root processes")
	}
	roots := make(map[uint32]struct{}, len(policy.RootPIDs))
	for _, pid := range policy.RootPIDs {
		if pid != 0 {
			roots[pid] = struct{}{}
		}
	}
	if len(roots) == 0 {
		return errors.New("pipe: no valid allowed root processes")
	}
	maxDepth := policy.MaxDepth
	if maxDepth <= 0 {
		maxDepth = 64
	}
	visited := make(map[uint32]struct{})
	pid := clientPID
	for depth := 0; depth < maxDepth; depth++ {
		if pid == 0 {
			break
		}
		if _, seen := visited[pid]; seen {
			return fmt.Errorf("pipe: process chain cycle at pid %d", pid)
		}
		visited[pid] = struct{}{}
		node, ok := snap.Process(pid)
		if !ok {
			return fmt.Errorf("pipe: process %d not found in snapshot", pid)
		}
		if !policy.BrokerStart.IsZero() {
			if node.CreationTime.IsZero() {
				return fmt.Errorf("pipe: process %d creation time unavailable", pid)
			}
			if node.CreationTime.Before(policy.BrokerStart.Add(-creationTolerance)) {
				return fmt.Errorf("pipe: process %d (%s) created at %s before broker start %s",
					pid, node.Name, node.CreationTime.Format(time.RFC3339Nano), policy.BrokerStart.Format(time.RFC3339Nano))
			}
		}
		if _, isRoot := roots[pid]; isRoot {
			if expected, ok := policy.RootCreationTimes[pid]; ok && !expected.IsZero() {
				if node.CreationTime.IsZero() {
					return fmt.Errorf("pipe: root pid %d creation time unavailable (cannot verify against expected %s)",
						pid, expected.Format(time.RFC3339Nano))
				}
				diff := node.CreationTime.Sub(expected)
				if diff < 0 {
					diff = -diff
				}
				if diff > creationTolerance {
					return fmt.Errorf("pipe: root pid %d creation mismatch (got %s want %s): pid reused?",
						pid, node.CreationTime.Format(time.RFC3339Nano), expected.Format(time.RFC3339Nano))
				}
			}
			return nil
		}
		pid = node.PPID
	}
	return fmt.Errorf("pipe: client pid %d is not a descendant of allowed root processes", clientPID)
}
