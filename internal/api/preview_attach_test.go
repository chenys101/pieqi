// preview_attach_test.go P1 Preview Attach（p1-design.md §10）测试：
// URL 拼接单测 + 端点集成（preview running + tunnel active 前置校验）。
package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"pieqi/internal/auth"
	"pieqi/internal/config"
	"pieqi/internal/core"
	"pieqi/internal/model"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

func TestAttachPreviewURL(t *testing.T) {
	cases := []struct {
		name, full, taskID, want string
	}{
		{
			name: "带 token",
			full: "https://abc.trycloudflare.com?token=seCret123",
			taskID: "t1",
			want: "https://abc.trycloudflare.com/preview/t1/?token=seCret123",
		},
		{
			name: "无 token",
			full: "https://abc.trycloudflare.com",
			taskID: "t2",
			want: "https://abc.trycloudflare.com/preview/t2/",
		},
		{
			name: "空 URL",
			full: "",
			taskID: "t3",
			want: "",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := attachPreviewURL(tc.full, tc.taskID); got != tc.want {
				t.Fatalf("attachPreviewURL(%q) = %q, want %q", tc.full, got, tc.want)
			}
		})
	}
}

// setupAttachTest 建 Server（含 preview + tunnel）与带 preview 覆盖文件的 worktree。
// 覆盖命令用 node 一行 HTTP server 监听 $PORT（framework=node → env 注入 PORT）。
func setupAttachTest(t *testing.T) (*Server, *core.TaskStore, *gin.Engine, *model.Task) {
	t.Helper()
	// preview 把 dev server 日志写到 $PIEQI_HOME（默认 ~/.pieqi）。两件事：
	//   1) 测试不该往用户真实数据目录里丢 preview-*.log；
	//   2) 沙箱/低完整性进程对 ~/.pieqi 的写入会被拒（Access is denied），
	//      preview 直接 state=error，表面症状是"15s 起不来"——2026-12-11 实测根因，
	//      与 preview 逻辑无关。指到测试自己的可写目录即可，不需要 skip。
	t.Setenv("PIEQI_HOME", apiTestTempDir(t))

	// 前提：PATH 里有 node —— 下面的 docs/preview.json 覆盖命令就是 node 单行服务。
	// 缺 node 是环境不满足，不是产品缺陷。
	if _, err := exec.LookPath("node"); err != nil {
		t.Skipf("前提不成立：PATH 中没有 node（preview 覆盖命令依赖它）：%v", err)
	}

	gin.SetMode(gin.TestMode)
	store := openTaskStore(t, apiTestTempDir(t))
	bus := core.NewEventBus()
	hooks := core.NewHookService(0)
	wm := core.NewWorktreeManager(zap.NewNop(), apiTestTempDir(t))
	runner := core.NewTaskRunner(zap.NewNop(), store, wm, bus, hooks, "", "bypassPermissions", false, "", 0, nil, 0, 0)

	// worktree：docs/preview.json 覆盖 → node 单行 server
	wt := apiTestTempDir(t)
	override := `{"framework":"node","command":["node","-e","require('http').createServer((q,s)=>s.end('ok')).listen(process.env.PORT)"],"port":0,"cwd":""}`
	if err := os.MkdirAll(filepath.Join(wt, "docs"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, "docs", "preview.json"), []byte(override), 0644); err != nil {
		t.Fatal(err)
	}
	task, err := store.Create(&model.Task{ProjectID: "attach", ProjectPath: wt, WorktreePath: wt, Prompt: "preview"})
	if err != nil {
		t.Fatal(err)
	}

	srv := NewServer(&config.Config{}, store, runner, hooks, bus, nil, nil)
	srv.SetFeedback(core.NewFeedbackStore(zap.NewNop(), apiTestTempDir(t)), core.NewPreviewManager(zap.NewNop()))
	srv.SetCheckRunner(core.NewCheckRunner(zap.NewNop(), apiTestTempDir(t)))

	// 隧道：fake cloudflared（复用 tunnel_test 的桩）
	svc := newAuthSvcForTest(t)
	tm := auth.NewTunnelManager(auth.TunnelConfig{
		BinaryPath: fakeCFForAPITest(t),
		LocalURL:   "http://localhost:3000",
		Tokens:     svc.Tokens,
	})
	srv.tunnel = tm

	r := gin.New()
	srv.Register(r)
	return srv, store, r, task
}

// waitPreviewRunning 轮询 preview 状态直到 running（node 启动 ~百毫秒）。
//
// 超时**不**跳过：setupAttachTest 已把 PIEQI_HOME 指到测试自己的可写目录、
// 并确认 PATH 里有 node —— 造成「15s 起不来」的两类环境原因都被排除了
// （日志目录不可写、命令不存在），此时起不来就是产品问题，要看见它。
// 失败时把最后的 state 与 dev server 日志尾带出来，省掉二次复现。
func waitPreviewRunning(t *testing.T, srv *Server, task *model.Task) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if st := srv.preview.Status(task); st.State == core.PreviewRunning {
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
	st := srv.preview.Status(task)
	logPath := filepath.Join(os.Getenv("PIEQI_HOME"), "preview-"+task.ID+".log")
	logTail, _ := os.ReadFile(logPath)
	t.Fatalf("preview not running within 15s: state=%q framework=%q port=%d log=%q",
		st.State, st.Framework, st.Port, string(logTail))
}

func TestAPI_P1_PreviewAttach(t *testing.T) {
	srv, _, r, task := setupAttachTest(t)

	// 前置不足：preview 未启动 → 409
	w := httptest.NewRecorder()
	req, _ := http.NewRequest("GET", "/api/tasks/"+task.ID+"/preview/attach", nil)
	r.ServeHTTP(w, req)
	if w.Code != http.StatusConflict {
		t.Fatalf("no preview → 409, got %d body=%s", w.Code, w.Body.String())
	}

	// 启动 preview（node server 监听 $PORT）
	if err := srv.preview.Start(task); err != nil {
		t.Fatalf("preview start: %v", err)
	}
	waitPreviewRunning(t, srv, task)

	// 隧道未启动 → 409
	w = httptest.NewRecorder()
	req, _ = http.NewRequest("GET", "/api/tasks/"+task.ID+"/preview/attach", nil)
	r.ServeHTTP(w, req)
	if w.Code != http.StatusConflict {
		t.Fatalf("no tunnel → 409, got %d body=%s", w.Code, w.Body.String())
	}

	// 启动隧道 → 200 {url, qr}
	if _, err := srv.tunnel.Start(context.Background(), time.Minute); err != nil {
		t.Fatalf("tunnel start: %v", err)
	}
	defer srv.tunnel.Stop(context.Background())

	w = httptest.NewRecorder()
	req, _ = http.NewRequest("GET", "/api/tasks/"+task.ID+"/preview/attach", nil)
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("attach → 200, got %d body=%s", w.Code, w.Body.String())
	}
	var resp struct {
		URL string `json:"url"`
		QR  string `json:"qr"`
	}
	json.Unmarshal(w.Body.Bytes(), &resp)

	wantPrefix := "https://api-test.trycloudflare.com/preview/" + task.ID + "/?token="
	if len(resp.URL) <= len(wantPrefix) || resp.URL[:len(wantPrefix)] != wantPrefix {
		t.Fatalf("url = %q, want prefix %q", resp.URL, wantPrefix)
	}
	if resp.QR == "" || len(resp.QR) < len("/api/tunnel/qrcode?text=") {
		t.Fatalf("qr = %q", resp.QR)
	}

	// 收尾：停 preview
	srv.preview.Stop(task.ID)
}
