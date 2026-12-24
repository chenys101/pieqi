//go:build windows

package sandbox

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCapabilityACE_AddInheritRemove(t *testing.T) {
	dir := t.TempDir()
	// 合成一个 S-1-0-* capability SID（与 srt-win 写根 capability SID 同形）。
	const testSID = "S-1-0-1936880739-1234567890-1234567890-1234567890-1234567890"

	if got, err := CapabilitySIDsInDACL(dir); err != nil {
		t.Fatalf("CapabilitySIDsInDACL: %v", err)
	} else {
		for _, s := range got {
			if s == testSID {
				t.Fatalf("test sid unexpectedly present before add")
			}
		}
	}
	if err := AddCapabilityWriteACE(dir, testSID); err != nil {
		t.Fatalf("AddCapabilityWriteACE: %v", err)
	}
	sids, err := CapabilitySIDsInDACL(dir)
	if err != nil {
		t.Fatalf("CapabilitySIDsInDACL after add: %v", err)
	}
	found := false
	for _, s := range sids {
		if strings.EqualFold(s, testSID) {
			found = true
		}
	}
	if !found {
		t.Fatalf("added SID not found in DACL: %v", sids)
	}
	// (OI)(CI) 继承：新建子文件应继承该 capability SID ACE。
	child := filepath.Join(dir, "child.txt")
	if err := os.WriteFile(child, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	csids, err := CapabilitySIDsInDACL(child)
	if err != nil {
		t.Fatalf("child CapabilitySIDsInDACL: %v", err)
	}
	childFound := false
	for _, s := range csids {
		if strings.EqualFold(s, testSID) {
			childFound = true
		}
	}
	if !childFound {
		t.Fatalf("capability ACE did not inherit to child: %v", csids)
	}
	if err := RemoveCapabilityWriteACE(dir, testSID); err != nil {
		t.Fatalf("RemoveCapabilityWriteACE: %v", err)
	}
	sids, _ = CapabilitySIDsInDACL(dir)
	for _, s := range sids {
		if strings.EqualFold(s, testSID) {
			t.Fatalf("SID still present after remove: %v", sids)
		}
	}
}
