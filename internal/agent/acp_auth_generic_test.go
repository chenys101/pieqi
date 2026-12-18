package agent

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"pieqi/internal/config"

	acp "github.com/coder/acp-go-sdk"
)

func envVarMethod(id string, names ...string) acp.AuthMethod {
	vars := make([]acp.AuthEnvVar, 0, len(names))
	for _, n := range names {
		vars = append(vars, acp.AuthEnvVar{Name: n})
	}
	return acp.AuthMethod{EnvVar: &acp.AuthMethodEnvVarInline{
		Id: id, Name: id, Type: "env_var", Vars: vars,
	}}
}

func newAuthTestAgent(agentType string, conn *fakeModelConn) *ACPAgent {
	a := NewACPAgent(config.ACPConfig{AgentType: agentType, InitTimeout: 2 * time.Second}, nil)
	a.conn = conn
	return a
}

func TestAuthenticateAfterInit_GenericEnvVarPresentCalls(t *testing.T) {
	t.Setenv("CODEBUDDY_API_KEY", "cb-key")
	conn := &fakeModelConn{}
	a := newAuthTestAgent("codebuddy", conn)
	err := a.authenticateAfterInit(context.Background(), acp.InitializeResponse{
		AuthMethods: []acp.AuthMethod{envVarMethod("env-login", "CODEBUDDY_API_KEY")},
	})
	if err != nil {
		t.Fatalf("authenticate: %v", err)
	}
	if len(conn.authCalls) != 1 || conn.authCalls[0] != "env-login" {
		t.Fatalf("authCalls=%v want [env-login]", conn.authCalls)
	}
}

func TestAuthenticateAfterInit_GenericEnvVarMissingSkips(t *testing.T) {
	t.Setenv("CODEBUDDY_API_KEY", "")
	conn := &fakeModelConn{}
	a := newAuthTestAgent("codebuddy", conn)
	err := a.authenticateAfterInit(context.Background(), acp.InitializeResponse{
		AuthMethods: []acp.AuthMethod{envVarMethod("env-login", "CODEBUDDY_API_KEY")},
	})
	if err != nil {
		t.Fatalf("skip without env must not error: %v", err)
	}
	if len(conn.authCalls) != 0 {
		t.Fatalf("must not call authenticate without env: %v", conn.authCalls)
	}
}

func TestAuthenticateAfterInit_GenericOptionalVars(t *testing.T) {
	t.Setenv("REQUIRED_KEY", "req")
	t.Setenv("OPTIONAL_KEY", "")
	conn := &fakeModelConn{}
	a := newAuthTestAgent("codebuddy", conn)
	m := acp.AuthMethod{EnvVar: &acp.AuthMethodEnvVarInline{
		Id: "opt-login", Name: "opt", Type: "env_var",
		Vars: []acp.AuthEnvVar{{Name: "REQUIRED_KEY"}, {Name: "OPTIONAL_KEY", Optional: true}},
	}}
	if err := a.authenticateAfterInit(context.Background(), acp.InitializeResponse{AuthMethods: []acp.AuthMethod{m}}); err != nil {
		t.Fatalf("authenticate with optional var absent should proceed: %v", err)
	}
	if len(conn.authCalls) != 1 || conn.authCalls[0] != "opt-login" {
		t.Fatalf("authCalls=%v want [opt-login]", conn.authCalls)
	}
}

func TestAuthenticateAfterInit_GenericIgnoresAgentAndTerminalMethods(t *testing.T) {
	conn := &fakeModelConn{}
	a := newAuthTestAgent("codebuddy", conn)
	methods := []acp.AuthMethod{
		{Agent: &acp.AuthMethodAgent{Id: "agent-login", Name: "Agent Login"}},
		{Terminal: &acp.AuthMethodTerminalInline{Id: "tty-login", Name: "Terminal", Type: "terminal"}},
	}
	if err := a.authenticateAfterInit(context.Background(), acp.InitializeResponse{AuthMethods: methods}); err != nil {
		t.Fatal(err)
	}
	if len(conn.authCalls) != 0 {
		t.Fatalf("interactive methods must not be called: %v", conn.authCalls)
	}
}

func TestAuthenticateAfterInit_GenericEmptyAuthMethodsNoCall(t *testing.T) {
	conn := &fakeModelConn{}
	a := newAuthTestAgent("codebuddy", conn)
	if err := a.authenticateAfterInit(context.Background(), acp.InitializeResponse{}); err != nil {
		t.Fatal(err)
	}
	if len(conn.authCalls) != 0 {
		t.Fatalf("empty authMethods must not call authenticate: %v", conn.authCalls)
	}
}

