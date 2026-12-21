package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"pieqi/internal/sandbox"
)

// 只读部署契约诊断（契约 v5 P2）：`pieqi sandbox status` 与 `pieqi sandbox doctor`。
//
// 两者都不安装/不提权/不修复/不写注册表/ACL/系统，也不触发真实任务或沙箱
// 执行，且在 sandbox.enabled=false 时照常可运行（不依赖服务在运行）。
// 依赖全部可注入，单测不访问真实 HKLM、不执行真实 srt-win。

const (
	sandboxCheckPass = "PASS"
	sandboxCheckFail = "FAIL"
)

type sandboxStatusDeps struct {
	Getenv        func(string) string
	Resolver      sandbox.SrtWinResolver
	TrustVerifier sandbox.TrustVerifier
	SIDDiscoverer func(srtWinPath string) (string, error)
}

// sandboxStatusDepsFactory 可在测试中替换为 fake 依赖（不访问真实注册表/srt-win）。
var sandboxStatusDepsFactory = defaultSandboxStatusDeps

func defaultSandboxStatusDeps() sandboxStatusDeps {
	getenv := os.Getenv
	verifier := defaultSandboxTrustVerifier()
	return sandboxStatusDeps{
		Getenv:        getenv,
		TrustVerifier: verifier,
		Resolver: sandbox.NewDefaultSrtWinResolver(sandbox.SrtWinResolverOptions{
			Getenv:        getenv,
			TrustVerifier: verifier,
		}),
		SIDDiscoverer: defaultSandboxSIDDiscoverer,
	}
}

func normalizeSandboxStatusDeps(deps sandboxStatusDeps) sandboxStatusDeps {
	if deps.Getenv == nil {
		deps.Getenv = os.Getenv
	}
	if deps.TrustVerifier == nil {
		deps.TrustVerifier = defaultSandboxTrustVerifier()
	}
	if deps.Resolver == nil {
		deps.Resolver = sandbox.NewDefaultSrtWinResolver(sandbox.SrtWinResolverOptions{
			Getenv:        deps.Getenv,
			TrustVerifier: deps.TrustVerifier,
		})
	}
	if deps.SIDDiscoverer == nil {
		deps.SIDDiscoverer = defaultSandboxSIDDiscoverer
	}
	return deps
}

type sandboxCheck struct {
	Name       string `json:"name"`
	Status     string `json:"status"`
	ReasonCode string `json:"reason_code,omitempty"`
	Evidence   string `json:"evidence,omitempty"`
}

type sandboxResolverReport struct {
	Status     string `json:"status"`
	Source     string `json:"source,omitempty"`
	Path       string `json:"path,omitempty"`
	Version    string `json:"version,omitempty"`
	SHA256     string `json:"sha256,omitempty"`
	Warning    string `json:"warning,omitempty"`
	ReasonCode string `json:"reason_code,omitempty"`
}

type sandboxTrustReport struct {
	Status     string `json:"status"`
	SHA256     string `json:"sha256,omitempty"`
	ReasonCode string `json:"reason_code,omitempty"`
}

type sandboxSIDReport struct {
	Status     string `json:"status"`
	Source     string `json:"source,omitempty"`
	ReasonCode string `json:"reason_code,omitempty"`
}

type sandboxDeploymentDiagnosis struct {
	Healthy     bool                  `json:"healthy"`
	ReasonCodes []string              `json:"reason_codes,omitempty"`
	Resolver    sandboxResolverReport `json:"resolver"`
	Trust       sandboxTrustReport    `json:"trust"`
	SID         sandboxSIDReport      `json:"sid"`
	Checks      []sandboxCheck        `json:"checks"`
}

func sandboxFailureCode(err error, fallback string) string {
	if code := sandbox.ResolverErrorCode(err); code != "" {
		return code
	}
	if code := sandbox.TrustErrorCode(err); code != "" {
		return code
	}
	if code := sandbox.SIDErrorCode(err); code != "" {
		return code
	}
	return fallback
}

