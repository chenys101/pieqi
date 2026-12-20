package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"pieqi/internal/agent"
	"pieqi/internal/model"
)

func TestAPI_CreateTaskWorktreeOption(t *testing.T) {
	srv, store, r := setupAPITest(t)
	srv.SetAgents([]agent.AgentInfo{
		{Name: agent.AgentClaude, DisplayName: "Claude Code"},
		{Name: agent.AgentQoder, DisplayName: "Qoder CLI"},
	}, agent.AgentClaude)
	repoDir := t.TempDir()
	post := func(t *testing.T, body createTaskReq) model.Task {
		t.Helper()
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		req, _ := http.NewRequest("POST", "/api/tasks", bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		if w.Code != http.StatusCreated {
			t.Fatalf("status=%d body=%s, want 201", w.Code, w.Body.String())
		}
		var task model.Task
		if err := json.Unmarshal(w.Body.Bytes(), &task); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		return task
	}
	absRepo, err := filepath.Abs(repoDir)
	if err != nil {
		t.Fatal(err)
	}

	defaultTask := post(t, createTaskReq{ProjectPath: repoDir, Prompt: "default layout"})
	if defaultTask.Worktree {
		t.Fatalf("default task Worktree=true: %+v", defaultTask)
	}
	if !strings.EqualFold(filepath.Clean(defaultTask.WorktreePath), filepath.Clean(absRepo)) {
		t.Fatalf("default WorktreePath=%q want project root %q", defaultTask.WorktreePath, absRepo)
	}

	wtTask := post(t, createTaskReq{ProjectPath: repoDir, Prompt: "worktree layout", Worktree: true})
	if !wtTask.Worktree {
		t.Fatalf("worktree=true task field lost: %+v", wtTask)
	}
	if wtTask.WorktreePath != "" {
		t.Fatalf("worktree=true task WorktreePath=%q want empty (runner creates worktree)", wtTask.WorktreePath)
	}
	if !strings.EqualFold(filepath.Clean(wtTask.ProjectPath), filepath.Clean(absRepo)) {
		t.Fatalf("worktree=true ProjectPath=%q want %q", wtTask.ProjectPath, absRepo)
	}
	persisted, ok := store.Get(wtTask.ID)
	if !ok || persisted == nil {
		t.Fatalf("persisted task missing: %s", wtTask.ID)
	}
	if !persisted.Worktree || persisted.WorktreePath != "" {
		t.Fatalf("persisted task lost worktree field: worktree=%v path=%q", persisted.Worktree, persisted.WorktreePath)
	}
}
