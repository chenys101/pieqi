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

// TestReadTextFile_NormalizesCRLFToLF 回归（2026-12-08 codebuddy Edit 全失败）：
// Windows 文件是 CRLF，而 codebuddy 的 Edit 用精确 indexOf 匹配模型给的 LF old_string
// ⇒ 按原样返回时每个 Edit 都报 "old_string does not appear in the file"。
// 代读必须把行尾折成 LF。
func TestReadTextFile_NormalizesCRLFToLF(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "crlf.go")
	if err := os.WriteFile(path, []byte("type A struct {\r\n\tX int\r\n}\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a := NewACPAgent(config.ACPConfig{AgentType: "codebuddy"}, nil)
	a.workDir = dir

	resp, err := a.ReadTextFile(context.Background(), acp.ReadTextFileRequest{Path: path})
	if err != nil {
		t.Fatalf("ReadTextFile: %v", err)
	}
	if strings.Contains(resp.Content, "\r") {
		t.Fatalf("content still has CR: %q", resp.Content)
	}
	// 模型实际给出的 old_string 形态：LF + tab 缩进，必须能直接命中。
	want := "type A struct {\n\tX int\n}"
	if !strings.Contains(resp.Content, want) {
		t.Fatalf("content=%q 不含 %q", resp.Content, want)
	}
}

// TestWriteTextFile_RestoresCRLF 读归一化后 agent 写回的是 LF，
// 落盘必须按原文件风格还原成 CRLF —— 否则一次 Edit 翻转整文件行尾，
// .bat/.ps1 会坏、非 git 文件多出一整片无关 diff。
func TestWriteTextFile_RestoresCRLF(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "run.bat")
	if err := os.WriteFile(path, []byte("@echo off\r\necho hi\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a := NewACPAgent(config.ACPConfig{AgentType: "codebuddy"}, nil)
	a.workDir = dir

	// 模拟 Edit 的 read-modify-write：读回来是 LF，改一行，写回。
	resp, err := a.ReadTextFile(context.Background(), acp.ReadTextFileRequest{Path: path})
	if err != nil {
		t.Fatalf("ReadTextFile: %v", err)
	}
	edited := strings.Replace(resp.Content, "echo hi", "echo bye", 1)
	if _, err := a.WriteTextFile(context.Background(), acp.WriteTextFileRequest{Path: path, Content: edited}); err != nil {
		t.Fatalf("WriteTextFile: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(raw), "@echo off\r\necho bye\r\n"; got != want {
		t.Fatalf("disk=%q want %q", got, want)
	}
}

// TestWriteTextFile_KeepsLFForLFSource 源文件本来就是 LF 时不得改成 CRLF
// （Linux/macOS 仓库、以及 git 已归一化的文件）。
func TestWriteTextFile_KeepsLFForLFSource(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "lf.go")
	if err := os.WriteFile(path, []byte("a\nb\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a := NewACPAgent(config.ACPConfig{AgentType: "codebuddy"}, nil)
	a.workDir = dir

	if _, err := a.WriteTextFile(context.Background(), acp.WriteTextFileRequest{Path: path, Content: "a\nc\n"}); err != nil {
		t.Fatalf("WriteTextFile: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != "a\nc\n" {
		t.Fatalf("disk=%q want LF only", string(raw))
	}
}
