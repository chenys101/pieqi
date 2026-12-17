package installer

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/chenys101/pieqi/sandboxd/version"
)

func scriptPath(t *testing.T) string {
	t.Helper()
	p, err := filepath.Abs(filepath.Join("..", "..", "scripts", "windows", "m5-3-installer.ps1"))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func findPowerShell(t *testing.T) string {
	t.Helper()
	for _, name := range []string{"powershell.exe", "powershell", "pwsh"} {
		if p, err := exec.LookPath(name); err == nil {
			return p
		}
	}
	t.Skip("PowerShell not available; skipping parser/dry-run execution tests")
	return ""
}

func TestInstallerScriptIsASCIIAndHasNoApplySwitch(t *testing.T) {
	p := scriptPath(t)
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("read script: %v", err)
	}
	if len(data) >= 3 && data[0] == 0xEF && data[1] == 0xBB && data[2] == 0xBF {
		t.Fatal("script must not have UTF-8 BOM")
	}
	for i, b := range data {
		if b > 127 {
			t.Fatalf("script is not pure ASCII at byte %d: %#x", i, b)
		}
	}
	text := string(data)
	paramIdx := strings.Index(text, "param(")
	if paramIdx < 0 {
		t.Fatal("param block missing")
	}
	endIdx := strings.Index(text[paramIdx:], "\n)")
	if endIdx < 0 {
		t.Fatal("param block end missing")
	}
	paramBlock := text[paramIdx : paramIdx+endIdx]
	re := regexp.MustCompile(`(?i)\[switch\]\s*\$(Apply|Install|Commit)\b`)
	if re.MatchString(paramBlock) {
		t.Fatalf("script must not expose apply/install/commit switch: %s", paramBlock)
	}
	if regexp.MustCompile(`\$(Apply|Install|Commit)`).MatchString(paramBlock) {
		t.Fatalf("param block contains forbidden variable/switch: %s", paramBlock)
	}
}

func TestInstallerScriptParserAndDryRun(t *testing.T) {
	ps := findPowerShell(t)
	p := scriptPath(t)

	parseCmd := "$p='" + strings.ReplaceAll(p, "'", "''") + "';$t=$null;$e=$null;[System.Management.Automation.Language.Parser]::ParseFile($p,[ref]$t,[ref]$e)|Out-Null;if($e.Count -gt 0){$e|ForEach-Object{Write-Output $_.Message};exit 1};exit 0"
	out, err := exec.Command(ps, "-NoProfile", "-Command", parseCmd).CombinedOutput()
	if err != nil {
		t.Fatalf("PowerShell parser errors: %v\n%s", err, out)
	}

	run := func(args ...string) string {
		t.Helper()
		full := append([]string{"-NoProfile", "-ExecutionPolicy", "Bypass", "-File", p}, args...)
		out, err := exec.Command(ps, full...).CombinedOutput()
		if err != nil {
			t.Fatalf("script %v failed: %v\n%s", args, err, out)
		}
		return string(out)
	}

	outText := run()
	for _, want := range []string{
		"M53_INSTALLER_DRY_RUN=1",
		"MODE=read-only-preflight-and-plan",
		"CHANGES_APPLIED=none",
		"REAL_ELEVATED_INSTALL_STATUS=NOT_EXECUTED",
		"SIGNING_POLICY=personal_use_unsigned_allowed_sha256_manifest_explicit_confirmation",
		"SIGNATURE_REQUIRED_DEFAULT=False",
		"UNSIGNED_ALLOWED_DEFAULT=True",
		"UNSIGNED_EXPLICIT_CONFIRMATION_REQUIRED=True",
		"AUTHENTICODE_OPTIONAL=True",
		"PRECONDITION_M5_0A=na_personal_use_unsigned_scope_decision_20261217_certificate_deferred_not_blocking",
	} {
		if !strings.Contains(outText, want) {
			t.Fatalf("dry-run output missing %q:\n%s", want, outText)
		}
	}
	if strings.Contains(outText, "M5-0A Authenticode signed installer") {
		t.Fatalf("dry-run output still contains blocking M5-0A certificate requirement:\n%s", outText)
	}
	if strings.Contains(outText, "M53_INSTALLER_COMMANDS_ONLY=1") {
		t.Fatal("default dry-run unexpectedly ran commands-only branch")
	}

	cmdOut := run("-PrintCommands")
	if !strings.Contains(cmdOut, "M53_INSTALLER_COMMANDS_ONLY=1") || !strings.Contains(cmdOut, "CMD_INSTALL=") || !strings.Contains(cmdOut, "--confirm-unsigned") {
		t.Fatalf("PrintCommands output unexpected:\n%s", cmdOut)
	}
	if strings.Contains(cmdOut, "CHANGES_APPLIED=none") {
		t.Fatal("PrintCommands should not run dry-run plan")
	}

	// Read-only preflight against temp bundle/install/state dirs.
	dir := writeBundle(t, t.TempDir(), version.Version, version.ContractVersion(), testPublisher, nil)
	installRoot := t.TempDir()
	stateRoot := t.TempDir()
	state := InstallerStateRecord{
		SchemaVersion: StateSchemaVersion,
		State:         InstallerInstalled,
		Current: &VersionRecord{
			Version: version.Version, ContractVersion: version.ContractVersion(), Publisher: testPublisher,
			Dir: "versions/" + version.Version, EntryPoint: "sandboxd.exe",
			Files:       []InstalledFile{{Path: "sandboxd.exe", Size: 1, SHA256: strings.Repeat("a", 64)}},
			InstalledAt: fixedNow,
		},
		Previous: &VersionRecord{
			Version: "0.0.9", ContractVersion: version.ContractVersion(), Publisher: testPublisher,
			Dir: "versions/0.0.9", EntryPoint: "sandboxd.exe",
			Files:       []InstalledFile{{Path: "sandboxd.exe", Size: 1, SHA256: strings.Repeat("b", 64)}},
			InstalledAt: fixedNow.Add(-time.Hour),
		},
		SandboxSID: "S-1-5-21-0-0-0-1",
	}
	stData, _ := json.Marshal(state)
	if err := os.WriteFile(filepath.Join(installRoot, "installer-state.json"), stData, 0o600); err != nil {
		t.Fatal(err)
	}
	prevExe := filepath.Join(installRoot, "versions", "0.0.9", "sandboxd.exe")
	if err := os.MkdirAll(filepath.Dir(prevExe), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(prevExe, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	lc := `{"schema_version":1,"state":"installed","installed_version":"` + version.Version + `","contract_version":1,"consent":{"version":1,"user":"test-user","granted_at":"2026-12-16T12:00:00Z"}}`
	if err := os.WriteFile(filepath.Join(stateRoot, "lifecycle-state.json"), []byte(lc), 0o600); err != nil {
		t.Fatal(err)
	}
	pre := run("-BundleDir", dir, "-InstallRoot", installRoot, "-StateRoot", stateRoot, "-ExpectedPublisher", testPublisher)
	for _, want := range []string{
		"BUNDLE_HASH_OK=True",
		"MANIFEST_VERSION=" + version.Version,
		"MANIFEST_PUBLISHER_PINNED_MATCH=True",
		"INSTALLER_STATE=installed",
		"ROLLBACK_AVAILABLE=True",
		"LIFECYCLE_STATE=installed",
		"CONSENT_PRESENT=True",
	} {
		if !strings.Contains(pre, want) {
			t.Fatalf("preflight output missing %q:\n%s", want, pre)
		}
	}
}