func TestAuthenticateAfterInit_GenericErrorIncludesAgentName(t *testing.T) {
	t.Setenv("CODEBUDDY_API_KEY", "cb-key")
	conn := &fakeModelConn{authErr: errors.New("authentication required")}
	a := newAuthTestAgent("codebuddy", conn)
	err := a.authenticateAfterInit(context.Background(), acp.InitializeResponse{
		AuthMethods: []acp.AuthMethod{envVarMethod("env-login", "CODEBUDDY_API_KEY")},
	})
	if err == nil {
		t.Fatal("want error")
	}
	msg := err.Error()
	if !strings.Contains(msg, "codebuddy") || !strings.Contains(msg, "authenticate(env-login)") || !strings.Contains(msg, "authentication required") {
		t.Fatalf("error must include agent name/method/cause: %q", msg)
	}
	if strings.Contains(msg, "Cursor 未登录") || strings.Contains(msg, "cursor_login") {
		t.Fatalf("generic error must not reuse cursor text: %q", msg)
	}
}

func TestAuthenticateAfterInit_GenericTimeout(t *testing.T) {
	t.Setenv("CODEBUDDY_API_KEY", "cb-key")
	conn := &fakeModelConn{authBlock: true}
	a := NewACPAgent(config.ACPConfig{AgentType: "codebuddy", InitTimeout: 30 * time.Millisecond}, nil)
	a.conn = conn
	start := time.Now()
	err := a.authenticateAfterInit(context.Background(), acp.InitializeResponse{
		AuthMethods: []acp.AuthMethod{envVarMethod("env-login", "CODEBUDDY_API_KEY")},
	})
	if err == nil {
		t.Fatal("blocking authenticate must time out")
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("timeout took too long: %v", time.Since(start))
	}
	if !strings.Contains(err.Error(), "codebuddy") || !strings.Contains(err.Error(), "deadline exceeded") {
		t.Fatalf("timeout error=%q", err.Error())
	}
}

func TestAuthenticateAfterInit_GenericMissingAuthenticatorFailsWithAgentName(t *testing.T) {
	t.Setenv("CODEBUDDY_API_KEY", "cb-key")
	a := NewACPAgent(config.ACPConfig{AgentType: "codebuddy"}, nil)
	err := a.authenticateAfterInit(context.Background(), acp.InitializeResponse{
		AuthMethods: []acp.AuthMethod{envVarMethod("env-login", "CODEBUDDY_API_KEY")},
	})
	if err == nil || !strings.Contains(err.Error(), "codebuddy") {
		t.Fatalf("err=%v want agent name", err)
	}
}

func TestAuthenticateAfterInit_CursorPreserved(t *testing.T) {
	conn := &fakeModelConn{}
	a := newAuthTestAgent("agent", conn)
	err := a.authenticateAfterInit(context.Background(), acp.InitializeResponse{
		AuthMethods: []acp.AuthMethod{
			{Agent: &acp.AuthMethodAgent{Id: "cursor_login", Name: "Cursor Login"}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(conn.authCalls) != 1 || conn.authCalls[0] != "cursor_login" {
		t.Fatalf("cursor authCalls=%v want [cursor_login]", conn.authCalls)
	}
	conn2 := &fakeModelConn{}
	a2 := newAuthTestAgent("agent", conn2)
	if err := a2.authenticateAfterInit(context.Background(), acp.InitializeResponse{}); err != nil {
		t.Fatal(err)
	}
	if len(conn2.authCalls) != 0 {
		t.Fatalf("cursor empty authMethods must not call: %v", conn2.authCalls)
	}
}

func TestAuthenticateAfterInit_SandboxSkipsIOA(t *testing.T) {
	conn := &fakeModelConn{}
	a := newAuthTestAgent("codebuddy", conn)
	a.sandbox = true
	methods := []acp.AuthMethod{
		{Agent: &acp.AuthMethodAgent{Id: "iOA", Name: "iOA"}},
	}
	if err := a.authenticateAfterInit(context.Background(), acp.InitializeResponse{AuthMethods: methods}); err != nil {
		t.Fatalf("sandbox iOA skip: %v", err)
	}
	if len(conn.authCalls) != 0 {
		t.Fatalf("sandbox must skip iOA authenticate, got calls=%v", conn.authCalls)
	}
}
