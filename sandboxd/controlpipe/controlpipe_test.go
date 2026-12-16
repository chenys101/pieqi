package controlpipe

import (
	"strings"
	"testing"

	"github.com/chenys101/pieqi/sandboxd/contract"
)

const testSandboxSID = "S-1-5-21-1111111111-2222222222-3333333333-9999"
const testUserSID = "S-1-5-21-1111111111-2222222222-3333333333-1001"

func TestValidateSecurityConfigAndSID(t *testing.T) {
	valid := SecurityConfig{UserSID: testUserSID, SandboxSIDs: []string{testSandboxSID}}
	if err := ValidateSecurityConfig(valid); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}
	for _, sid := range []string{"", "not-a-sid", "S-1-5", "S-1-5-x", "S-2-5-21-1"} {
		if err := ValidateSIDString(sid); err == nil {
			t.Fatalf("ValidateSIDString(%q) should fail", sid)
		}
	}
	badCases := []SecurityConfig{
		{UserSID: "", SandboxSIDs: []string{testSandboxSID}},
		{UserSID: testUserSID, SandboxSIDs: nil},
		{UserSID: testUserSID, SandboxSIDs: []string{"bad"}},
		{UserSID: testUserSID, SandboxSIDs: []string{testUserSID}},
		{UserSID: testUserSID, SandboxSIDs: []string{SIDSystem}},
		{UserSID: testUserSID, SandboxSIDs: []string{SIDAdministrators}},
		{UserSID: testUserSID, SandboxSIDs: []string{SIDEveryone}},
		{UserSID: testUserSID, SandboxSIDs: []string{SIDUsers}},
		{UserSID: testUserSID, SandboxSIDs: []string{SIDAnonymous}},
		{UserSID: testUserSID, SandboxSIDs: []string{SIDAuthUsers}},
	}
	for i, cfg := range badCases {
		if err := ValidateSecurityConfig(cfg); err == nil {
			t.Fatalf("bad config[%d] accepted: %+v", i, cfg)
		}
	}
}

