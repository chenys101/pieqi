package sandbox

import (
	"testing"

	"pieqi/internal/model"

	sandboxdversion "github.com/chenys101/pieqi/sandboxd/version"
)

func TestVersionConstantsAlignedWithModelAndSandboxd(t *testing.T) {
	if ResolverVersion != model.SandboxParserVersion {
		t.Fatalf("ResolverVersion=%q, model.SandboxParserVersion=%q", ResolverVersion, model.SandboxParserVersion)
	}
	if PolicyVersion != model.SandboxPolicyVersion {
		t.Fatalf("PolicyVersion=%q, model.SandboxPolicyVersion=%q", PolicyVersion, model.SandboxPolicyVersion)
	}
	if sandboxdversion.ContractVersion() != model.SandboxContractVersion {
		t.Fatalf("sandboxd contract=%d, model contract=%d", sandboxdversion.ContractVersion(), model.SandboxContractVersion)
	}
	r := NewResolver()
	for name, p := range r.byName {
		if p.Version != ResolverVersion {
			t.Fatalf("parser %s version=%q, want %q", name, p.Version, ResolverVersion)
		}
	}
}
