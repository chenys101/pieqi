package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"text/tabwriter"

	"pieqi/internal/config"
	"pieqi/internal/sandbox"
)

// runSandbox 是 `pieqi sandbox paths discover|plan|apply|check|explain` 子命令入口。
// 只读/计划（M2-1）：不调用 srt-win/acl grant、不写真实系统 ACL。
func runSandbox(args []string) int {
	return runSandboxWith(args, os.Stdout, os.Stderr)
}

// runSandboxWith 是 `pieqi sandbox ...` 子命令入口：
//   - `sandbox paths discover|plan|apply|check|explain`（M2-1 只读/计划）；
//   - `sandbox g3c diagnose`（M3-7 G3-C opt-in 覆盖率诊断，默认 enabled=false 时零副作用）；
//   - `sandbox status` / `sandbox doctor`（契约 v5 P2 只读部署契约诊断，enabled=false 也可运行）；
//   - `sandbox setup --register|--migrate|--upgrade|--uninstall`（契约 v5 P2/P4：提权检查 → ACL 加固 → 信任校验 → 注册表登记/升级；卸载先清 pieqi 持久 grant 再删注册键；非提权零副作用失败）。
func runSandboxWith(args []string, out, errOut io.Writer) int {
	const usage = "usage: pieqi sandbox paths discover|plan|apply|check|explain [flags] | pieqi sandbox g3c diagnose [flags] | pieqi sandbox status [--json] | pieqi sandbox doctor [--json] | pieqi sandbox setup [--register|--migrate|--upgrade|--uninstall] [--install-dir <abs>] [--version <v>] [--force] [--json]"
	if len(args) >= 1 {
		switch args[0] {
		case "g3c":
			return runSandboxG3C(args[1:], out, errOut)
		case "status":
			return runSandboxStatusWith(args[1:], out, errOut, sandboxStatusDepsFactory())
		case "doctor":
			return runSandboxDoctorWith(args[1:], out, errOut, sandboxStatusDepsFactory())
		case "setup":
			return runSandboxSetup(args[1:], out, errOut)
		}
	}
	if len(args) < 1 || args[0] != "paths" {
		fmt.Fprintln(errOut, usage)
		return 2
	}
	if len(args) < 2 {
		fmt.Fprintln(errOut, usage)
		return 2
	}
	action := args[1]
	rest := args[2:]
	switch action {
	case "discover":
		return sandboxPathsDiscover(rest, out, errOut)
	case "plan":
		return sandboxPathsPlan(rest, out, errOut)
	case "apply":
		return sandboxPathsApply(rest, out, errOut)
	case "check":
		return sandboxPathsCheck(rest, out, errOut)
	case "explain":
		return sandboxPathsExplain(rest, out, errOut)
	default:
		fmt.Fprintf(errOut, "unknown sandbox paths action %q\n", action)
		return 2
	}
}

func sandboxPathSpecsFromConfig() ([]sandbox.PathSpec, map[string]string, error) {
	cfgPath := os.Getenv("PIEQI_CONFIG")
	if cfgPath == "" {
		cfgPath = "config.yaml"
	}
	if _, err := os.Stat(cfgPath); err != nil {
		if os.IsNotExist(err) {
			return sandbox.DefaultPathSpecs(), nil, nil
		}
		return nil, nil, err
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return nil, nil, fmt.Errorf("load config: %w", err)
	}
	if len(cfg.Sandbox.Paths) == 0 {
		return sandbox.DefaultPathSpecs(), cfg.Sandbox.Overrides, nil
	}
	specs := make([]sandbox.PathSpec, 0, len(cfg.Sandbox.Paths))
	for key, sp := range cfg.Sandbox.Paths {
		ks := sp.Key
		if ks == "" && (sp.From == "go_env" || sp.From == "npm_config") {
			ks = key
		}
		specs = append(specs, sandbox.PathSpec{
			Key: key, From: sp.From, KeyName: ks, Name: sp.Name, Mode: sp.Mode,
		})
	}
	return specs, cfg.Sandbox.Overrides, nil
}

func writeJSONOut(out io.Writer, v any) int {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	_, _ = fmt.Fprintln(out, string(b))
	return 0
}

