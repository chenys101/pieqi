package agent

import (
	"errors"
	"strings"
	"testing"
)

func TestCapability_SandboxMatrix(t *testing.T) {
	caps := SandboxCapabilities()
	found := map[string]SandboxTransportCapability{}
	for _, c := range caps {
		found[c.Agent+"/"+c.Transport] = c
	}
	sdk, ok := found["claude/sdk-bridge"]
	if !ok {
		t.Fatal("matrix missing claude/sdk-bridge")
	}
	if sdk.SandboxSupported || sdk.ReasonCode != SandboxUnsupportedTransportCode {
		t.Fatalf("claude/sdk-bridge=%+v, want unsupported sandbox_unsupported_transport", sdk)
	}
	if !strings.Contains(sdk.Hint, "print") || !strings.Contains(sdk.Hint, "会话连续性") {
		t.Fatalf("hint must mention print/ACP and session continuity: %q", sdk.Hint)
	}
	if c := found["claude/print"]; !c.SandboxSupported || c.ReasonCode != "" {
		t.Fatalf("claude/print=%+v, want supported", c)
	}
	for _, name := range []string{AgentQoder, AgentDsh, AgentCodebuddy, AgentCursor} {
		if c := found[name+"/acp"]; !c.SandboxSupported {
			t.Fatalf("%s/acp=%+v, want supported", name, c)
		}
	}
}

func TestCapability_CheckSandboxTransport(t *testing.T) {
	err := CheckSandboxTransport(AgentClaude, "")
	var te *SandboxTransportError
	if !errors.As(err, &te) {
		t.Fatalf("default claude transport err=%v, want *SandboxTransportError", err)
	}
	if te.Code != SandboxUnsupportedTransportCode || te.Agent != AgentClaude || te.Transport != TransportSDKBridge {
		t.Fatalf("err=%+v", te)
	}
	if len(te.SupportedTransports) == 0 {
		t.Fatal("supported_transports empty")
	}
	if err := CheckSandboxTransport(AgentClaude, TransportPrint); err != nil {
		t.Fatalf("claude print must be allowed: %v", err)
	}
	for _, name := range []string{AgentQoder, AgentDsh, AgentCodebuddy, AgentCursor} {
		if err := CheckSandboxTransport(name, ""); err != nil {
			t.Fatalf("%s acp must be allowed: %v", name, err)
		}
	}
	if got := CanonicalTransportFor(AgentClaude, ""); got != TransportSDKBridge {
		t.Fatalf("canonical transport=%q, want sdk-bridge", got)
	}
	if got := CanonicalTransportFor(AgentClaude, TransportPrint); got != TransportPrint {
		t.Fatalf("canonical transport=%q, want print", got)
	}
	if got := CanonicalTransportFor(AgentQoder, TransportSDKBridge); got != string(TransportACP) {
		t.Fatalf("qoder canonical transport=%q, want acp", got)
	}
}
