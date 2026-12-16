package installer

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestReaperIdempotentKeepsActiveAndNonAttempt(t *testing.T) {
	ctx := context.Background()
	os := NewFakeOSAdapter()
	audit := &MemoryAuditSink{}
	os.SeedACL(ACLRecord{Path: "C:/work/a", Principal: "attempt:t-active:1", Type: "allow", Rights: []string{"write"}})
	os.SeedACL(ACLRecord{Path: "C:/work/a", Principal: "attempt:t-old:1", Type: "allow", Rights: []string{"write"}})
	os.SeedACL(ACLRecord{Path: "C:/work/b", Principal: "attempt:t-old:10", Type: "allow", Rights: []string{"write"}})
	os.SeedACL(ACLRecord{Path: "C:/work/c", Principal: "host:admin", Type: "allow", Rights: []string{"read"}})
	os.SeedSID(SIDInfo{SID: "S-active", Name: "attempt-t-active-1", Principal: "attempt:t-active:1"})
	os.SeedSID(SIDInfo{SID: "S-old", Name: "attempt-t-old-1", Principal: "attempt:t-old:1"})
	os.SeedSID(SIDInfo{SID: "S-installer", Name: "pieqi-sandbox", Principal: "installer:pieqi-sandbox"})
	os.SeedSecretHolder(SecretHolder{Path: "C:/secret/a", Holder: "task:t-active:1"})
	os.SeedSecretHolder(SecretHolder{Path: "C:/secret/b", Holder: "task:t-old:1"})
	os.SeedSecretHolder(SecretHolder{Path: "C:/secret/c", Holder: "host:admin"})

	r := NewReaper(os, audit, func() time.Time { return fixedNow })
	rep, err := r.Reap(ctx, []AttemptRef{{TaskID: "t-active", Attempt: 1}})
	if err != nil {
		t.Fatalf("Reap: %v", err)
	}
	if rep.Count != 4 {
		t.Fatalf("reclaimed count = %d report=%+v", rep.Count, rep)
	}
	if len(rep.ReclaimedACLs) != 2 || !containsSub(rep.ReclaimedACLs, "attempt:t-old:1") || !containsSub(rep.ReclaimedACLs, "attempt:t-old:10") {
		t.Fatalf("reclaimed ACLs = %v", rep.ReclaimedACLs)
	}
	if len(rep.ReclaimedSIDs) != 1 || rep.ReclaimedSIDs[0] != "S-old" {
		t.Fatalf("reclaimed SIDs = %v", rep.ReclaimedSIDs)
	}
	if len(rep.ReclaimedSecretHolders) != 1 || !containsSub(rep.ReclaimedSecretHolders, "task:t-old:1") {
		t.Fatalf("reclaimed secret holders = %v", rep.ReclaimedSecretHolders)
	}
	acls, _ := os.ListACLs()
	seen := map[string]bool{}
	for _, a := range acls {
		seen[cleanPath(a.Path)+"|"+a.Principal] = true
	}
	if !seen[cleanPath("C:/work/a")+"|attempt:t-active:1"] || !seen[cleanPath("C:/work/c")+"|host:admin"] {
		t.Fatalf("active/non-attempt ACL removed: %+v", acls)
	}
	if seen[cleanPath("C:/work/a")+"|attempt:t-old:1"] || seen[cleanPath("C:/work/b")+"|attempt:t-old:10"] {
		t.Fatalf("orphan ACL kept: %+v", acls)
	}
	sids, _ := os.ListSIDs()
	sidMap := map[string]bool{}
	for _, s := range sids {
		sidMap[s.SID] = true
	}
	if !sidMap["S-active"] || !sidMap["S-installer"] || sidMap["S-old"] {
		t.Fatalf("SID reap wrong: %+v", sids)
	}
	holders, _ := os.ListSecretHolders()
	hm := map[string]bool{}
	for _, hd := range holders {
		hm[hd.Holder] = true
	}
	if !hm["task:t-active:1"] || !hm["host:admin"] || hm["task:t-old:1"] {
		t.Fatalf("secret holder reap wrong: %+v", holders)
	}

	rep2, err := r.Reap(ctx, []AttemptRef{{TaskID: "t-active", Attempt: 1}})
	if err != nil {
		t.Fatalf("second Reap: %v", err)
	}
	if rep2.Count != 0 || len(rep2.ReclaimedACLs) != 0 || len(rep2.ReclaimedSIDs) != 0 || len(rep2.ReclaimedSecretHolders) != 0 {
		t.Fatalf("second Reap not idempotent: %+v", rep2)
	}
	if len(audit.Events()) != 2 {
		t.Fatalf("reaper audit events = %d", len(audit.Events()))
	}
}

func TestReaperPrefixBoundaryAndErrors(t *testing.T) {
	ctx := context.Background()
	os := NewFakeOSAdapter()
	os.SeedACL(ACLRecord{Path: "C:/work/a", Principal: "attempt:t1:1", Type: "allow", Rights: []string{"write"}})
	os.SeedACL(ACLRecord{Path: "C:/work/b", Principal: "attempt:t1:10", Type: "allow", Rights: []string{"write"}})
	os.SeedACL(ACLRecord{Path: "C:/work/c", Principal: "attempt:t10:1", Type: "allow", Rights: []string{"write"}})
	r := NewReaper(os, nil, nil)
	rep, err := r.Reap(ctx, []AttemptRef{{TaskID: "t1", Attempt: 1}})
	if err != nil {
		t.Fatalf("Reap: %v", err)
	}
	if rep.Count != 2 {
		t.Fatalf("prefix boundary count = %d report=%+v", rep.Count, rep)
	}
	acls, _ := os.ListACLs()
	if len(acls) != 1 || acls[0].Principal != "attempt:t1:1" {
		t.Fatalf("prefix boundary kept wrong: %+v", acls)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	callsBefore := len(os.Calls())
	if _, err := r.Reap(canceled, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled reaper err = %v", err)
	}
	if len(os.Calls()) != callsBefore {
		t.Fatal("canceled reaper mutated OS")
	}
	if _, err := NewReaper(nil, nil, nil).Reap(ctx, nil); !errors.Is(err, ErrReaperNotConfigured) {
		t.Fatalf("nil OS reaper err = %v", err)
	}
}

func containsSub(list []string, sub string) bool {
	for _, s := range list {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}
