// Command sandboxd provides the minimal version/capability queries and a
// foreground local control-pipe host (run). It does not install anything,
// does not register login autostart, does not control system services and
// does not elevate.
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

	"github.com/chenys101/pieqi/sandboxd/contract"
	"github.com/chenys101/pieqi/sandboxd/controlpipe"
	"github.com/chenys101/pieqi/sandboxd/daemon"
	"github.com/chenys101/pieqi/sandboxd/version"
)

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
	if len(args) > 0 && args[0] == "run" {
		return runDaemonCommand(ctx, args[1:], stdout, stderr)
	}
	return runQueryCommand(args, stdout, stderr)
}

func runQueryCommand(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("sandboxd", flag.ContinueOnError)
	fs.SetOutput(stderr)
	showVersion := fs.Bool("version", false, "print sandboxd version")
	showCapabilities := fs.Bool("capabilities", false, "print versioned contract capability profile as JSON")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "usage: sandboxd [-version] [-capabilities] | sandboxd run [flags]")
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
	stateDir := fs.String("state-dir", "", "isolated state directory (required; never a real user home by default)")
	pipeName := fs.String("pipe-name", "", "local control pipe name (required unless --user-sid is set)")
	userSID := fs.String("user-sid", "", "current user SID (optional on Windows; resolved from process token when empty)")
	selfTestTimeout := fs.Duration("self-test-timeout", 0, "maximum selftest duration (0 uses the control-plane default)")
	var sandboxSIDs stringListFlag
	var sandboxAccounts stringListFlag
	fs.Var(&sandboxSIDs, "sandbox-sid", "sandbox SID denied on the pipe DACL (repeatable)")
	fs.Var(&sandboxAccounts, "sandbox-account", "sandbox account denied on the pipe DACL (repeatable)")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "usage: sandboxd run --state-dir DIR --pipe-name NAME --sandbox-sid SID ...")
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
	if strings.TrimSpace(*stateDir) == "" {
		fmt.Fprintln(stderr, "sandboxd run: --state-dir is required")
		return 2
	}
	if len(sandboxSIDs) == 0 && len(sandboxAccounts) == 0 {
		fmt.Fprintln(stderr, "sandboxd run: at least one --sandbox-sid or --sandbox-account is required")
		return 2
	}
	if *selfTestTimeout < 0 {
		fmt.Fprintln(stderr, "sandboxd run: --self-test-timeout must not be negative")
		return 2
	}
	cfg := daemon.Config{
		StateDir: *stateDir,
		PipeName: *pipeName,
		Security: controlpipe.SecurityConfig{
			UserSID:         *userSID,
			SandboxSIDs:     []string(sandboxSIDs),
			SandboxAccounts: []string(sandboxAccounts),
		},
		SelfTestTimeout: *selfTestTimeout,
	}
	d, err := daemon.New(cfg)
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