func TestPipeNameGeneration(t *testing.T) {
	n1, err := GeneratePipeName(testUserSID, 1)
	if err != nil {
		t.Fatalf("GeneratePipeName: %v", err)
	}
	n2, err := GeneratePipeName(testUserSID, 1)
	if err != nil {
		t.Fatalf("GeneratePipeName second: %v", err)
	}
	if n1 == n2 {
		t.Fatalf("generated pipe names must be unique: %s", n1)
	}
	if !strings.HasPrefix(n1, PipeNamePrefix) {
		t.Fatalf("pipe name prefix = %q", n1)
	}
	if err := ValidatePipeName(n1); err != nil {
		t.Fatalf("generated pipe name invalid: %v", err)
	}
	a, err := PipeNameFor(testUserSID, 1, "0123456789abcdef")
	if err != nil {
		t.Fatalf("PipeNameFor: %v", err)
	}
	b, err := PipeNameFor(testUserSID, 2, "0123456789abcdef")
	if err != nil {
		t.Fatalf("PipeNameFor session2: %v", err)
	}
	c, err := PipeNameFor("S-1-5-21-1111111111-2222222222-3333333333-1002", 1, "0123456789abcdef")
	if err != nil {
		t.Fatalf("PipeNameFor user2: %v", err)
	}
	if a == b || a == c || b == c {
		t.Fatalf("pipe names collide across session/user: %s %s %s", a, b, c)
	}
	if _, err := PipeNameFor(testUserSID, 1, "short"); err == nil {
		t.Fatal("short nonce must fail")
	}
	if _, err := PipeNameFor(testUserSID, 1, "0123456789abcde!"); err == nil {
		t.Fatal("invalid nonce char must fail")
	}
	for _, bad := range []string{"", `\\.\pipe\`, "//./pipe/x", `\\.\pipe\a\b`, "\\\\.\\pipe\\a\nb"} {
		if err := ValidatePipeName(bad); err == nil {
			t.Fatalf("ValidatePipeName(%q) should fail", bad)
		}
	}
}

func TestValidatePeer(t *testing.T) {
	base := PeerPolicy{
		ExpectedUserSID:    testUserSID,
		SandboxSIDs:        []string{testSandboxSID},
		MinIntegrityRID:    DefaultMinIntegrityRID,
		ServerElevated:     false,
		ServerIntegrityRID: 0x2000,
	}
	good := PeerIdentity{
		PID: 123, UserSID: testUserSID, GroupSIDs: []string{SIDUsers, SIDAuthUsers},
		IntegrityRID: 0x2000,
	}
	if werr := ValidatePeer(good, base); werr != nil {
		t.Fatalf("good peer rejected: %v", werr)
	}
	if werr := ValidatePeer(PeerIdentity{UserSID: testUserSID, IntegrityRID: 0x3000}, base); werr == nil || werr.Code != contract.CodeIdentityMismatch {
		t.Fatalf("higher integrity vs non-elevated server = %v", werr)
	}
	if werr := ValidatePeer(PeerIdentity{UserSID: testUserSID, IntegrityRID: 0x3000, Elevated: true}, base); werr == nil || werr.Code != contract.CodeIdentityMismatch {
		t.Fatalf("elevated peer vs non-elevated server = %v", werr)
	}
	bothElevated := base
	bothElevated.ServerElevated = true
	bothElevated.ServerIntegrityRID = 0x3000
	if werr := ValidatePeer(PeerIdentity{UserSID: testUserSID, IntegrityRID: 0x3000, Elevated: true}, bothElevated); werr != nil {
		t.Fatalf("matching elevated peer rejected: %v", werr)
	}
	allowHigher := base
	allowHigher.AllowHigherPrivilege = true
	if werr := ValidatePeer(PeerIdentity{UserSID: testUserSID, IntegrityRID: 0x3000, Elevated: true}, allowHigher); werr != nil {
		t.Fatalf("AllowHigherPrivilege peer rejected: %v", werr)
	}
	rejectElev := base
	rejectElev.RejectElevated = true
	if werr := ValidatePeer(PeerIdentity{UserSID: testUserSID, IntegrityRID: 0x2000, Elevated: true}, rejectElev); werr == nil || werr.Code != contract.CodeIdentityMismatch {
		t.Fatalf("RejectElevated policy = %v", werr)
	}
	rejectAdmin := base
	rejectAdmin.RejectAdmin = true
	if werr := ValidatePeer(PeerIdentity{UserSID: testUserSID, IntegrityRID: 0x2000, Admin: true}, rejectAdmin); werr == nil || werr.Code != contract.CodeIdentityMismatch {
		t.Fatalf("RejectAdmin policy = %v", werr)
	}
	bad := []PeerIdentity{
		{UserSID: "S-1-5-21-1111111111-2222222222-3333333333-1002", IntegrityRID: 0x2000},
		{UserSID: "", IntegrityRID: 0x2000},
		{UserSID: testUserSID, IntegrityRID: 0x1000},
		{UserSID: testUserSID, IntegrityRID: 0},
		{UserSID: testSandboxSID, IntegrityRID: 0x2000},
		{UserSID: testUserSID, IntegrityRID: 0x2000, GroupSIDs: []string{testSandboxSID}},
		{UserSID: testUserSID, IntegrityRID: 0x2000, RestrictedSIDs: []string{testSandboxSID}},
	}
	for i, id := range bad {
		if werr := ValidatePeer(id, base); werr == nil || werr.Code != contract.CodeIdentityMismatch {
			t.Fatalf("bad peer[%d] result = %v", i, werr)
		}
	}
	if werr := ValidatePeer(good, PeerPolicy{SandboxSIDs: []string{testSandboxSID}}); werr == nil || werr.Code != contract.CodeIdentityMismatch {
		t.Fatalf("missing expected user policy = %v", werr)
	}
}

func TestNewServerValidation(t *testing.T) {
	name, err := GeneratePipeName(testUserSID, 1)
	if err != nil {
		t.Fatalf("GeneratePipeName: %v", err)
	}
	base := Config{
		PipeName: name,
		Security: SecurityConfig{UserSID: testUserSID, SandboxSIDs: []string{testSandboxSID}},
	}
	if _, err := NewServer(base); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}
	bad := []Config{
		{PipeName: "bad", Security: base.Security},
		{PipeName: name},
		{PipeName: name, Security: SecurityConfig{UserSID: testUserSID}},
		{PipeName: name, Security: base.Security, MaxFrameBytes: contract.MaxFrameBytes + 1},
		{PipeName: name, Security: base.Security, MaxConnections: 100},
		{PipeName: name, Security: base.Security, MaxRequestIDs: -1},
	}
	for i, cfg := range bad {
		if _, err := NewServer(cfg); err == nil {
			t.Fatalf("bad config[%d] accepted: %+v", i, cfg)
		}
	}
	srv, err := NewServer(base)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	if srv.AppliedRevision() != 0 || srv.ActiveConnections() != 0 {
		t.Fatalf("fresh server state revision=%d conns=%d", srv.AppliedRevision(), srv.ActiveConnections())
	}
	if srv.PipeName() != name {
		t.Fatalf("PipeName = %q", srv.PipeName())
	}
	if err := srv.Stop(); err != nil {
		t.Fatalf("Stop without Start: %v", err)
	}
}

func TestReadFrameLimited(t *testing.T) {
	frame := func(payload []byte) []byte {
		n := len(payload)
		hdr := []byte{byte(n >> 24), byte(n >> 16), byte(n >> 8), byte(n)}
		return append(hdr, payload...)
	}
	got, err := readFrameLimited(strings.NewReader(string(frame([]byte("abc")))), 8)
	if err != nil || string(got) != "abc" {
		t.Fatalf("valid frame = %q err=%v", got, err)
	}
	_, err = readFrameLimited(strings.NewReader(string(frame([]byte("123456789")))), 8)
	if contract.ErrorCode(err) != contract.CodeFrameTooLarge {
		t.Fatalf("oversize code = %q err=%v", contract.ErrorCode(err), err)
	}
	_, err = readFrameLimited(strings.NewReader(string([]byte{0, 0, 0, 0})), 8)
	if contract.ErrorCode(err) != contract.CodeProtocolError {
		t.Fatalf("empty frame code = %q err=%v", contract.ErrorCode(err), err)
	}
	_, err = readFrameLimited(strings.NewReader(string([]byte{0, 0, 0, 5, 'a'})), 8)
	if contract.ErrorCode(err) != contract.CodeProtocolError {
		t.Fatalf("truncated frame code = %q err=%v", contract.ErrorCode(err), err)
	}
	_, err = readFrameLimited(strings.NewReader("abc"), 8)
	if err == nil {
		t.Fatal("short header must fail")
	}
}
