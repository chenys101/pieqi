package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"pieqi/internal/config"

	"github.com/coder/acp-go-sdk"
)

// TestWriteTextFile_WritesInsideWorkDir 回归：握手声明了 WriteTextFile，
// 必须真写盘。codebuddy Write 经 client FS；旧 stub 返回 ErrNotSupported
// ⇒ "Write error: Internal error"。
func TestWriteTextFile_WritesInsideWorkDir(t *testing.T) {
	dir := t.TempDir()
	a := NewACPAgent(config.ACPConfig{AgentType: "codebuddy"}, nil)
	a.workDir = dir

	target := filepath.Join(dir, "sub", "hello.txt")
	_, err := a.WriteTextFile(context.Background(), acp.WriteTextFileRequest{
		Path:    target,
		Content: "hello-codebuddy",
	})
	if err != nil {
		t.Fatalf("WriteTextFile: %v", err)
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("read back: %v", err)
	}
	if string(got) != "hello-codebuddy" {
		t.Fatalf("content=%q", string(got))
	}
}

// TestWriteTextFile_RejectsOutsideWorkDir 工作区外路径必须拒绝（防逃逸）。
func TestWriteTextFile_RejectsOutsideWorkDir(t *testing.T) {
	dir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "evil.txt")
	a := NewACPAgent(config.ACPConfig{AgentType: "codebuddy"}, nil)
	a.workDir = dir

	_, err := a.WriteTextFile(context.Background(), acp.WriteTextFileRequest{
		Path:    outside,
		Content: "nope",
	})
	if err == nil {
		t.Fatal("expected outside-workDir error")
	}
	if _, statErr := os.Stat(outside); !os.IsNotExist(statErr) {
		t.Fatalf("outside file must not be created, statErr=%v", statErr)
	}
}

// TestWriteTextFile_RelativePath 相对路径相对 workDir 解析。
func TestWriteTextFile_RelativePath(t *testing.T) {
	dir := t.TempDir()
	a := NewACPAgent(config.ACPConfig{AgentType: "codebuddy"}, nil)
	a.workDir = dir

	_, err := a.WriteTextFile(context.Background(), acp.WriteTextFileRequest{
		Path:    "rel/a.txt",
		Content: "rel-ok",
	})
	if err != nil {
		t.Fatalf("WriteTextFile: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(dir, "rel", "a.txt"))
	if err != nil || string(got) != "rel-ok" {
		t.Fatalf("got %q err=%v", string(got), err)
	}
}

// TestWriteTextFile_NoWorkDir 会话未落 workDir 时拒绝（避免写到 pieqi 进程 cwd）。
func TestWriteTextFile_NoWorkDir(t *testing.T) {
	a := NewACPAgent(config.ACPConfig{AgentType: "codebuddy"}, nil)
	_, err := a.WriteTextFile(context.Background(), acp.WriteTextFileRequest{
		Path:    "x.txt",
		Content: "x",
	})
	if err == nil {
		t.Fatal("expected no-workDir error")
	}
}

// TestReadTextFile_LineLimit 代读 + line/limit 切片。
func TestReadTextFile_LineLimit(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "lines.txt")
	if err := os.WriteFile(path, []byte("a\nb\nc\nd\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a := NewACPAgent(config.ACPConfig{AgentType: "codebuddy"}, nil)
	a.workDir = dir

	line, limit := 2, 2
	resp, err := a.ReadTextFile(context.Background(), acp.ReadTextFileRequest{
		Path:  path,
		Line:  &line,
		Limit: &limit,
	})
	if err != nil {
		t.Fatalf("ReadTextFile: %v", err)
	}
	if resp.Content != "b\nc" {
		t.Fatalf("content=%q want %q", resp.Content, "b\nc")
	}
}

// TestReadTextFile_RejectsOutsideWorkDir 读路径同样锁 workDir。
func TestReadTextFile_RejectsOutsideWorkDir(t *testing.T) {
	dir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(outside, []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	a := NewACPAgent(config.ACPConfig{AgentType: "codebuddy"}, nil)
	a.workDir = dir

	_, err := a.ReadTextFile(context.Background(), acp.ReadTextFileRequest{Path: outside})
	if err == nil {
		t.Fatal("expected outside-workDir error")
	}
	if !strings.Contains(err.Error(), "outside workDir") && !errors.Is(err, ErrNotSupported) {
		// 只要拒绝即可；文案带 outside workDir 更稳。
		t.Logf("err=%v", err)
	}
}