func diagnoseSandboxDeployment(deps sandboxStatusDeps) sandboxDeploymentDiagnosis {
	deps = normalizeSandboxStatusDeps(deps)
	var diag sandboxDeploymentDiagnosis

	resolved, rerr := deps.Resolver.Resolve()
	if rerr != nil {
		code := sandboxFailureCode(rerr, "srt_unresolved")
		diag.Resolver = sandboxResolverReport{Status: sandboxCheckFail, ReasonCode: code}
		trustCode := sandbox.TrustErrorCode(rerr)
		if trustCode == "" {
			trustCode = "trust_not_verified"
		}
		diag.Trust = sandboxTrustReport{Status: sandboxCheckFail, ReasonCode: trustCode}
		diag.SID = sandboxSIDReport{Status: sandboxCheckFail, ReasonCode: "srt_unresolved"}
	} else {
		diag.Resolver = sandboxResolverReport{
			Status:  sandboxCheckPass,
			Source:  string(resolved.Source),
			Path:    resolved.Path,
			Version: resolved.Version,
			SHA256:  resolved.SHA256,
			Warning: resolved.Warning,
		}

		trusted, terr := deps.TrustVerifier.Verify(resolved.Path)
		switch {
		case terr != nil:
			code := sandbox.TrustErrorCode(terr)
			if code == "" {
				code = "unverified"
			}
			diag.Trust = sandboxTrustReport{Status: sandboxCheckFail, ReasonCode: code}
			diag.SID = sandboxSIDReport{Status: sandboxCheckFail, ReasonCode: "srt_untrusted"}
		case resolved.SHA256 != "" && trusted.SHA256 != "" && !strings.EqualFold(resolved.SHA256, trusted.SHA256):
			diag.Trust = sandboxTrustReport{Status: sandboxCheckFail, ReasonCode: sandbox.TrustCodeHashMismatch}
			diag.SID = sandboxSIDReport{Status: sandboxCheckFail, ReasonCode: "srt_untrusted"}
		default:
			sum := trusted.SHA256
			if sum == "" {
				sum = resolved.SHA256
			}
			diag.Trust = sandboxTrustReport{Status: sandboxCheckPass, SHA256: sum}
			diag.SID = diagnoseSandboxSID(deps, resolved.Path)
		}
	}

	diag.Checks = []sandboxCheck{
		{Name: "resolver", Status: diag.Resolver.Status, ReasonCode: diag.Resolver.ReasonCode, Evidence: "unified srt-win deployment resolver (registry/legacy/override)"},
		{Name: "trust", Status: diag.Trust.Status, ReasonCode: diag.Trust.ReasonCode, Evidence: "srt-win trust verification (path/reparse/hash/owner+DACL)"},
		{Name: "sid", Status: diag.SID.Status, ReasonCode: diag.SID.ReasonCode, Evidence: "sandbox principal SID discovery from verified srt-win status"},
	}
	diag.Healthy = true
	seen := map[string]struct{}{}
	for _, c := range diag.Checks {
		if c.Status != sandboxCheckPass {
			diag.Healthy = false
		}
		if c.ReasonCode != "" {
			if _, ok := seen[c.ReasonCode]; !ok {
				seen[c.ReasonCode] = struct{}{}
				diag.ReasonCodes = append(diag.ReasonCodes, c.ReasonCode)
			}
		}
	}
	return diag
}

func diagnoseSandboxSID(deps sandboxStatusDeps, srtWinPath string) sandboxSIDReport {
	if envSID := strings.TrimSpace(deps.Getenv(sandboxEnvUserSID)); envSID != "" {
		if err := sandbox.ValidateSandboxSID(envSID); err != nil {
			code := sandbox.SIDErrorCode(err)
			if code == "" {
				code = sandbox.SIDCodeInvalid
			}
			return sandboxSIDReport{Status: sandboxCheckFail, Source: "env", ReasonCode: code}
		}
		return sandboxSIDReport{Status: sandboxCheckPass, Source: "env"}
	}
	sid, err := deps.SIDDiscoverer(srtWinPath)
	if err != nil {
		code := sandbox.SIDErrorCode(err)
		if code == "" {
			code = sandbox.SIDCodeDiscoveryFailed
		}
		return sandboxSIDReport{Status: sandboxCheckFail, ReasonCode: code}
	}
	sid = strings.TrimSpace(sid)
	if err := sandbox.ValidateSandboxSID(sid); err != nil {
		code := sandbox.SIDErrorCode(err)
		if code == "" {
			code = sandbox.SIDCodeInvalid
		}
		return sandboxSIDReport{Status: sandboxCheckFail, ReasonCode: code}
	}
	return sandboxSIDReport{Status: sandboxCheckPass, Source: "discovered"}
}

