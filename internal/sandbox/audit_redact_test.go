package sandbox

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

func TestRedactAuditString_CoversCommandEnvURLHeaders(t *testing.T) {
	secret := "sk-live_ABCdef1234567890secret"
	cases := []string{
		"curl -H Authorization:Bearer " + secret + " https://example.com/x",
		"curl https://user:pass@example.com/path?token=abc123&x=1#frag",
		"PIEQI_HOOK_TOKEN=" + secret + " claude -p hi",
		"$env:PIEQI_HOOK_TOKEN=" + secret,
		"Cookie: session=abc123; csrf=zzz",
		`{"authorization":"Bearer ` + secret + `","token":"` + secret + `"}`,
		"ghp_abcdefghijklmnopqrstuvwx1234567890",
	}
	for _, in := range cases {
		out := RedactAuditString(in)
		for _, leak := range []string{secret, "abc123", "user:pass", "ghp_", "Bearer " + secret} {
			if leak == "Bearer "+secret && strings.Contains(out, leak) {
				t.Fatalf("redact(%q) leaked %q: %s", in, leak, out)
			}
			if leak != "Bearer "+secret && strings.Contains(out, leak) {
				t.Fatalf("redact(%q) leaked %q: %s", in, leak, out)
			}
		}
	}
	plainSecret := "plainSecretValue123"
	out := RedactAuditString("PIEQI_HOOK_TOKEN=" + plainSecret + " claude")
	if !strings.Contains(out, "PIEQI_HOOK_TOKEN=[REDACTED]") || strings.Contains(out, plainSecret) {
		t.Fatalf("env token key not preserved/redacted: %q", out)
	}
	u := RedactAuditString("https://user:pass@example.com/path?token=abc#frag")
	if !strings.Contains(u, "https://example.com/path") || !strings.Contains(u, "?[REDACTED]") || strings.Contains(u, "abc") || strings.Contains(u, "frag") {
		t.Fatalf("url redaction failed: %q", u)
	}
}

func TestRedactAuditRecord_WhitelistDigestAndResourceSummary(t *testing.T) {
	secret := "tok_SHOULD_NOT_APPEAR_12345"
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("no home dir")
	}
	resource := filepath.Join(home, "work", "secret.txt")
	rawCommand := "curl -H Authorization:Bearer " + secret + " https://u:p@example.com/api?token=" + secret
	rec := AuditRecord{
		EventType: "check",
		Source:    "policy",
		Operation: "curl https://u:p@example.com/?token=" + secret,
		Resource:  resource,
		Payload: map[string]any{
			"tool_name":          "Bash",
			"command":            rawCommand,
			"stderr":             "AccessDenied:10013 token=" + secret,
			"env":                "PIEQI_HOOK_TOKEN=" + secret,
			"authorization":      "Bearer " + secret,
			"token":              secret,
			"unknown_secret_key": secret,
			"resources":          []string{"https://u:p@example.com/a?token=" + secret, resource},
		},
	}
	out := RedactAuditRecord(rec)
	b, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), secret) || strings.Contains(string(b), "u:p@") {
		t.Fatalf("redacted record leaked secret: %s", b)
	}
	if out.Resource == "" || !strings.Contains(out.Resource, "~/work/secret.txt#") || strings.Contains(out.Resource, home) {
		t.Fatalf("resource summary not normalized: %q", out.Resource)
	}
	if out.Payload["command_sha256"] != AuditDigest(rawCommand) {
		t.Fatalf("command not digest-only: %+v", out.Payload)
	}
	if out.Payload["stderr_sha256"] != AuditDigest("AccessDenied:10013 token="+secret) {
		t.Fatalf("stderr not digest-only: %+v", out.Payload)
	}
	for _, forbidden := range []string{"command", "stderr", "authorization", "token", "unknown_secret_key", "env"} {
		if _, ok := out.Payload[forbidden]; ok {
			t.Fatalf("forbidden/raw key %q remained in payload: %+v", forbidden, out.Payload)
		}
	}
	if out.Payload["omitted_field_count"] == nil {
		t.Fatalf("expected omitted count for dropped unknown keys: %+v", out.Payload)
	}
}

func TestRedactAuditStoreAndLogsContainNoPlaintext(t *testing.T) {
	secret := "sk-storeSECRET9876543210"
	dir := t.TempDir()
	core, logs := observer.New(zap.DebugLevel)
	s, err := OpenAuditStore(AuditStoreOptions{Dir: dir, Logger: zap.New(core), QueueSize: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	rec := AuditRecord{
		EventType: "check",
		TaskID:    "t1",
		Attempt:   1,
		Operation: "https://example.com/?token=" + secret,
		Payload: map[string]any{
			"tool_name": "Bash",
			"command":   "curl -H 'Authorization: Bearer " + secret + "' https://u:p@example.com/?token=" + secret,
			"stderr":    "AccessDenied:10013 PIEQI_HOOK_TOKEN=" + secret,
			"url":       "https://example.com/?token=" + secret,
		},
	}
	if _, err := s.Append(rec); err != nil {
		t.Fatal(err)
	}
	page, err := s.Query(AuditQuery{TaskID: "t1"})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Events) != 1 {
		t.Fatalf("events=%d", len(page.Events))
	}
	got, _ := json.Marshal(page.Events[0])
	if strings.Contains(string(got), secret) {
		t.Fatalf("stored audit leaked secret: %s", got)
	}
	// DB/WAL/SHM 原始字节也不应含明文（脱敏在序列化前完成）。
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		if strings.Contains(string(b), secret) {
			t.Fatalf("raw file %s leaked secret", e.Name())
		}
	}
	// 写失败日志与错误响应不含注入的敏感文本。
	s.writeHook = func(op string) error { return errors.New("disk full token=" + secret) }
	_, err = s.Append(AuditRecord{EventType: "check", TaskID: "t2"})
	if err == nil || strings.Contains(err.Error(), secret) {
		t.Fatalf("append error=%v leaked or nil", err)
	}
	if h := s.Health(); strings.Contains(h.LastError, secret) {
		t.Fatalf("health leaked secret: %+v", h)
	}
	for _, entry := range logs.All() {
		msg := entry.Message
		for _, f := range entry.Context {
			msg += " " + f.String
		}
		if strings.Contains(msg, secret) {
			t.Fatalf("log leaked secret: %s", msg)
		}
	}
}
