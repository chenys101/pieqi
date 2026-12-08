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
	var re *acp.RequestError
	if !errors.As(err, &re) {
		t.Fatalf("越界错误应翻成 *acp.RequestError（否则 agent 只看到 Internal error），got %T: %v", err, err)
	}
	if !strings.Contains(re.Message, "outside the writable workspace") {
		t.Fatalf("message 必须说明原因，got %q", re.Message)
	}
}

// TestWriteTextFile_AllowsAgentDataRoot 回归（2026-12-08）：codebuddy 把经验沉淀写进
// `~/.codebuddy/projects/<slug>/memory/*.md` 是它的正常行为，按"只认 workDir"判就是越界
// ⇒ 3 次 Write 全报 "Write error: Internal error"，它只能再探目录、再用 Bash 兜底写。
// agent 自有数据根必须放行。
func TestWriteTextFile_AllowsAgentDataRoot(t *testing.T) {
	home := t.TempDir()
	t.Setenv("USERPROFILE", home) // Windows
	t.Setenv("HOME", home)        // 其他平台兜底

	a := NewACPAgent(config.ACPConfig{AgentType: "codebuddy"}, nil)
	a.workDir = t.TempDir()

	target := filepath.Join(home, ".codebuddy", "projects", "p1", "memory", "MEMORY.md")
	if _, err := a.WriteTextFile(context.Background(), acp.WriteTextFileRequest{
		Path: target, Content: "- 记忆条目\n",
	}); err != nil {
		t.Fatalf("写 agent 自有数据根应放行，got %v", err)
	}
	got, err := os.ReadFile(target)
	if err != nil || string(got) != "- 记忆条目\n" {
		t.Fatalf("content=%q err=%v", string(got), err)
	}
}

// TestWriteTextFile_OtherAgentRootStillRejected 放行只认"自己的"那个根：
// claude 会话不得写 ~/.codebuddy（跨 agent 越权）。
func TestWriteTextFile_OtherAgentRootStillRejected(t *testing.T) {
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)

	a := NewACPAgent(config.ACPConfig{AgentType: "claude"}, nil)
	a.workDir = t.TempDir()

	target := filepath.Join(home, ".codebuddy", "projects", "p1", "memory", "MEMORY.md")
	_, err := a.WriteTextFile(context.Background(), acp.WriteTextFileRequest{Path: target, Content: "x"})
	if err == nil {
		t.Fatal("别的 agent 的家目录必须仍然拒绝")
	}
	if _, statErr := os.Stat(target); !os.IsNotExist(statErr) {
		t.Fatalf("不得创建文件，statErr=%v", statErr)
	}
}

// TestFileErrorsCarryReason 错误必须能解释给模型听：SDK 的 toReqErr 会把普通 error
// 固定写成 "Internal error"（原因塞进 data，而 codebuddy 只读 message）。
// 所以越界/IO 失败都要自己包成 *acp.RequestError，把原因写进 message。
func TestFileErrorsCarryReason(t *testing.T) {
	a := NewACPAgent(config.ACPConfig{AgentType: "codebuddy"}, nil)
	a.workDir = t.TempDir()

	// ① 越界：message 要给出允许的根，模型才知道该往哪写。
	_, err := a.WriteTextFile(context.Background(), acp.WriteTextFileRequest{
		Path: filepath.Join(t.TempDir(), "x.md"), Content: "x",
	})
	var re *acp.RequestError
	if !errors.As(err, &re) {
		t.Fatalf("want *acp.RequestError, got %T", err)
	}
	if !strings.Contains(re.Message, "allowed roots") || !strings.Contains(re.Message, a.workDir) {
		t.Fatalf("message 缺允许根: %q", re.Message)
	}

	// ② IO 失败：读不存在的文件要报 ENOENT 语义，而不是 "Internal error"。
	_, err = a.ReadTextFile(context.Background(), acp.ReadTextFileRequest{
		Path: filepath.Join(a.workDir, "nope.txt"),
	})
	if !errors.As(err, &re) {
		t.Fatalf("want *acp.RequestError, got %T: %v", err, err)
	}
	if !strings.Contains(strings.ToLower(re.Message), "nope.txt") {
		t.Fatalf("message 必须带路径: %q", re.Message)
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
