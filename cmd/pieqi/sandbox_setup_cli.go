package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"pieqi/internal/sandbox"
)

// `pieqi sandbox setup`（契约 v5 P2，写侧）：管理员/提权执行安装目录 ACL 加固 +
// HKLM\SOFTWARE\pieqi\srt 注册。只读诊断仍走 status/doctor；setup 不受
// sandbox.enabled=false 限制（不加载业务配置）。
//
// 退出码：0 成功；1 失败（结构化 reason_code，例如 elevation_required）；2 用法错误。
// 依赖全部可注入，单测不访问真实 HKLM / 不修改真实 ACL。

var sandboxSetupDepsFactory = defaultSandboxSetupDeps

func defaultSandboxSetupDeps() sandbox.SetupDeps {
	getenv := os.Getenv
	verifier := defaultSandboxTrustVerifier()
	// Final verification specifically checks the registry contract: mask the
	// operational override env vars so the resolver exercises HKLM\SOFTWARE\pieqi\srt.
	resolverGetenv := func(key string) string {
		if key == sandbox.SandboxEnvSrtWinOverride || key == sandbox.SandboxEnvSrtWinPath {
			return ""
		}
		return getenv(key)
	}
	resolver := sandbox.NewDefaultSrtWinResolver(sandbox.SrtWinResolverOptions{
		Getenv:                resolverGetenv,
		Registry:              sandbox.NewPlatformSrtRegistryReader(),
		TrustVerifier:         verifier,
		DisableLegacyFallback: true,
	})
	return sandbox.SetupDeps{
		Elevation:     sandbox.NewPlatformElevationChecker(),
		ACL:           sandbox.NewPlatformACLController(),
		Registry:      sandbox.NewPlatformSetupRegistry(),
		TrustVerifier: verifier,
		SIDDiscoverer: sandbox.DefaultPlatformSIDDiscoverer(),
		ExeStatus:     sandbox.DefaultPlatformExeStatusQuerier(),
		Resolver:      resolver,
		Getenv:        getenv,
	}
}

func runSandboxSetup(args []string, out, errOut io.Writer) int {
	return runSandboxSetupWith(args, out, errOut, sandboxSetupDepsFactory())
}

func runSandboxSetupWith(args []string, out, errOut io.Writer, deps sandbox.SetupDeps) int {
	fs := flag.NewFlagSet("sandbox setup", flag.ContinueOnError)
	fs.SetOutput(errOut)
	fs.Usage = func() {
		fmt.Fprintln(errOut, "usage: pieqi sandbox setup [--register|--migrate] [--install-dir <abs>] [--version <v>] [--force] [--json]")
		fmt.Fprintln(errOut, "  default action (no action flag) is --register; --migrate is an alias for --register")
		fmt.Fprintln(errOut, "  exit codes: 0 success, 1 failed (reason_code in output, e.g. elevation_required), 2 usage error")
	}
	_ = fs.Bool("register", false, "register srt-win installation (default action)")
	_ = fs.Bool("migrate", false, "migration alias for --register")
	installDir := fs.String("install-dir", "", "local absolute install directory containing srt-win.exe (default: legacy C:\\ProgramData\\pqsrt)")
	version := fs.String("version", "", "explicit srt-win version (default: status query or placeholder)")
	force := fs.Bool("force", false, "replace an inconsistent existing registry contract")
	asJSON := fs.Bool("json", false, "output machine-readable JSON")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintln(errOut, "sandbox setup: unexpected positional arguments")
		return 2
	}
	opts := sandbox.SetupOptions{
		Action:     sandbox.SetupActionRegister,
		InstallDir: strings.TrimSpace(*installDir),
		Version:    strings.TrimSpace(*version),
		Force:      *force,
	}
	res := sandbox.RunSetup(opts, deps)
	if *asJSON {
		if code := writeJSONOut(out, res); code != 0 {
			return code
		}
	} else {
		_, _ = io.WriteString(out, sandbox.FormatSetupText(res))
	}
	if !res.OK {
		return 1
	}
	return 0
}
