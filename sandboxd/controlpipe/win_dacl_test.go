//go:build windows

package controlpipe

import (
	"strings"
	"testing"
	"time"

	"github.com/chenys101/pieqi/sandboxd/contract"
)

func TestWindowsDACLContainsSandboxDenyAndNoBroadAllow(t *testing.T) {
	id, err := platformServerIdentity()
	if err != nil {
		t.Fatalf("platformServerIdentity: %v", err)
	}
	userSID, err := canonicalSID(id.UserSID)
	if err != nil {
		t.Fatalf("canonical user SID: %v", err)
	}
	sandboxSID, err := canonicalSID(testSandboxSID)
	if err != nil {
		t.Fatalf("canonical sandbox SID: %v", err)
	}
	cfg := SecurityConfig{UserSID: id.UserSID, SandboxSIDs: []string{testSandboxSID}}
	sddl, err := BuildSDDL(cfg)
	if err != nil {
		t.Fatalf("BuildSDDL: %v", err)
	}
	if !strings.Contains(sddl, "(D;;GA;;;"+sandboxSID+")") {
		t.Fatalf("SDDL missing explicit sandbox deny: %s", sddl)
	}
	if !strings.HasPrefix(sddl, "O:"+userSID+"D:P") {
		t.Fatalf("SDDL owner/protected DACL mismatch: %s", sddl)
	}
	sd, err := BuildSecurityDescriptor(cfg)
	if err != nil {
		t.Fatalf("BuildSecurityDescriptor: %v", err)
	}
	defer sd.Close()
	info, err := sd.Inspect()
	if err != nil {
		t.Fatalf("Inspect: %v", err)
	}
	if !info.Protected {
		t.Fatalf("DACL must be protected; info=%+v", info)
	}
	if !strings.EqualFold(info.OwnerSID, userSID) {
		t.Fatalf("owner SID = %q want %q", info.OwnerSID, userSID)
	}
	hasAllow := func(sid string) bool {
		for _, a := range info.AllowSIDs {
			if strings.EqualFold(a, sid) {
				return true
			}
		}
		return false
	}
	hasDeny := func(sid string) bool {
		for _, d := range info.DenySIDs {
			if strings.EqualFold(d, sid) {
				return true
			}
		}
		return false
	}
	for _, want := range []string{userSID, SIDSystem, SIDAdministrators} {
		if !hasAllow(want) {
			t.Fatalf("allow SIDs %v missing %s", info.AllowSIDs, want)
		}
	}
	if !hasDeny(sandboxSID) {
		t.Fatalf("deny SIDs %v missing sandbox %s", info.DenySIDs, sandboxSID)
	}
	if len(info.AllowSIDs) != 3 {
		t.Fatalf("unexpected extra allow ACEs: %v", info.AllowSIDs)
	}
	for _, broad := range []string{SIDEveryone, SIDUsers, SIDAnonymous, SIDAuthUsers} {
		if hasAllow(broad) {
			t.Fatalf("broad principal %s must not be allowed: %v", broad, info.AllowSIDs)
		}
	}
	if info.SDDL == "" {
		t.Fatal("Inspect returned empty SDDL")
	}
}

func TestWindowsPipeConnectHandshakeInfoAndStop(t *testing.T) {
	srv, id := newTestServer(t, nil)
	client := dialTest(t, srv.PipeName())
	resp := client.hello("h-1", contract.FeatureLoopbackNamedPipe)
	if !resp.OK || resp.NegotiatedVersion != 1 || resp.Backend != "controlpipe-test" {
		t.Fatalf("hello response = %+v", resp)
	}
	foundFeature := false
	for _, f := range resp.Features {
		if f == contract.FeatureLoopbackNamedPipe {
			foundFeature = true
		}
	}
	if !foundFeature {
		t.Fatalf("negotiated features missing loopback named pipe: %v", resp.Features)
	}
	client.sendMsg(contract.KindInfo, "info-1", InfoRequest{RequestID: "info-1"})
	infoMsg := client.readMessage()
	if infoMsg.Kind != contract.KindInfoResult {
		t.Fatalf("info result kind = %q", infoMsg.Kind)
	}
	info := decodePayload[InfoResult](t, infoMsg)
	if !info.OK || info.RequestID != "info-1" || info.ContractVersion != contract.ContractVersion || info.Backend != "controlpipe-test" {
		t.Fatalf("info = %+v", info)
	}
	if info.Version != "" {
		t.Logf("sandboxd version=%s profile=%+v user=%s", info.Version, info.Profile, id.UserSID)
	}
	_ = client.st.Close()
	waitFor(t, 2*time.Second, func() bool { return srv.ActiveConnections() == 0 }, "active connections cleaned after client close")

	// Stop closes active sessions and removes the pipe.
	client2 := dialTest(t, srv.PipeName())
	if r := client2.hello("h-2"); !r.OK {
		t.Fatalf("second hello failed: %+v", r)
	}
	if err := srv.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if srv.ActiveConnections() != 0 {
		t.Fatalf("active connections after Stop = %d", srv.ActiveConnections())
	}
	client2.expectClosed()
	if _, err := Dial(srv.PipeName(), 150*time.Millisecond); err == nil {
		t.Fatal("Dial after Stop must fail (pipe removed)")
	}
	// Second Stop must be idempotent.
	if err := srv.Stop(); err != nil {
		t.Fatalf("second Stop: %v", err)
	}
}

func TestWindowsDefaultPipeNameAndStartTwice(t *testing.T) {
	id, err := platformServerIdentity()
	if err != nil {
		t.Fatalf("platformServerIdentity: %v", err)
	}
	name, err := GenerateDefaultPipeName(id.UserSID)
	if err != nil {
		t.Fatalf("GenerateDefaultPipeName: %v", err)
	}
	if err := ValidatePipeName(name); err != nil {
		t.Fatalf("default pipe name invalid: %v", err)
	}
	if name[:len(PipeNamePrefix)] != PipeNamePrefix {
		t.Fatalf("default pipe name prefix mismatch: %s", name)
	}
	srv, _ := newTestServer(t, nil)
	if err := srv.Start(); err == nil {
		t.Fatal("second Start must fail")
	}
}
