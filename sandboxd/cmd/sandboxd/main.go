// Command sandboxd provides the minimal version/capability queries, a
// configuration validator and a foreground local control-pipe host (run). It
// does not install anything, does not register login autostart, does not
// control system services and does not elevate.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	sandboxconfig "github.com/chenys101/pieqi/sandboxd/config"
	"github.com/chenys101/pieqi/sandboxd/contract"
	"github.com/chenys101/pieqi/sandboxd/daemon"
	"github.com/chenys101/pieqi/sandboxd/trust"
	"github.com/chenys101/pieqi/sandboxd/version"
	"github.com/chenys101/pieqi/sandboxd/winwinsta"
)

// attachUnifiedDeployment resolves the machine-level srt-win deployment (and
// sandbox SID from the trust-verified executable) when real doctor probes are
// configured, so doctor.real_probes.srt_win_path/sandbox_sid are validated
// against the single unified authority instead of becoming a second one.
func attachUnifiedDeployment(opts *sandboxconfig.ResolveOptions) error {
	doctorFile := opts.Overrides.Doctor
	if doctorFile == nil && opts.File != nil {
		doctorFile = opts.File.Doctor
	}
	if doctorFile == nil || !doctorFile.AllowRealProbes || doctorFile.RealProbes == nil {
		return nil
	}
	resolver := trust.NewSrtWinResolver(trust.SrtWinResolverOptions{})
	resolved, err := resolver.Resolve()
	if err != nil {
		code := trust.ResolverErrorCode(err)
		if code == "" {
			code = "srt_unresolved"
		}
		return fmt.Errorf("unified srt-win deployment resolution failed (%s)", code)
	}
	sid, err := trust.DiscoverStatusSID(resolved.Path, 10*time.Second)
	if err != nil {
		code := trust.SIDErrorCode(err)
		if code == "" {
			if tcode := trust.ErrorCode(err); tcode != "" {
				code = tcode
			} else {
				code = trust.CodeSIDDiscoveryFailed
			}
		}
		return fmt.Errorf("unified sandbox SID resolution failed (%s)", code)
	}
	opts.Deployment = &sandboxconfig.Deployment{
		SrtWinPath: resolved.Path,
		SandboxSID: sid,
	}
	return nil
}

type capabilityInfo struct {
	Version  string                 `json:"version"`
	Module   string                 `json:"module"`
	Contract int                    `json:"contract_version"`
	Profile  contract.ServerProfile `json:"profile"`
	Daemon   bool                   `json:"daemon_implemented"`
}

type stringListFlag []string

func (s *stringListFlag) String() string { return strings.Join(*s, ",") }

func (s *stringListFlag) Set(v string) error {
	v = strings.TrimSpace(v)
	if v == "" {
		return fmt.Errorf("empty value")
	}
	*s = append(*s, v)
	return nil
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	os.Exit(runCLI(ctx, os.Args[1:], os.Stdout, os.Stderr))
}

func runCLI(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 {
		switch args[0] {
		case winwinsta.HelperSubcommand:
			return winwinsta.RunHelper(args[1:])
		case "run":
			return runDaemonCommand(ctx, args[1:], stdout, stderr)
		case "config":
			if len(args) > 1 && args[1] == "validate" {
				return runConfigValidateCommand(args[2:], stdout, stderr)
			}
			fmt.Fprintln(stderr, "sandboxd config: subcommand must be 'validate'")
			return 2
		}
	}
	return runQueryCommand(args, stdout, stderr)
}

func runQueryCommand(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("sandboxd", flag.ContinueOnError)
	fs.SetOutput(stderr)
	showVersion := fs.Bool("version", false, "print sandboxd version")
	showCapabilities := fs.Bool("capabilities", false, "print versioned contract capability profile as JSON")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "usage: sandboxd [-version] [-capabilities] | sandboxd run [flags] | sandboxd config validate --config FILE")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "sandboxd: unexpected arguments %v\n", fs.Args())
		fs.Usage()
		return 2
	}
	switch {
	case *showVersion:
		fmt.Fprintf(stdout, "sandboxd %s (contract %d)\n", version.Version, version.ContractVersion())
		return 0
	case *showCapabilities:
		info := capabilityInfo{
			Version:  version.Version,
			Module:   version.ModulePath,
			Contract: version.ContractVersion(),
			Profile: contract.ServerProfile{
				Versions: contract.VersionRange{Min: contract.ContractVersion, Max: contract.ContractVersion},
				Features: nil,
				Backend:  "unimplemented",
			},
			Daemon: false,
		}
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(info); err != nil {
			fmt.Fprintf(stderr, "sandboxd: encode capabilities: %v\n", err)
			return 1
		}
		return 0
	default:
		fs.Usage()
		return 2
	}
}