func sandboxPathsDiscover(args []string, out, errOut io.Writer) int {
	fs := flag.NewFlagSet("sandbox paths discover", flag.ContinueOnError)
	fs.SetOutput(errOut)
	asJSON := fs.Bool("json", false, "output JSON")
	write := fs.Bool("write", false, "write snapshot to data root")
	dataRoot := fs.String("data-root", "", "data root (default PIEQI_HOME/~/.pieqi)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	root := resolveSandboxDataRoot(*dataRoot)
	specs, overrides, err := sandboxPathSpecsFromConfig()
	if err != nil {
		fmt.Fprintln(errOut, err)
		return 1
	}
	snap := sandbox.DiscoverPaths(context.Background(), specs, overrides, sandbox.ExecProber{})
	if *write {
		if err := sandbox.SaveSnapshot(sandbox.SnapshotPath(root), snap); err != nil {
			fmt.Fprintln(errOut, err)
			return 1
		}
	}
	if *asJSON {
		return writeJSONOut(out, snap)
	}
	printPathSnapshotTable(out, snap)
	return 0
}

func sandboxPathsPlan(args []string, out, errOut io.Writer) int {
	fs := flag.NewFlagSet("sandbox paths plan", flag.ContinueOnError)
	fs.SetOutput(errOut)
	asJSON := fs.Bool("json", false, "output JSON")
	write := fs.Bool("write", false, "write plan JSON to data root")
	dataRoot := fs.String("data-root", "", "data root")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	root := resolveSandboxDataRoot(*dataRoot)
	snapPath := sandbox.SnapshotPath(root)
	snap, err := sandbox.LoadSnapshot(snapPath)
	if err != nil {
		fmt.Fprintf(errOut, "load snapshot %s: %v (run discover --write first)\n", snapPath, err)
		return 1
	}
	plan := sandbox.BuildPlan(snapPath, snap)
	if *write {
		if err := sandbox.SavePlan(sandbox.PlanPath(root), plan); err != nil {
			fmt.Fprintln(errOut, err)
			return 1
		}
	}
	if *asJSON {
		return writeJSONOut(out, plan)
	}
	printGrantPlanTable(out, plan)
	return 0
}

func sandboxPathsApply(args []string, out, errOut io.Writer) int {
	fs := flag.NewFlagSet("sandbox paths apply", flag.ContinueOnError)
	fs.SetOutput(errOut)
	asJSON := fs.Bool("json", false, "output JSON")
	_ = fs.Bool("yes", false, "accepted for compatibility (M2-1 applies plan JSON only)")
	dataRoot := fs.String("data-root", "", "data root")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	root := resolveSandboxDataRoot(*dataRoot)
	snapPath := sandbox.SnapshotPath(root)
	snap, err := sandbox.LoadSnapshot(snapPath)
	if err != nil {
		fmt.Fprintf(errOut, "load snapshot %s: %v (run discover --write first)\n", snapPath, err)
		return 1
	}
	plan, err := sandbox.ApplyPlan(snapPath, sandbox.PlanPath(root), snap)
	if err != nil {
		fmt.Fprintln(errOut, err)
		return 1
	}
	if *asJSON {
		return writeJSONOut(out, plan)
	}
	fmt.Fprintf(out, "plan written: %s (acl_applied=%v backend=%s)\n", sandbox.PlanPath(root), plan.ACLApplied, plan.Backend)
	printGrantPlanTable(out, plan)
	return 0
}

func sandboxPathsCheck(args []string, out, errOut io.Writer) int {
	fs := flag.NewFlagSet("sandbox paths check", flag.ContinueOnError)
	fs.SetOutput(errOut)
	asJSON := fs.Bool("json", false, "output JSON")
	dataRoot := fs.String("data-root", "", "data root")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	root := resolveSandboxDataRoot(*dataRoot)
	snapPath := sandbox.SnapshotPath(root)
	res, err := sandbox.CheckSnapshot(snapPath)
	if err != nil {
		fmt.Fprintf(errOut, "check snapshot %s: %v\n", snapPath, err)
		return 1
	}
	if *asJSON {
		return writeJSONOut(out, res)
	}
	printPathCheckTable(out, res)
	return 0
}

func sandboxPathsExplain(args []string, out, errOut io.Writer) int {
	fs := flag.NewFlagSet("sandbox paths explain", flag.ContinueOnError)
	fs.SetOutput(errOut)
	asJSON := fs.Bool("json", false, "output JSON")
	dataRoot := fs.String("data-root", "", "data root")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	rest := fs.Args()
	if len(rest) < 1 {
		fmt.Fprintln(errOut, "explain: <key> is required")
		return 2
	}
	root := resolveSandboxDataRoot(*dataRoot)
	snapPath := sandbox.SnapshotPath(root)
	snap, err := sandbox.LoadSnapshot(snapPath)
	if err != nil {
		fmt.Fprintf(errOut, "load snapshot %s: %v\n", snapPath, err)
		return 1
	}
	exp, err := sandbox.ExplainPath(snap, rest[0])
	if err != nil {
		fmt.Fprintln(errOut, err)
		return 1
	}
	if *asJSON {
		return writeJSONOut(out, exp)
	}
	fmt.Fprintln(out, exp.Explanation)
	return 0
}

func resolveSandboxDataRoot(flagValue string) string {
	if s := filepath.Clean(flagValue); flagValue != "" {
		return s
	}
	return config.DefaultDataRoot()
}

func printPathSnapshotTable(out io.Writer, snap sandbox.PathsSnapshot) {
	tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "KEY\tGIVEN\tREAL\tJUNCTION\tSYMLINK\tMODE\tEXISTS\tSOURCE\tSTATUS")
	for _, e := range snap.Entries {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%v\t%v\t%s\t%v\t%s\t%s\n",
			e.Key, e.Given, e.Real, e.IsJunction, e.IsSymlink, e.Mode, e.Exists, e.Source, e.Status)
	}
	_ = tw.Flush()
}

func printGrantPlanTable(out io.Writer, plan sandbox.GrantPlan) {
	tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "KEY\tPATH\tMODE\tJUNCTION\tSYMLINK\tSOURCE\tSTATUS")
	for _, it := range plan.Items {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%v\t%v\t%s\t%s\n",
			it.Key, it.Path, it.Mode, it.IsJunction, it.IsSymlink, it.Source, it.Status)
	}
	_ = tw.Flush()
}

func printPathCheckTable(out io.Writer, res sandbox.PathCheckResult) {
	tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "KEY\tPATH\tMODE\tEXISTS\tSTATUS\tREASON")
	for _, e := range res.Entries {
		p := e.Real
		if p == "" {
			p = e.Given
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%v\t%s\t%s\n", e.Key, p, e.Mode, e.Exists, e.Status, e.Reason)
	}
	_ = tw.Flush()
}
