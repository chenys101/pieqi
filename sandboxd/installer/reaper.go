package installer

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

// AttemptRef identifies one active sandbox attempt. Active attempts are never
// reclaimed by the ACL/SID/secret-holder reaper.
type AttemptRef struct {
	TaskID  string `json:"task_id"`
	Attempt int    `json:"attempt"`
}

// AttemptPrincipal returns the canonical attempt principal.
func AttemptPrincipal(taskID string, attempt int) string {
	return fmt.Sprintf("attempt:%s:%d", taskID, attempt)
}

func parseAttemptIdentity(s string) (AttemptRef, bool) {
	var rest string
	switch {
	case strings.HasPrefix(s, "attempt:"):
		rest = strings.TrimPrefix(s, "attempt:")
	case strings.HasPrefix(s, "task:"):
		rest = strings.TrimPrefix(s, "task:")
	default:
		return AttemptRef{}, false
	}
	idx := strings.LastIndex(rest, ":")
	if idx <= 0 || idx == len(rest)-1 {
		return AttemptRef{}, false
	}
	taskID := rest[:idx]
	n, err := strconv.Atoi(rest[idx+1:])
	if err != nil || n <= 0 || taskID == "" {
		return AttemptRef{}, false
	}
	return AttemptRef{TaskID: taskID, Attempt: n}, true
}

// ReaperReport lists what the reaper reclaimed or kept.
type ReaperReport struct {
	ReclaimedACLs          []string `json:"reclaimed_acls,omitempty"`
	ReclaimedSIDs          []string `json:"reclaimed_sids,omitempty"`
	ReclaimedSecretHolders []string `json:"reclaimed_secret_holders,omitempty"`
	Kept                   []string `json:"kept,omitempty"`
	Count                  int      `json:"count"`
}

// Reaper reclaims old/orphan attempt ACL entries, SIDs and secret holders.
// Non-attempt principals (installer sandbox SID, host credentials) and active
// attempts are never touched. Reaping is idempotent.
type Reaper struct {
	OS    OSAdapter
	Audit AuditSink
	Now   func() time.Time
}

func NewReaper(osAdapter OSAdapter, audit AuditSink, now func() time.Time) *Reaper {
	if now == nil {
		now = time.Now
	}
	return &Reaper{OS: osAdapter, Audit: audit, Now: now}
}

func (r *Reaper) Reap(ctx context.Context, active []AttemptRef) (ReaperReport, error) {
	if r == nil || r.OS == nil {
		return ReaperReport{}, ErrReaperNotConfigured
	}
	if err := ctx.Err(); err != nil {
		return ReaperReport{}, err
	}
	activeSet := make(map[AttemptRef]bool, len(active))
	for _, a := range active {
		activeSet[a] = true
	}
	var rep ReaperReport
	reclaimedACL := make(map[string]bool)
	reclaimedSID := make(map[string]bool)
	reclaimedSecret := make(map[string]bool)
	kept := make(map[string]bool)

	acls, err := r.OS.ListACLs()
	if err != nil {
		return rep, fmt.Errorf("installer: reaper list acls: %w", err)
	}
	for _, rec := range acls {
		if err := ctx.Err(); err != nil {
			return rep, err
		}
		ref, ok := parseAttemptIdentity(rec.Principal)
		if !ok {
			continue
		}
		if activeSet[ref] {
			kept[rec.Principal] = true
			continue
		}
		key := rec.Path + "|" + rec.Principal
		if reclaimedACL[key] {
			continue
		}
		if err := r.OS.RemoveACLPrincipal(rec.Path, rec.Principal); err != nil {
			return rep, fmt.Errorf("installer: reaper remove acl %s: %w", SanitizeText(key), err)
		}
		reclaimedACL[key] = true
	}

	sids, err := r.OS.ListSIDs()
	if err != nil {
		return rep, fmt.Errorf("installer: reaper list sids: %w", err)
	}
	for _, info := range sids {
		if err := ctx.Err(); err != nil {
			return rep, err
		}
		ref, ok := parseAttemptIdentity(info.Principal)
		if !ok {
			continue
		}
		if activeSet[ref] {
			kept[info.Principal] = true
			continue
		}
		if reclaimedSID[info.SID] {
			continue
		}
		if err := r.OS.DeleteSID(info.SID); err != nil {
			return rep, fmt.Errorf("installer: reaper delete sid %s: %w", info.SID, err)
		}
		reclaimedSID[info.SID] = true
	}

	holders, err := r.OS.ListSecretHolders()
	if err != nil {
		return rep, fmt.Errorf("installer: reaper list secret holders: %w", err)
	}
	for _, h := range holders {
		if err := ctx.Err(); err != nil {
			return rep, err
		}
		ref, ok := parseAttemptIdentity(h.Holder)
		if !ok {
			continue
		}
		if activeSet[ref] {
			kept[h.Holder] = true
			continue
		}
		key := h.Path + "|" + h.Holder
		if reclaimedSecret[key] {
			continue
		}
		if err := r.OS.RemoveSecretHolder(h); err != nil {
			return rep, fmt.Errorf("installer: reaper remove secret holder %s: %w", SanitizeText(key), err)
		}
		reclaimedSecret[key] = true
	}

	rep.ReclaimedACLs = sortedKeys(reclaimedACL)
	rep.ReclaimedSIDs = sortedKeys(reclaimedSID)
	rep.ReclaimedSecretHolders = sortedKeys(reclaimedSecret)
	rep.Kept = sortedKeys(kept)
	rep.Count = len(rep.ReclaimedACLs) + len(rep.ReclaimedSIDs) + len(rep.ReclaimedSecretHolders)
	if r.Audit != nil {
		_ = r.Audit.Record(AuditEvent{
			Time:    r.Now(),
			Action:  "reaper",
			Outcome: "ok",
			Detail:  fmt.Sprintf("reclaimed=%d acls=%d sids=%d secret_holders=%d kept=%d", rep.Count, len(rep.ReclaimedACLs), len(rep.ReclaimedSIDs), len(rep.ReclaimedSecretHolders), len(rep.Kept)),
		})
	}
	return rep, nil
}

func sortedKeys(m map[string]bool) []string {
	if len(m) == 0 {
		return nil
	}
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
