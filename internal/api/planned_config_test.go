package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"pieqi/internal/agent"
	"pieqi/internal/model"
)

// TestAPI_SetPlannedConfig_OnlyPlanned 开工前改 Agent：planned 可写，running 拒绝。
func TestAPI_SetPlannedConfig_OnlyPlanned(t *testing.T) {
	srv, store, r := setupAPITest(t)
	srv.SetAgents([]agent.AgentInfo{{Name: "cursor"}, {Name: "claude"}}, "cursor")

	planned, err := store.Create(&model.Task{
		ID: "t-plan", Status: model.TaskPlanned, Prompt: "p", Agent: "claude",
	})
	if err != nil {
		t.Fatal(err)
	}
	running, err := store.Create(&model.Task{
		ID: "t-run", Status: model.TaskRunning, Prompt: "p", Agent: "claude",
	})
	if err != nil {
		t.Fatal(err)
	}

	body, _ := json.Marshal(map[string]string{"agent": "cursor", "model": "composer"})
	req, _ := http.NewRequest("POST", "/api/tasks/"+planned.ID+"/planned-config", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("planned status=%d body=%s", w.Code, w.Body.String())
	}
	got, ok := store.Get(planned.ID)
	if !ok || got.Agent != "cursor" || got.Model != "composer" {
		t.Fatalf("want cursor/composer, got %+v", got)
	}
	if got.Status != model.TaskPlanned {
		t.Fatalf("must stay planned, got %s", got.Status)
	}

	req2, _ := http.NewRequest("POST", "/api/tasks/"+running.ID+"/planned-config", bytes.NewReader(body))
	req2.Header.Set("Content-Type", "application/json")
	w2 := httptest.NewRecorder()
	r.ServeHTTP(w2, req2)
	if w2.Code != http.StatusConflict {
		t.Fatalf("running want 409, got %d %s", w2.Code, w2.Body.String())
	}
}
