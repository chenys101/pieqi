package api

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

)

// M4-2 API 侧：创建 Attempt+1 后旧 Attempt 保持 failed 且被标记接替，新 Attempt 归属正确。
func TestM42_API_CreateAttemptPreservesOldAttemptState(t *testing.T) {
	env := newG5G6APITestEnv(t, 5*time.Second)
	work := filepath.Join(env.home, "work-m42")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	src := seedFailedAttemptTask(t, env, work)
	admin := env.hostHeader(t)
	code, body := env.do(t, "POST", "/api/tasks/"+src.ID+"/attempts", `{"start":false}`, admin)
	if code != http.StatusCreated {
		t.Fatalf("create attempt status=%d body=%s", code, body)
	}
	// 旧 Attempt 仍为 failed，且带接替标记。
	oldAfter, ok := env.store.Get(src.ID)
	if !ok || oldAfter.Status != "failed" || oldAfter.SupersededByTaskID == "" {
		t.Fatalf("old attempt state wrong: %+v", oldAfter)
	}
	next, ok := env.store.Get(oldAfter.SupersededByTaskID)
	if !ok || next == nil || next.Attempt != 2 || next.LogicalTaskID != src.ID {
		t.Fatalf("new attempt wrong: %+v", next)
	}

}
