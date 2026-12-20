//go:build windows

package sandbox

import "testing"

func TestInspectCurrentTokenFacts_NativeFields(t *testing.T) {
	facts, err := InspectCurrentTokenFacts()
	if err != nil {
		t.Fatalf("InspectCurrentTokenFacts: %v", err)
	}
	if facts.UserSID == "" || facts.IntegrityRID == 0 || facts.ElevationType == 0 {
		t.Fatalf("incomplete token facts: %+v", facts)
	}
	if facts.Restricted && len(facts.RestrictedSIDs) == 0 {
		t.Fatalf("restricted token without restricted SIDs: %+v", facts)
	}
}
