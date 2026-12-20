package core

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"pieqi/internal/sandbox"

	"github.com/chenys101/pieqi/sandboxd/doctor"
)

func TestSandboxWiring_DefaultRealProbeConfigMapping(t *testing.T) {
	dataRoot := t.TempDir()
	tmp := t.TempDir()
	helper := filepath.Join(tmp, "pieqi-helper.exe")
	if err := os.WriteFile(helper, []byte("placeholder"), 0o755); err != nil {
		t.Fatal(err)
	}
	tokenProbe := filepath.Join(tmp, "pieqi-token-probe.exe")
	if err := os.WriteFile(tokenProbe, []byte("placeholder"), 0o755); err != nil {
		t.Fatal(err)
	}
	pipe := `\\.\pipe\pieqi-doctor-map-test`
	opts := SandboxWiringOptions{
		Enabled:                    true,
		DataRoot:                   dataRoot,
		DoctorFSHelperExe:          helper,
		DoctorFSHelperArgs:         []string{"fs-helper"},
		DoctorTokenProbeExe:        tokenProbe,
		DoctorControlPlanePipeName: pipe,
		DoctorSrtWinPath:           `C:\ProgramData\pqsrt\srt-win.exe`,
		DoctorSandboxSID:           "S-1-5-21-1-2-3-1001",
		DoctorHolderPID:            4242,
		DoctorProbeTimeout:         7 * time.Second,
	}
	cfg, err := resolveSandboxDoctorRealProbeConfig(opts)
	if err != nil {
		t.Fatalf("resolveSandboxDoctorRealProbeConfig: %v", err)
	}
	if cfg.TempRoot != filepath.Join(dataRoot, "sandbox", "doctor-tmp") {
		t.Fatalf("TempRoot=%q", cfg.TempRoot)
	}
	if cfg.FSHelperExe != helper || len(cfg.FSHelperArgs) != 1 || cfg.FSHelperArgs[0] != "fs-helper" {
		t.Fatalf("fshelper mapping wrong: exe=%q args=%v", cfg.FSHelperExe, cfg.FSHelperArgs)
	}
	if cfg.TokenProbeExe != tokenProbe {
		t.Fatalf("token probe mapping wrong: exe=%q want %q", cfg.TokenProbeExe, tokenProbe)
	}
	if cfg.ControlPlanePipeName != pipe {
		t.Fatalf("pipe=%q want %q", cfg.ControlPlanePipeName, pipe)
	}
	if cfg.SrtWinPath != `C:\ProgramData\pqsrt\srt-win.exe` || cfg.SandboxSID != "S-1-5-21-1-2-3-1001" || cfg.HolderPID != 4242 {
		t.Fatalf("acl mapping wrong: srt=%q sid=%q holder=%d", cfg.SrtWinPath, cfg.SandboxSID, cfg.HolderPID)
	}
	if cfg.Timeout != 7*time.Second {
		t.Fatalf("RealProbeConfig.Timeout=%s want 7s (probe_timeout must be wired)", cfg.Timeout)
	}

	probes, err := defaultSandboxDoctorProbes(context.Background(), opts)
	if err != nil {
		t.Fatalf("defaultSandboxDoctorProbes: %v", err)
	}
	if len(probes) != len(doctor.StandardProbeSpecs()) {
		t.Fatalf("probes=%d want %d", len(probes), len(doctor.StandardProbeSpecs()))
	}
	seen := map[string]bool{}
	for _, p := range probes {
		seen[p.Spec().Name] = true
	}
	for _, p := range probes {
		want := 7 * time.Second
		if p.Spec().Name == doctor.ProbeNetworkOutboundDenied {
			want = 90 * time.Second
		}
		if p.Spec().Timeout != want {
			t.Fatalf("probe %s timeout=%s want %s", p.Spec().Name, p.Spec().Timeout, want)
		}
	}
	for _, name := range []string{
		doctor.ProbeBackendAvailable,
		doctor.ProbeACLWorkReadAllowed,
		doctor.ProbeACLSecretReadDenied,
		doctor.ProbeACLOutsideWriteDenied,
		doctor.ProbeFSHelperReachable,
		doctor.ProbeControlPlaneReachable,
		doctor.ProbeHostSecretReadDenied,
		doctor.ProbeManagementIsolation,
		doctor.ProbeNetworkOutboundDenied,
		doctor.ProbeEnvNoHostCredentials,
	} {
		if !seen[name] {
			t.Fatalf("default real probes missing %q (got %v)", name, seen)
		}
	}
}

