package api

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"pieqi/internal/auth"
	"pieqi/internal/core"
)

// M4-2 API 侧：创建 Attempt+1 后旧 Attempt hook token 立即失效，新 Attempt token 绑定新 (TaskID, Attempt)。
func TestM42_API_CreateAttemptRetiresOldHookToken(t *testing.T) {
	env := newG5G6APITestEnv(t, 5*time.Second)
	work := filepath.Join(env.home, "work-m42")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	src := seedFailedAttemptTask(t, env, work)
	oldTok, err := env.hooks.IssueHookToken(src.ID, 1)
	if err != nil || oldTok == "" {
		t.Fatalf("issue old hook token: %q %v", oldTok, err)
	}
	if tid, att, ok := env.hooks.AuthenticateHookToken(oldTok); !ok || tid != src.ID || att != 1 {
		t.Fatalf("old token pre-auth=(%q,%d,%v)", tid, att, ok)
	}

	admin := env.hostHeader(t, auth.HostRoleAdmin)
	code, body := env.do(t, "POST", "/api/tasks/"+src.ID+"/attempts", `{"start":false}`, admin)
	if code != http.StatusCreated {
		t.Fatalf("create attempt status=%d body=%s", code, body)
	}
	// 旧 Attempt token 已被回收，不能用于 /internal/hook 或 create-only 注册。
	if _, _, ok := env.hooks.AuthenticateHookToken(oldTok); ok {
		t.Fatal("old attempt hook token still authenticates after attempt+1 creation")
	}
	if _, err := env.hooks.RegisterPendingWithToken(oldTok, core.HookPayload{
		TaskID: src.ID, ToolName: "Bash", ToolUseID: "c-old", RequestID: "r-old",
	}); !errors.Is(err, core.ErrHookTokenInvalid) {
		t.Fatalf("old token register err=%v want ErrHookTokenInvalid", err)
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
	// 新 Attempt 使用独立 token。
	newTok, err := env.hooks.IssueHookToken(next.ID, next.Attempt)
	if err != nil || newTok == "" || newTok == oldTok {
		t.Fatalf("issue new hook token: %q %v", newTok, err)
	}
	if tid, att, ok := env.hooks.AuthenticateHookToken(newTok); !ok || tid != next.ID || att != 2 {
		t.Fatalf("new token auth=(%q,%d,%v) want (%q,2,true)", tid, att, ok, next.ID)
	}
}