func parseSandboxReadonlyFlags(name string, args []string, errOut io.Writer) (bool, bool) {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(errOut)
	asJSON := fs.Bool("json", false, "output machine-readable JSON")
	if err := fs.Parse(args); err != nil {
		return false, false
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(errOut, "%s: unexpected arguments\n", name)
		return false, false
	}
	return *asJSON, true
}

func runSandboxStatusWith(args []string, out, errOut io.Writer, deps sandboxStatusDeps) int {
	asJSON, ok := parseSandboxReadonlyFlags("sandbox status", args, errOut)
	if !ok {
		return 2
	}
	diag := diagnoseSandboxDeployment(deps)
	if asJSON {
		return writeJSONOut(out, diag)
	}
	printSandboxStatus(out, diag)
	return 0
}

func runSandboxDoctorWith(args []string, out, errOut io.Writer, deps sandboxStatusDeps) int {
	asJSON, ok := parseSandboxReadonlyFlags("sandbox doctor", args, errOut)
	if !ok {
		return 2
	}
	diag := diagnoseSandboxDeployment(deps)
	if asJSON {
		if code := writeJSONOut(out, diag); code != 0 {
			return code
		}
	} else {
		printSandboxDoctor(out, diag)
	}
	if !diag.Healthy {
		return 1
	}
	return 0
}

func runSandboxSetup(args []string, out, errOut io.Writer) int {
	_ = args
	fmt.Fprintln(errOut, "pieqi sandbox setup is not implemented yet (install/register/repair/uninstall planned for a later batch)")
	return 2
}

func sandboxBoolText(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

func printSandboxStatus(out io.Writer, diag sandboxDeploymentDiagnosis) {
	kv := func(k, v string) {
		if v != "" {
			_, _ = fmt.Fprintln(out, k+"="+v)
		}
	}
	_, _ = fmt.Fprintln(out, "SANDBOX_STATUS=1")
	kv("HEALTHY", sandboxBoolText(diag.Healthy))
	kv("RESOLVER_STATUS", diag.Resolver.Status)
	kv("RESOLVER_SOURCE", diag.Resolver.Source)
	kv("INSTALL_PATH", diag.Resolver.Path)
	kv("RESOLVER_VERSION", diag.Resolver.Version)
	kv("RESOLVER_SHA256", diag.Resolver.SHA256)
	kv("RESOLVER_WARNING", diag.Resolver.Warning)
	kv("RESOLVER_REASON_CODE", diag.Resolver.ReasonCode)
	kv("TRUST_STATUS", diag.Trust.Status)
	kv("TRUST_SHA256", diag.Trust.SHA256)
	kv("TRUST_REASON_CODE", diag.Trust.ReasonCode)
	kv("SID_STATUS", diag.SID.Status)
	kv("SID_SOURCE", diag.SID.Source)
	kv("SID_REASON_CODE", diag.SID.ReasonCode)
	if len(diag.ReasonCodes) > 0 {
		kv("REASON_CODES", strings.Join(diag.ReasonCodes, ","))
	}
}

func printSandboxDoctor(out io.Writer, diag sandboxDeploymentDiagnosis) {
	health := "healthy"
	if !diag.Healthy {
		health = "unhealthy"
	}
	_, _ = fmt.Fprintln(out, "SANDBOX_DOCTOR=1")
	_, _ = fmt.Fprintln(out, "HEALTH="+health)
	for _, c := range diag.Checks {
		line := "CHECK " + c.Name + " " + c.Status
		if c.ReasonCode != "" {
			line += " reason=" + c.ReasonCode
		}
		_, _ = fmt.Fprintln(out, line)
	}
	if len(diag.ReasonCodes) > 0 {
		_, _ = fmt.Fprintln(out, "REASON_CODES="+strings.Join(diag.ReasonCodes, ","))
	}
}
