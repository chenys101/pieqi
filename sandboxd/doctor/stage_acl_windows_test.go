//go:build windows

package doctor

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

type stageACEAce struct {
	typ   byte
	flags byte
	mask  uint32
	sid   string
}

func readStageDACL(t *testing.T, path string) (bool, []stageACEAce) {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatalf("GetNamedSecurityInfo(%s): %v", path, err)
	}
	control, _, err := sd.Control()
	if err != nil {
		t.Fatalf("Control: %v", err)
	}
	protected := control&windows.SE_DACL_PROTECTED != 0
	acl, _, err := sd.DACL()
	if err != nil || acl == nil {
		t.Fatalf("DACL: acl=%v err=%v", acl, err)
	}
	hdr := unsafe.Slice((*byte)(unsafe.Pointer(acl)), 8)
	aclSize := int(binary.LittleEndian.Uint16(hdr[2:4]))
	count := int(binary.LittleEndian.Uint16(hdr[4:6]))
	raw := unsafe.Slice((*byte)(unsafe.Pointer(acl)), aclSize)
	var aces []stageACEAce
	off := 8
	for i := 0; i < count; i++ {
		if off+8 > len(raw) {
			t.Fatalf("truncated ACL at ace %d", i)
		}
		aceType := raw[off]
		aceFlags := raw[off+1]
		aceSize := int(binary.LittleEndian.Uint16(raw[off+2 : off+4]))
		mask := binary.LittleEndian.Uint32(raw[off+4 : off+8])
		if aceSize < 8 || off+aceSize > len(raw) {
			t.Fatalf("invalid ACE size %d", aceSize)
		}
		sid := (*windows.SID)(unsafe.Pointer(&raw[off+8]))
		aces = append(aces, stageACEAce{
			typ: aceType, flags: aceFlags, mask: mask, sid: sid.String(),
		})
		off += aceSize
	}
	return protected, aces
}

func TestStageACL_ProtectedReadExecOnly(t *testing.T) {
	const testSID = "S-1-5-21-1111111111-2222222222-3333333333-1006"
	base := t.TempDir()
	stageDir := filepath.Join(base, "stage")
	if err := os.MkdirAll(stageDir, 0o700); err != nil {
		t.Fatal(err)
	}
	stagedFile := filepath.Join(stageDir, "token-probe.exe")
	if err := os.WriteFile(stagedFile, []byte("probe-bytes"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := hardenStageDir(stageDir, testSID); err != nil {
		t.Fatalf("hardenStageDir: %v", err)
	}
	if err := hardenStageFile(stagedFile, testSID); err != nil {
		t.Fatalf("hardenStageFile: %v", err)
	}

	const forbidden = uint32(
		windows.FILE_WRITE_DATA |
			windows.FILE_APPEND_DATA |
			windows.FILE_WRITE_EA |
			windows.FILE_WRITE_ATTRIBUTES |
			windows.DELETE |
			0x40 | // FILE_DELETE_CHILD
			windows.WRITE_DAC |
			windows.WRITE_OWNER)
	const required = uint32(windows.FILE_READ_DATA | windows.FILE_EXECUTE)

	for _, target := range []string{stageDir, stagedFile} {
		protected, aces := readStageDACL(t, target)
		if !protected {
			t.Fatalf("%s DACL is not protected", target)
		}
		foundSandbox := false
		for _, ace := range aces {
			if ace.flags&windows.INHERITED_ACE != 0 {
				t.Fatalf("%s has inherited ACE (sid=%s mask=0x%x)", target, ace.sid, ace.mask)
			}
			if ace.sid == "S-1-1-0" {
				t.Fatalf("%s grants Everyone (mask=0x%x)", target, ace.mask)
			}
			if ace.sid != testSID {
				continue
			}
			foundSandbox = true
			if ace.typ != windows.ACCESS_ALLOWED_ACE_TYPE {
				t.Fatalf("%s sandbox ACE type=%d want allow", target, ace.typ)
			}
			if ace.mask&forbidden != 0 {
				t.Fatalf("%s sandbox ACE mask=0x%x includes write/delete bits 0x%x", target, ace.mask, ace.mask&forbidden)
			}
			if ace.mask&required != required {
				t.Fatalf("%s sandbox ACE mask=0x%x missing read+execute bits 0x%x", target, ace.mask, required)
			}
		}
		if !foundSandbox {
			t.Fatalf("%s missing explicit sandbox SID ACE (aces=%+v)", target, aces)
		}
	}

	// Host still retains full control for cleanup/staging.
	if err := os.WriteFile(stagedFile, []byte("host-write-ok"), 0o700); err != nil {
		t.Fatalf("host write after hardening failed: %v", err)
	}
	if err := os.Remove(stagedFile); err != nil {
		t.Fatalf("host remove after hardening failed: %v", err)
	}
}
