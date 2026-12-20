package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"pieqi/internal/model"
)

// TestAPI_CreateTaskShortPathLogicalTaskID 短路径创建：LogicalTaskID = TaskID。
func TestAPI_CreateTaskShortPathLogicalTaskID(t *testing.T) {
	_, _, r := setupAPITest(t)
	repoDir := t.TempDir()
	body, _ := json.Marshal(createTaskReq{ProjectPath: repoDir, Prompt: "logical id"})
	w := httptest.NewRecorder()
	req, _ := http.NewRequest("POST", "/api/tasks", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	var created model.Task
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.ID == "" {
		t.Fatal("task ID empty")
	}
	if created.LogicalTaskID != created.ID {
		t.Fatalf("LogicalTaskID=%q, want TaskID=%q", created.LogicalTaskID, created.ID)
	}
	if created.EffectiveAttempt() != 1 {
		t.Fatalf("EffectiveAttempt=%d, want 1", created.EffectiveAttempt())
	}
}
