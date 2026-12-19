package agent

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"pieqi/internal/config"

	"github.com/coder/acp-go-sdk"
)

// makeDirLink 在 link 建指向 target 的 symlink；Windows 无权限时退回 junction。
func makeDirLink(t *testing.T, link, target string) bool {
	t.Helper()
	if err := os.Symlink(target, link); err == nil {
		t.Cleanup(func() { _ = os.Remove(link) })
		return true
	}
	if runtime.GOOS == "windows" {
		out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput()
		if err == nil {
			t.Cleanup(func() { _ = os.Remove(link) })
			return true
		}
		t.Logf("junction creation failed (skipping): %v %s", err, out)
	}
	return false
}

func TestACPWriteTextFile_RejectsDirLinkEscape(t *testing.T) {
	base := t.TempDir()
	work := filepath.Join(base, "work")
	outside := filepath.Join(base, "outside")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("topsecret"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(work, "escape-link")
	if !makeDirLink(t, link, outside) {
		t.Skip("symlink/junction unavailable on this machine")
	}
	a := NewACPAgent(config.ACPConfig{AgentType: "codebuddy"}, nil)
	a.workDir = work

	_, err := a.WriteTextFile(context.Background(), acp.WriteTextFileRequest{
		Path: "escape-link/evil.txt", Content: "pwn",
	})
	if err == nil {
		t.Fatal("write through dir link must be rejected")
	}
	if _, statErr := os.Stat(filepath.Join(outside, "evil.txt")); !os.IsNotExist(statErr) {
		t.Fatalf("outside file must not be created, statErr=%v", statErr)
	}
	_, err = a.ReadTextFile(context.Background(), acp.ReadTextFileRequest{Path: "escape-link/secret.txt"})
	if err == nil {
		t.Fatal("read through dir link must be rejected")
	}
	var re *acp.RequestError
	if !errors.As(err, &re) {
		t.Fatalf("want *acp.RequestError, got %T: %v", err, err)
	}
}

func TestACPWriteTextFile_RejectsFileSymlinkEscape(t *testing.T) {
	base := t.TempDir()
	work := filepath.Join(base, "work")
	outside := filepath.Join(base, "outside")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(outside, "target.txt")
	if err := os.WriteFile(target, []byte("orig"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(work, "file-link.txt")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("file symlink unavailable: %v", err)
	}
	t.Cleanup(func() { _ = os.Remove(link) })
	a := NewACPAgent(config.ACPConfig{AgentType: "codebuddy"}, nil)
	a.workDir = work
	if _, err := a.WriteTextFile(context.Background(), acp.WriteTextFileRequest{
		Path: link, Content: "changed",
	}); err == nil {
		t.Fatal("write through file symlink escaping workDir must be rejected")
	}
	if got, _ := os.ReadFile(target); string(got) != "orig" {
		t.Fatalf("outside target modified: %q", string(got))
	}
	if _, err := a.ReadTextFile(context.Background(), acp.ReadTextFileRequest{Path: link}); err == nil {
		t.Fatal("read through file symlink escaping workDir must be rejected")
	}
}

func TestACPWriteTextFile_RejectsUnsafePathForms(t *testing.T) {
	cases := []string{
		"../escape.txt",
		"sub/../../escape.txt",
		`sub\..\..\escape.txt`,
		`\\server\share\evil.txt`,
		`\\?\C:\evil.txt`,
		"PROGRA~1/evil.txt",
		"sub~1.txt",
		"CON",
	}
	for _, p := range cases {
		t.Run(p, func(t *testing.T) {
			base := t.TempDir()
			work := filepath.Join(base, "work")
			if err := os.MkdirAll(work, 0o755); err != nil {
				t.Fatal(err)
			}
			a := NewACPAgent(config.ACPConfig{AgentType: "codebuddy"}, nil)
			a.workDir = work
			if _, err := a.WriteTextFile(context.Background(), acp.WriteTextFileRequest{
				Path: p, Content: "pwn",
			}); err == nil {
				t.Fatalf("unsafe path %q must be rejected", p)
			}
			if p == "../escape.txt" {
				if _, err := os.Stat(filepath.Join(base, "escape.txt")); !os.IsNotExist(err) {
					t.Fatalf("escape file created: %v", err)
				}
			}
		})
	}
}

type recordingFsGuard struct {
	calls int
}

func (g *recordingFsGuard) ResolvePath(workDir string, extraRoots []string, p string) (string, error) {
	return filepath.Join(workDir, "guard-resolved", filepath.Base(p)), nil
}

func (g *recordingFsGuard) WriteTextFile(workDir string, extraRoots []string, p, content string) (string, error) {
	g.calls++
	return filepath.Join(workDir, "guard-resolved.txt"), nil
}

func TestACPWriteTextFile_GuardIsReplaceable(t *testing.T) {
	work := t.TempDir()
	a := NewACPAgent(config.ACPConfig{AgentType: "codebuddy"}, nil)
	a.workDir = work
	g := &recordingFsGuard{}
	a.SetFsPathGuard(g)
	if _, err := a.WriteTextFile(context.Background(), acp.WriteTextFileRequest{
		Path: "a.txt", Content: "x",
	}); err != nil {
		t.Fatalf("custom guard write: %v", err)
	}
	if g.calls != 1 {
		t.Fatalf("custom guard calls = %d, want 1", g.calls)
	}
}

var _ = strings.Contains

func TestPromoteCursorGenerateImage_RejectsDirLinkEscape(t *testing.T) {
	base := t.TempDir()
	work := filepath.Join(base, "work")
	outside := filepath.Join(base, "outside")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "moon.png"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(work, "escape-link")
	if !makeDirLink(t, link, outside) {
		t.Skip("symlink/junction unavailable on this machine")
	}
	a := NewACPAgent(config.ACPConfig{AgentType: "agent"}, nil)
	a.workDir = work
	got := 0
	a.OnToolCallUpdate(func(u ToolCallUpdateInfo) { got++ })
	params, _ := json.Marshal(map[string]string{
		"toolCallId":  "tc-img-link",
		"filePath":    filepath.Join(link, "moon.png"),
		"description": "moon",
	})
	a.promoteCursorGenerateImage(params)
	if got != 0 {
		t.Fatalf("dir link escaping workDir must not promote image, got %d updates", got)
	}
}
