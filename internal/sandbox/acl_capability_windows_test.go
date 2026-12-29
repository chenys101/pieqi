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

// 回归：祖先目录的可继承 capability ACE 会出现在子目录 DACL 的继承 ACE 里，但不构成
// 子目录自己的持久写根授权（sharedRootGrantIntact 不能把它当成已授权）。
func TestExplicitCapabilitySIDs_IgnoresInheritedACE(t *testing.T) {
	parent := t.TempDir()
	const parentSID = "S-1-0-1936880739-1111111111-1111111111-1111111111-1111111111"
	const childSID = "S-1-0-1936880739-2222222222-2222222222-2222222222-2222222222"
	if err := AddCapabilityWriteACE(parent, parentSID); err != nil {
		t.Fatalf("AddCapabilityWriteACE(parent): %v", err)
	}
	child := filepath.Join(parent, "child")
	if err := os.Mkdir(child, 0o755); err != nil {
		t.Fatal(err)
	}
	// 子目录只有继承来的 capability ACE：全量查询可见，显式查询为空，intact 必须为 false。
	all, err := CapabilitySIDsInDACL(child)
	if err != nil {
		t.Fatalf("CapabilitySIDsInDACL(child): %v", err)
	}
	foundAll := false
	for _, s := range all {
		if strings.EqualFold(s, parentSID) {
			foundAll = true
		}
	}
	if !foundAll {
		t.Fatalf("expected inherited capability SID in child DACL: %v", all)
	}
	explicit, err := ExplicitCapabilitySIDsInDACL(child)
	if err != nil {
		t.Fatalf("ExplicitCapabilitySIDsInDACL(child): %v", err)
	}
	if len(explicit) != 0 {
		t.Fatalf("inherited capability SID must not count as explicit: %v", explicit)
	}
	if sharedRootGrantIntact(child) {
		t.Fatalf("sharedRootGrantIntact must be false for inherited-only capability ACE")
	}
	// 给子目录自身显式授权后，intact 才为 true。
	if err := AddCapabilityWriteACE(child, childSID); err != nil {
		t.Fatalf("AddCapabilityWriteACE(child): %v", err)
	}
	if !sharedRootGrantIntact(child) {
		t.Fatalf("sharedRootGrantIntact must be true after explicit grant")
	}
}
