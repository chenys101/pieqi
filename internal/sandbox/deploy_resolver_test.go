package sandbox

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

type fakeSrtRegistryReader struct {
	contract SrtContract
	found    bool
	err      error
	calls    int
}

func (f *fakeSrtRegistryReader) ReadSrtContract() (SrtContract, bool, error) {
	f.calls++
	return f.contract, f.found, f.err
}

type fakeResolverVerifier struct {
	sha   string
	err   error
	paths []string
}

func (f *fakeResolverVerifier) Verify(path string) (TrustedExec, error) {
	f.paths = append(f.paths, path)
	if f.err != nil {
		return TrustedExec{}, f.err
	}
	sha := f.sha
	if sha == "" {
		sha = strings.Repeat("A", 64)
	}
	return TrustedExec{Path: path, SHA256: sha}, nil
}

func mapGetenv(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

func validContract(install string) SrtContract {
	return SrtContract{
		Schema:      SrtContractSchema,
		InstallPath: install,
		Version:     "0.0.1",
		ExeSHA256:   strings.Repeat("a", 64),
		Complete:    1,
	}
}

func TestSrtWinResolver_RegistryContractAndHashConsistency(t *testing.T) {
	install := t.TempDir()
	reader := &fakeSrtRegistryReader{contract: validContract(install), found: true}
	verifier := &fakeResolverVerifier{sha: strings.Repeat("A", 64)}
	r := NewDefaultSrtWinResolver(SrtWinResolverOptions{
		Getenv:        mapGetenv(nil),
		Registry:      reader,
		TrustVerifier: verifier,
	})
	got, err := r.Resolve()
	if err != nil {
		t.Fatalf("resolve valid registry contract: %v", err)
	}
	if got.Source != SrtWinSourceRegistry || got.Version != "0.0.1" {
		t.Fatalf("resolved=%+v", got)
	}
	wantExe := filepath.Join(install, SrtExecutableName)
	if !strings.EqualFold(got.Path, wantExe) {
		t.Fatalf("path=%q want %q", got.Path, wantExe)
	}
	if len(verifier.paths) != 1 || !strings.EqualFold(verifier.paths[0], wantExe) {
		t.Fatalf("verifier paths=%v", verifier.paths)
	}
}

func TestSrtWinResolver_ContractFailureCodes(t *testing.T) {
	install := t.TempDir()
	cases := []struct {
		name     string
		mutate   func(*SrtContract)
		wantCode string
	}{
		{"complete-zero", func(c *SrtContract) { c.Complete = 0 }, ResolverCodeContractIncomplete},
		{"complete-two", func(c *SrtContract) { c.Complete = 2 }, ResolverCodeContractIncomplete},
		{"schema-zero", func(c *SrtContract) { c.Schema = 0 }, ResolverCodeContractInvalid},
		{"schema-two", func(c *SrtContract) { c.Schema = 2 }, ResolverCodeContractInvalid},
		{"empty-install", func(c *SrtContract) { c.InstallPath = "  " }, ResolverCodeContractInvalid},
		{"relative-install", func(c *SrtContract) { c.InstallPath = `relative\srt-LEAK` }, ResolverCodeContractInvalid},
		{"unc-install", func(c *SrtContract) { c.InstallPath = `\\server\share\srt-LEAK` }, ResolverCodeContractInvalid},
		{"device-install", func(c *SrtContract) { c.InstallPath = `\\.\PhysicalDrive0` }, ResolverCodeContractInvalid},
		{"drive-root-install", func(c *SrtContract) { c.InstallPath = `C:\` }, ResolverCodeContractInvalid},
		{"empty-version", func(c *SrtContract) { c.Version = "" }, ResolverCodeContractInvalid},
		{"bad-hash-short", func(c *SrtContract) { c.ExeSHA256 = "abc" }, ResolverCodeContractInvalid},
		{"bad-hash-nonhex", func(c *SrtContract) { c.ExeSHA256 = strings.Repeat("z", 64) }, ResolverCodeContractInvalid},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := validContract(install)
			tc.mutate(&c)
			verifier := &fakeResolverVerifier{sha: strings.Repeat("A", 64)}
			r := NewDefaultSrtWinResolver(SrtWinResolverOptions{
				Getenv:        mapGetenv(nil),
				Registry:      &fakeSrtRegistryReader{contract: c, found: true},
				TrustVerifier: verifier,
			})
			got, err := r.Resolve()
			if err == nil {
				t.Fatalf("expected fail-closed, got %+v", got)
			}
			if code := ResolverErrorCode(err); code != tc.wantCode {
				t.Fatalf("code=%q want %q (err=%v)", code, tc.wantCode, err)
			}
			if strings.Contains(err.Error(), "LEAK") || (install != "" && strings.Contains(err.Error(), install)) {
				t.Fatalf("error leaked path: %q", err.Error())
			}
		})
	}
}

func TestSrtWinResolver_HashMismatchAndTrustFailureFailClosed(t *testing.T) {
	install := t.TempDir()
	reader := &fakeSrtRegistryReader{contract: validContract(install), found: true}
	r := NewDefaultSrtWinResolver(SrtWinResolverOptions{
		Getenv:        mapGetenv(nil),
		Registry:      reader,
		TrustVerifier: &fakeResolverVerifier{sha: strings.Repeat("B", 64)},
	})
	if _, err := r.Resolve(); err == nil || ResolverErrorCode(err) != ResolverCodeHashMismatch {
		t.Fatalf("hash mismatch err=%v code=%q", err, ResolverErrorCode(err))
	}

	reparseErr := &TrustError{Code: TrustCodeReparseRejected, Reason: "injected reparse"}
	r2 := NewDefaultSrtWinResolver(SrtWinResolverOptions{
		Getenv:        mapGetenv(nil),
		Registry:      reader,
		TrustVerifier: &fakeResolverVerifier{err: reparseErr},
	})
	if _, err := r2.Resolve(); err == nil || ResolverErrorCode(err) != TrustCodeReparseRejected {
		t.Fatalf("reparse trust failure err=%v code=%q", err, ResolverErrorCode(err))
	}
}

func TestSrtWinResolver_RegistryMissingFallsBackToLegacy(t *testing.T) {
	legacy := filepath.Join(t.TempDir(), "srt-win.exe")
	verifier := &fakeResolverVerifier{sha: strings.Repeat("A", 64)}
	reader := &fakeSrtRegistryReader{found: false}
	r := NewDefaultSrtWinResolver(SrtWinResolverOptions{
		Getenv:            mapGetenv(nil),
		Registry:          reader,
		TrustVerifier:     verifier,
		LegacyDefaultPath: legacy,
	})
	got, err := r.Resolve()
	if err != nil {
		t.Fatalf("legacy fallback: %v", err)
	}
	if got.Source != SrtWinSourceLegacy || !strings.EqualFold(got.Path, legacy) {
		t.Fatalf("resolved=%+v", got)
	}
	if got.Warning == "" || !strings.Contains(strings.ToLower(got.Warning), "legacy") {
		t.Fatalf("legacy warning missing: %q", got.Warning)
	}
	if reader.calls != 1 || len(verifier.paths) != 1 {
		t.Fatalf("registry calls=%d verifier calls=%d", reader.calls, len(verifier.paths))
	}

	// Explicitly disabling legacy fallback must fail with the structured code.
	rStrict := NewDefaultSrtWinResolver(SrtWinResolverOptions{
		Getenv:                mapGetenv(nil),
		Registry:              &fakeSrtRegistryReader{found: false},
		TrustVerifier:         verifier,
		LegacyDefaultPath:     legacy,
		DisableLegacyFallback: true,
	})
	if _, err := rStrict.Resolve(); err == nil || ResolverErrorCode(err) != ResolverCodeContractMissing {
		t.Fatalf("strict missing registry err=%v code=%q", err, ResolverErrorCode(err))
	}
}

func TestSrtWinResolver_EnvOverrideRequiresExplicitSwitch(t *testing.T) {
	install := t.TempDir()
	envPath := filepath.Join(t.TempDir(), "env-srt-win.exe")
	reader := &fakeSrtRegistryReader{contract: validContract(install), found: true}
	verifier := &fakeResolverVerifier{sha: strings.Repeat("A", 64)}

	// Env path without explicit switch is ignored; registry remains authoritative.
	r := NewDefaultSrtWinResolver(SrtWinResolverOptions{
		Getenv: mapGetenv(map[string]string{
			SandboxEnvSrtWinPath: envPath,
		}),
		Registry:      reader,
		TrustVerifier: verifier,
	})
	got, err := r.Resolve()
	if err != nil {
		t.Fatalf("resolve registry with ignored env: %v", err)
	}
	if got.Source != SrtWinSourceRegistry || !strings.EqualFold(got.Path, filepath.Join(install, SrtExecutableName)) {
		t.Fatalf("env path overrode registry: %+v", got)
	}
	if !strings.Contains(got.Warning, "ignored") {
		t.Fatalf("ignored override warning missing: %q", got.Warning)
	}
	for _, p := range verifier.paths {
		if strings.EqualFold(p, envPath) {
			t.Fatalf("ignored env path was verified: %v", verifier.paths)
		}
	}

	// Explicit switch enables the override, but full trust verification still runs.
	verifier2 := &fakeResolverVerifier{sha: strings.Repeat("A", 64)}
	r2 := NewDefaultSrtWinResolver(SrtWinResolverOptions{
		Getenv: mapGetenv(map[string]string{
			SandboxEnvSrtWinPath:     envPath,
			SandboxEnvSrtWinOverride: "1",
		}),
		Registry:      reader,
		TrustVerifier: verifier2,
	})
	got2, err := r2.Resolve()
	if err != nil {
		t.Fatalf("resolve explicit override: %v", err)
	}
	if got2.Source != SrtWinSourceOverride || !strings.EqualFold(got2.Path, envPath) {
		t.Fatalf("explicit override result=%+v", got2)
	}
	if len(verifier2.paths) != 1 || !strings.EqualFold(verifier2.paths[0], envPath) {
		t.Fatalf("override did not run trust verification: %v", verifier2.paths)
	}

	// Explicit override still fails closed when trust verification fails.
	r3 := NewDefaultSrtWinResolver(SrtWinResolverOptions{
		Getenv: mapGetenv(map[string]string{
			SandboxEnvSrtWinPath:     envPath,
			SandboxEnvSrtWinOverride: "1",
		}),
		Registry: reader,
		TrustVerifier: &fakeResolverVerifier{err: &TrustError{
			Code:   TrustCodeHashMismatch,
			Reason: "injected",
		}},
	})
	if _, err := r3.Resolve(); err == nil || ResolverErrorCode(err) != TrustCodeHashMismatch {
		t.Fatalf("override trust failure err=%v code=%q", err, ResolverErrorCode(err))
	}

	// Explicit switch without a path fails closed.
	r4 := NewDefaultSrtWinResolver(SrtWinResolverOptions{
		Getenv: mapGetenv(map[string]string{
			SandboxEnvSrtWinOverride: "1",
		}),
		Registry:      reader,
		TrustVerifier: verifier,
	})
	if _, err := r4.Resolve(); err == nil || ResolverErrorCode(err) != ResolverCodeOverridePathMissing {
		t.Fatalf("override missing path err=%v code=%q", err, ResolverErrorCode(err))
	}
}

func TestSrtWinResolver_RegistryReadErrorFailsClosed(t *testing.T) {
	verifier := &fakeResolverVerifier{sha: strings.Repeat("A", 64)}
	r := NewDefaultSrtWinResolver(SrtWinResolverOptions{
		Getenv:        mapGetenv(nil),
		Registry:      &fakeSrtRegistryReader{found: true, err: errors.New("registry failure LEAK")},
		TrustVerifier: verifier,
	})
	_, err := r.Resolve()
	if err == nil || ResolverErrorCode(err) != ResolverCodeRegistryReadFailed {
		t.Fatalf("registry read error err=%v code=%q", err, ResolverErrorCode(err))
	}
	if strings.Contains(err.Error(), "LEAK") {
		t.Fatalf("error leaked underlying detail: %q", err.Error())
	}
	if len(verifier.paths) != 0 {
		t.Fatalf("verifier called despite registry read error: %v", verifier.paths)
	}
}
