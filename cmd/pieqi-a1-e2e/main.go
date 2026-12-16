// cmd/pieqi-a1-e2e：M3-1 A1 卡片等价性的**隔离测试 harness** 独立入口。
//
// 仅测试用：不是产品服务入口，不进生产发布（cmd/pieqi 不 import 它，也不含 /__a1 路由）。
// 它挂真实 internal/api 路由 + 真实 auth 中间件 + 临时 PIEQI_HOME/DB，配 fake agent
// 与测试 sandbox 替身，监听 127.0.0.1:0 并输出随机端口/控制令牌给 Playwright。
// 用法：
//
//	go run ./cmd/pieqi-a1-e2e --data-root .tmp-m3-1-e2e/data --web-dist web/dist
//
// 标准输出首行 `A1_HARNESS_READY {json}` 表示就绪；收到 SIGINT/SIGTERM 时清理并退出。
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"pieqi/internal/a1e2e"
)

func main() {
	dataRoot := flag.String("data-root", filepath.Join(".tmp-m3-1-e2e", "data"), "isolated data root (must not be real ~/.pieqi)")
	webDist := flag.String("web-dist", "", "frontend dist directory to serve (optional)")
	controlToken := flag.String("control-token", "", "control plane token (optional; random when empty)")
	flag.Parse()

	absData, err := filepath.Abs(*dataRoot)
	if err == nil {
		*dataRoot = absData
	}
	absWeb := ""
	if *webDist != "" {
		if a, err := filepath.Abs(*webDist); err == nil {
			absWeb = a
		} else {
			absWeb = *webDist
		}
	}

	h, err := a1e2e.New(a1e2e.Config{
		DataRoot:     *dataRoot,
		WebDist:      absWeb,
		ControlToken: *controlToken,
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "a1e2e harness start failed:", err)
		os.Exit(1)
	}
	ready := map[string]any{
		"base_url":       h.BaseURL(),
		"port":           h.Port(),
		"data_root":      h.DataRoot(),
		"control_token":  h.ControlToken(),
		"web_dist_ready": h.WebDistReady(),
		"pid":            os.Getpid(),
	}
	b, _ := json.Marshal(ready)
	fmt.Println("A1_HARNESS_READY " + string(b))

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	<-sigCh
	if err := h.Close(); err != nil {
		fmt.Fprintln(os.Stderr, "a1e2e harness close error:", err)
		os.Exit(1)
	}
}
