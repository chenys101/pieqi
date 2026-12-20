package sandbox

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"pieqi/internal/model"
)

func TestClassifyToolDenialText_G3B2ToolBestEffort(t *testing.T) {
	cases := []struct {
		name   string
		text   string
		probe  string
		reason string
	}{
		{"accessdenied_10013", "connect: AccessDenied:10013", "socket_access_denied_10013", "tool_best_effort_socket_access_denied"},
		{"srt_win_stderr", "srt-win: exec failed while starting sandbox", "srt_stderr", "tool_best_effort_srt_stderr"},
		{"winhttp_connect", "Unable to connect to the remote server (WinHttpException)", "network_connect_failed", "tool_best_effort_connect_failed"},
		{"curl", "curl: (7) Failed to connect to example.com port 443", "network_connect_failed", "tool_best_effort_connect_failed"},
		{"access_denied_text", "ps: Access is denied.", "access_denied_text", "tool_best_effort_access_denied"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cls := ClassifyToolDenialText(tc.text, 1)
			if !cls.Matched || cls.Probe != tc.probe || cls.ReasonCode != tc.reason || cls.Source != model.DenialSourceToolBestEffort {
				t.Fatalf("classification=%+v", cls)
			}
			if cls.Source.IsAuthoritativeOS() {
				t.Fatal("tool_best_effort must never be authoritative OS source")
			}
			rec, ok := NewToolBestEffortAuditRecord(ToolDenialInput{
				TaskID: "t1", LogicalTaskID: "lt1", Attempt: 1,
				ToolName: "Bash", ToolKind: "execute", Operation: "connect",
				Stderr: tc.text, URL: "https://example.com/?token=abc123",
			})
			if !ok || rec.EventType != AuditEventTypeToolDenial || rec.Source != model.DenialSourceToolBestEffort {
				t.Fatalf("record=%+v ok=%v", rec, ok)
			}
			if rec.Source.IsAuthoritativeOS() {
				t.Fatal("record source became authoritative")
			}
			if rec.Payload["classification"] != "tool_best_effort" || rec.Payload["authoritative_os"] != false {
				t.Fatalf("payload=%+v", rec.Payload)
			}
			if rec.Payload["probe"] != tc.probe {
				t.Fatalf("probe payload=%v want %s", rec.Payload["probe"], tc.probe)
			}
			b, _ := json.Marshal(rec)
			j := string(b)
			for _, bad := range []string{"windows_wfp_audit", `"denial_source":"windows_audit"`, `"denial_source":"network_proxy"`, "token=abc123"} {
				if strings.Contains(j, bad) {
					t.Fatalf("record contains forbidden/leaked %q: %s", bad, j)
				}
			}
			if !strings.HasPrefix(rec.ReasonCode, "tool_best_effort_") {
				t.Fatalf("reason=%q", rec.ReasonCode)
			}
		})
	}
	cls := ClassifyToolDenialText("some unrelated error message", 1)
	if cls.Matched || cls.Source != model.DenialSourceToolBestEffort {
		t.Fatalf("unrelated error should not match: %+v", cls)
	}
	if _, ok := NewToolBestEffortAuditRecord(ToolDenialInput{TaskID: "t1", Stderr: "unrelated"}); ok {
		t.Fatal("unrelated stderr must not emit tool_denial record")
	}
}

func TestRecordToolBestEffort_RedactsAndPersistsInAuditStore(t *testing.T) {
	secret := "sk-CLASSIFYSECRET1234567890"
	s := openTestAuditStore(t, AuditStoreOptions{Dir: t.TempDir(), QueueSize: 4})
	in := ToolDenialInput{
		TaskID: "t1", LogicalTaskID: "lt1", Attempt: 2,
		ToolName: "Bash", ToolKind: "execute", Operation: "execute",
		Stderr:    "AccessDenied:10013 token=" + secret + " Authorization: Bearer " + secret,
		ErrorText: "curl: (7) Failed to connect",
		Command:   "curl -H Authorization:Bearer " + secret + " https://example.com/?token=" + secret,
		URL:       "https://user:pass@example.com/path?token=" + secret,
		ExitCode:  7,
	}
	rec, matched, err := RecordToolBestEffort(s, in)
	if err != nil || !matched {
		t.Fatalf("RecordToolBestEffort matched=%v err=%v", matched, err)
	}
	if rec.Source != model.DenialSourceToolBestEffort || rec.EventType != AuditEventTypeToolDenial {
		t.Fatalf("rec=%+v", rec)
	}
	if _, rawStderr := rec.Payload["stderr"]; rawStderr {
		t.Fatalf("raw stderr in payload: %+v", rec.Payload)
	}
	b, _ := json.Marshal(rec)
	if strings.Contains(string(b), secret) || strings.Contains(string(b), "user:pass") {
		t.Fatalf("record leaked secret: %s", b)
	}
	page, err := s.Query(AuditQuery{TaskID: "t1", Attempt: 2, EventType: AuditEventTypeToolDenial, Source: model.DenialSourceToolBestEffort})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Events) != 1 || page.Events[0].Source != model.DenialSourceToolBestEffort {
		t.Fatalf("persisted tool_best_effort events=%+v", page.Events)
	}
	if page.Events[0].ReasonCode != "tool_best_effort_socket_access_denied" {
		t.Fatalf("reason=%q", page.Events[0].ReasonCode)
	}
	var storedJSON strings.Builder
	_ = json.NewEncoder(&storedJSON).Encode(page.Events[0])
	if strings.Contains(storedJSON.String(), secret) {
		t.Fatalf("stored event leaked secret: %s", storedJSON.String())
	}

	rec2, matched2, err := RecordToolBestEffortAsync(s, ToolDenialInput{
		TaskID: "t2", Attempt: 1, ToolName: "Bash", Stderr: "srt-win: denied by sandbox",
	})
	if err != nil || !matched2 || rec2.EventType == AuditEventTypeWFP5157OptIn {
		t.Fatalf("async matched=%v err=%v rec=%+v", matched2, err, rec2)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		p, qerr := s.Query(AuditQuery{TaskID: "t2", EventType: AuditEventTypeToolDenial})
		if qerr == nil && len(p.Events) == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("async tool_denial not persisted: %+v err=%v", p, qerr)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestToolBestEffort_NeverWFP5157ByDefault(t *testing.T) {
	if WFP5157EventID != 5157 || AuditEventTypeWFP5157OptIn == "" {
		t.Fatal("WFP 5157 opt-in enum should be reserved")
	}
	rec, ok := NewToolBestEffortAuditRecord(ToolDenialInput{TaskID: "t1", Stderr: "AccessDenied:10013"})
	if !ok {
		t.Fatal("expected access denied classification")
	}
	if rec.EventType == AuditEventTypeWFP5157OptIn || rec.Source == model.DenialSourceWindowsAudit {
		t.Fatalf("default classification must not emit WFP 5157/windows_audit: %+v", rec)
	}
	if !strings.Contains(WFP5157OptInReservedNote, "default") {
		t.Fatal("reserved note must document opt-in only")
	}
}