func TestSandboxWiring_DefaultRealProbeConfigFailClosedNoSideEffects(t *testing.T) {
	helper := filepath.Join(t.TempDir(), "pieqi-helper.exe")
	if err := os.WriteFile(helper, []byte("placeholder"), 0o755); err != nil {
		t.Fatal(err)
	}
	validPipe := `\\.\pipe\pieqi-doctor-failclosed-test`
	missingHelper := filepath.Join(t.TempDir(), "missing-helper.exe")
	helperDir := t.TempDir()
	cases := []struct {
		name   string
		mutate func(*SandboxWiringOptions)
		leak   string
	}{
		{"missing-pipe", func(o *SandboxWiringOptions) { o.DoctorControlPlanePipeName = "" }, ""},
		{"invalid-pipe", func(o *SandboxWiringOptions) { o.DoctorControlPlanePipeName = "not-a-pipe-LEAKME" }, "not-a-pipe-LEAKME"},
		{"missing-fshelper", func(o *SandboxWiringOptions) { o.DoctorFSHelperExe = "" }, ""},
		{"missing-fshelper-file", func(o *SandboxWiringOptions) { o.DoctorFSHelperExe = missingHelper }, missingHelper},
		{"fshelper-directory", func(o *SandboxWiringOptions) { o.DoctorFSHelperExe = helperDir }, helperDir},
		{"missing-tokenprobe-file", func(o *SandboxWiringOptions) { o.DoctorTokenProbeExe = missingHelper }, missingHelper},
		{"tokenprobe-directory", func(o *SandboxWiringOptions) { o.DoctorTokenProbeExe = helperDir }, helperDir},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store, dataRoot := newWiringTestStore(t)
			opts := baseWiringOpts(store, dataRoot, sandbox.NewFakeACLBackend(), nil)
			opts.DoctorProbes = nil
			opts.DoctorProbeBuilder = nil
			opts.DoctorFSHelperExe = helper
			opts.DoctorFSHelperArgs = []string{"fs-helper"}
			opts.DoctorTokenProbeExe = helper
			opts.DoctorControlPlanePipeName = validPipe
			opts.DoctorSrtWinPath = `C:\ProgramData\pqsrt\srt-win.exe`
			opts.DoctorSandboxSID = "S-1-5-21-1-2-3-1001"
			opts.DoctorHolderPID = 4242
			tc.mutate(&opts)
			rt, err := AssembleSandboxRuntime(context.Background(), opts)
			if rt != nil || err == nil {
				t.Fatalf("expected fail-closed: rt=%v err=%v", rt, err)
			}
			if got := SandboxWiringErrorCode(err); got != SandboxWiringCodeDoctorConfigInvalid {
				t.Fatalf("code=%q want %q (err=%v)", got, SandboxWiringCodeDoctorConfigInvalid, err)
			}
			if tc.leak != "" && strings.Contains(err.Error(), tc.leak) {
				t.Fatalf("error leaked %q: %q", tc.leak, err.Error())
			}
			if _, statErr := os.Stat(filepath.Join(dataRoot, "sandbox")); !os.IsNotExist(statErr) {
				t.Fatalf("doctor config failure created sandbox dir: %v", statErr)
			}
		})
	}
}