func runDaemonCommand(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("sandboxd run", flag.ContinueOnError)
	fs.SetOutput(stderr)
	configPath := fs.String("config", "", "configuration JSON file (CLI flags override config values)")
	doctorConfigPath := fs.String("doctor-config", "", "doctor configuration JSON file (overrides doctor section)")
	stateDir := fs.String("state-dir", "", "isolated state directory (required; never a real user home by default)")
	pipeName := fs.String("pipe-name", "", "local control pipe name (required unless --user-sid is set)")
	fs.StringVar(pipeName, "pipe", "", "alias for --pipe-name")
	userSID := fs.String("user-sid", "", "current user SID (optional on Windows; resolved from process token when empty)")
	selfTestTimeout := fs.Duration("self-test-timeout", 0, "maximum selftest duration (0 uses the control-plane default)")
	var sandboxSIDs stringListFlag
	var sandboxAccounts stringListFlag
	fs.Var(&sandboxSIDs, "sandbox-sid", "sandbox SID denied on the pipe DACL (repeatable)")
	fs.Var(&sandboxAccounts, "sandbox-account", "sandbox account denied on the pipe DACL (repeatable)")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "usage: sandboxd run [--config FILE] [--doctor-config FILE] [--state-dir DIR] [--pipe-name NAME] [--user-sid SID] [--sandbox-sid SID ...] [--sandbox-account NAME ...] [--self-test-timeout DURATION]")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "sandboxd run: unexpected arguments %v\n", fs.Args())
		fs.Usage()
		return 2
	}
	setFlags := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { setFlags[f.Name] = true })

	var opts sandboxconfig.ResolveOptions
	if setFlags["config"] {
		if strings.TrimSpace(*configPath) == "" {
			fmt.Fprintln(stderr, "sandboxd run: --config requires a file path")
			return 2
		}
		f, err := sandboxconfig.LoadFile(*configPath)
		if err != nil {
			fmt.Fprintf(stderr, "sandboxd run: %v\n", err)
			return 2
		}
		opts.File = f
	}
	if setFlags["doctor-config"] {
		if strings.TrimSpace(*doctorConfigPath) == "" {
			fmt.Fprintln(stderr, "sandboxd run: --doctor-config requires a file path")
			return 2
		}
		df, err := sandboxconfig.LoadDoctorFile(*doctorConfigPath)
		if err != nil {
			fmt.Fprintf(stderr, "sandboxd run: %v\n", err)
			return 2
		}
		opts.Overrides.Doctor = df
	}
	if setFlags["state-dir"] {
		v := *stateDir
		opts.Overrides.StateDir = &v
	}
	if setFlags["pipe-name"] || setFlags["pipe"] {
		v := *pipeName
		opts.Overrides.PipeName = &v
	}
	if setFlags["user-sid"] {
		v := *userSID
		opts.Overrides.UserSID = &v
	}
	if setFlags["sandbox-sid"] {
		opts.Overrides.SandboxSIDs = append([]string(nil), sandboxSIDs...)
	}
	if setFlags["sandbox-account"] {
		opts.Overrides.SandboxAccounts = append([]string(nil), sandboxAccounts...)
	}
	if setFlags["self-test-timeout"] {
		v := *selfTestTimeout
		opts.Overrides.SelfTestTimeout = &v
	}

	if err := attachUnifiedDeployment(&opts); err != nil {
		fmt.Fprintf(stderr, "sandboxd run: %v\n", err)
		return 2
	}
	resolved, err := sandboxconfig.Resolve(opts)
	if err != nil {
		fmt.Fprintf(stderr, "sandboxd run: %v\n", err)
		return 2
	}
	d, err := daemon.New(resolved.DaemonConfig())
	if err != nil {
		fmt.Fprintf(stderr, "sandboxd run: %v\n", err)
		if daemon.CodeOf(err) == daemon.CodeInvalidConfig {
			return 2
		}
		return 1
	}
	if err := d.Run(ctx); err != nil {
		fmt.Fprintf(stderr, "sandboxd run: %v\n", err)
		if daemon.CodeOf(err) == daemon.CodeInvalidConfig {
			return 2
		}
		return 1
	}
	return 0
}

func runConfigValidateCommand(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("sandboxd config validate", flag.ContinueOnError)
	fs.SetOutput(stderr)
	configPath := fs.String("config", "", "configuration JSON file to validate (required)")
	doctorConfigPath := fs.String("doctor-config", "", "doctor configuration JSON file (overrides doctor section)")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "usage: sandboxd config validate --config FILE [--doctor-config FILE]")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "sandboxd config validate: unexpected arguments %v\n", fs.Args())
		fs.Usage()
		return 2
	}
	setFlags := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { setFlags[f.Name] = true })
	if strings.TrimSpace(*configPath) == "" {
		fmt.Fprintln(stderr, "sandboxd config validate: --config is required")
		return 2
	}
	file, err := sandboxconfig.LoadFile(*configPath)
	if err != nil {
		fmt.Fprintf(stderr, "sandboxd config validate: %v\n", err)
		return 2
	}
	opts := sandboxconfig.ResolveOptions{File: file}
	if setFlags["doctor-config"] {
		if strings.TrimSpace(*doctorConfigPath) == "" {
			fmt.Fprintln(stderr, "sandboxd config validate: --doctor-config requires a file path")
			return 2
		}
		df, err := sandboxconfig.LoadDoctorFile(*doctorConfigPath)
		if err != nil {
			fmt.Fprintf(stderr, "sandboxd config validate: %v\n", err)
			return 2
		}
		opts.Overrides.Doctor = df
	}
	if err := attachUnifiedDeployment(&opts); err != nil {
		fmt.Fprintf(stderr, "sandboxd config validate: %v\n", err)
		return 2
	}
	resolved, err := sandboxconfig.Resolve(opts)
	if err != nil {
		fmt.Fprintf(stderr, "sandboxd config validate: %v\n", err)
		return 2
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(resolved.Summary()); err != nil {
		fmt.Fprintf(stderr, "sandboxd config validate: encode summary: %v\n", err)
		return 1
	}
	return 0
}
