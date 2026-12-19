package agent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"pieqi/internal/config"
)

const (
	fakeACPAuthHelperEnv = "PIEQI_FAKE_ACP_AUTH_HELPER"
	fakeACPAuthLogEnv    = "PIEQI_FAKE_ACP_AUTH_LOG"
)

func appendFakeAuthLog(method string) {
	if path := os.Getenv(fakeACPAuthLogEnv); path != "" {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err == nil {
			_, _ = f.WriteString(method + "\n")
			_ = f.Close()
		}
	}
}

// TestFakeACPAuthHelperProcess 假 ACP agent：声明 env_var authMethod，
// 强制 session/new 前必须已 authenticate 成功（验证握手顺序）。
func TestFakeACPAuthHelperProcess(t *testing.T) {
	if os.Getenv(fakeACPAuthHelperEnv) != "1" {
		t.Skip("helper process for ACP auth handshake tests")
	}
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
	authed := false
	write := func(id json.RawMessage, result string) {
		fmt.Fprintf(os.Stdout, `{"jsonrpc":"2.0","id":%s,"result":%s}`+"\n", id, result)
	}
	writeErr := func(id json.RawMessage, msg string) {
		b, _ := json.Marshal(msg)
		fmt.Fprintf(os.Stdout, `{"jsonrpc":"2.0","id":%s,"error":{"code":-32000,"message":%s}}`+"\n", id, b)
	}
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal(line, &req); err != nil || len(req.ID) == 0 {
			continue
		}
		switch req.Method {
		case "initialize":
			write(req.ID, `{"protocolVersion":1,"agentCapabilities":{},"authMethods":[{"type":"env_var","id":"env-auth","name":"Env Key","vars":[{"name":"CODEBUDDY_API_KEY"}]}]}`)
		case "authenticate":
			var p struct {
				MethodID string `json:"methodId"`
			}
			_ = json.Unmarshal(req.Params, &p)
			if p.MethodID != "env-auth" {
				writeErr(req.ID, "unexpected auth method: "+p.MethodID)
				continue
			}
			authed = true
			appendFakeAuthLog("authenticate:" + p.MethodID)
			write(req.ID, `{}`)
		case "session/new":
			appendFakeAuthLog("session/new")
			if !authed {
				writeErr(req.ID, "Authentication required")
				continue
			}
			write(req.ID, `{"sessionId":"fake-sess"}`)
		case "session/prompt":
			appendFakeAuthLog("session/prompt")
			if !authed {
				writeErr(req.ID, "Authentication required")
				continue
			}
			write(req.ID, `{"stopReason":"end_turn"}`)
		case "session/close", "session/set_mode", "session/set_config_option":
			write(req.ID, `{}`)
		default:
			write(req.ID, `{}`)
		}
	}
}

func readAuthHelperLog(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read helper log: %v", err)
	}
	var out []string
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if line != "" {
			out = append(out, line)
		}
	}
	return out
}

func runFakeACPAuthHandshake(t *testing.T, apiKey string) (*ACPAgent, string) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	logPath := t.TempDir() + string(os.PathSeparator) + "auth.log"
	t.Setenv(fakeACPAuthHelperEnv, "1")
	t.Setenv(fakeACPAuthLogEnv, logPath)
	t.Setenv("CODEBUDDY_API_KEY", apiKey)
	a := NewACPAgent(config.ACPConfig{
		AgentType:    "codebuddy",
		SpawnCommand: []string{exe, "-test.run=^TestFakeACPAuthHelperProcess$"},
		InitTimeout:  10 * time.Second,
	}, nil)
	return a, logPath
}

func TestFakeACPAuthHandshake_InitializeAuthenticateSessionPrompt(t *testing.T) {
	a, logPath := runFakeACPAuthHandshake(t, "test-key")
	ctx := context.Background()
	if err := a.Start(ctx); err != nil {
		t.Fatalf("Start (initialize+authenticate): %v", err)
	}
	defer func() { _ = a.Close(ctx) }()
	sid, err := a.NewSession(ctx, SessionConfig{Cwd: t.TempDir()})
	if err != nil {
		t.Fatalf("NewSession after authenticate: %v", err)
	}
	if sid != "fake-sess" {
		t.Fatalf("sid=%q want fake-sess", sid)
	}
	if err := a.SendPrompt(ctx, sid, "hello"); err != nil {
		t.Fatalf("SendPrompt: %v", err)
	}
	_ = a.Close(ctx)
	log := readAuthHelperLog(t, logPath)
	want := []string{"authenticate:env-auth", "session/new", "session/prompt"}
	if len(log) < len(want) {
		t.Fatalf("helper log=%v want prefix %v", log, want)
	}
	for i := range want {
		if log[i] != want[i] {
			t.Fatalf("helper log=%v want prefix %v", log, want)
		}
	}
}

func TestFakeACPAuthHandshake_NoEnvSkipsAuthenticateFailClosed(t *testing.T) {
	a, logPath := runFakeACPAuthHandshake(t, "")
	ctx := context.Background()
	if err := a.Start(ctx); err != nil {
		t.Fatalf("Start without env should skip authenticate, got: %v", err)
	}
	defer func() { _ = a.Close(ctx) }()
	if _, err := a.NewSession(ctx, SessionConfig{Cwd: t.TempDir()}); err == nil {
		t.Fatal("NewSession must fail when authenticate skipped (agent requires auth)")
	}
	log := readAuthHelperLog(t, logPath)
	for _, line := range log {
		if strings.HasPrefix(line, "authenticate") {
			t.Fatalf("authenticate must not be called without env var: %v", log)
		}
	}
	if len(log) == 0 || log[0] != "session/new" {
		t.Fatalf("helper log=%v want session/new only", log)
	}
}
