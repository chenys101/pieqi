//go:build ignore

package main

import (
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"pieqi/internal/api"
	"pieqi/internal/auth"
	"pieqi/internal/config"
	"pieqi/internal/core"
	"pieqi/internal/model"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

func writeLine(path, line string) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return
	}
	_, _ = f.WriteString(line + "\n")
	_ = f.Close()
}

func main() {
	home := flag.String("home", "", "temp data root")
	flag.Parse()
	if *home == "" {
		fmt.Fprintln(os.Stderr, "missing -home")
		os.Exit(2)
	}
	if err := os.MkdirAll(*home, 0700); err != nil {
		fmt.Fprintln(os.Stderr, "mkdir home:", err)
		os.Exit(2)
	}
	gin.SetMode(gin.ReleaseMode)

	store, err := core.NewTaskStore(filepath.Join(*home, "tasks"))
	if err != nil {
		fmt.Fprintln(os.Stderr, "task store:", err)
		os.Exit(2)
	}
	bus := core.NewEventBus()
	hooks := core.NewHookService(5 * time.Second)
	wm := core.NewWorktreeManager(zap.NewNop(), *home)
	runner := core.NewTaskRunner(zap.NewNop(), store, wm, bus, hooks, "", "bypassPermissions", false, "", 0, nil, 0, 0)
	cfg := &config.Config{}
	cfg.API.Enabled = true
	cfg.Channels.Lark.CredentialsFile = filepath.Join(*home, "lark_credentials.json")
	srv := api.NewServer(cfg, store, runner, hooks, bus, nil, nil)

	bindings, err := auth.NewBindingStore(filepath.Join(*home, "binding.json"))
	if err != nil {
		fmt.Fprintln(os.Stderr, "binding store:", err)
		os.Exit(2)
	}
	if _, err := bindings.Bind(auth.Binding{OpenID: "ou_seed"}); err != nil {
		fmt.Fprintln(os.Stderr, "seed binding:", err)
		os.Exit(2)
	}
	creds, err := auth.NewHostCredentials(*home)
	if err != nil {
		fmt.Fprintln(os.Stderr, "host creds:", err)
		os.Exit(2)
	}
	svc := &auth.Service{
		Debug:           auth.NewDebugSwitch(false),
		Bindings:        bindings,
		Tokens:          auth.NewTokenStore(),
		Limiter:         auth.NewIPLimiter(1000, time.Minute),
		HostCredentials: creds,
		HostSessions:    auth.NewHostSessionStore(),
	}
	srv.SetAuth(svc, nil)

	settings, err := core.NewSettingsStore(filepath.Join(*home, "settings.json"))
	if err != nil {
		fmt.Fprintln(os.Stderr, "settings store:", err)
		os.Exit(2)
	}
	srv.SetSettingsStore(settings)
	bots, err := core.NewBotStore(filepath.Join(*home, "bots"))
	if err != nil {
		fmt.Fprintln(os.Stderr, "bot store:", err)
		os.Exit(2)
	}
	srv.SetBotStore(bots)
	srv.SetBotChangeHook(func() { writeLine(filepath.Join(*home, "bot_changed.marker"), "bot_changed") })
	restartMarker := filepath.Join(*home, "restart_called.marker")
	restartOnlyMarker := filepath.Join(*home, "restart_only_called.marker")
	srv.SetSelfRestart(
		func() bool { return false },
		func(string) { writeLine(restartMarker, "restart_called") },
		func() string { return filepath.Join(*home, "pieqi.new.exe") },
	)
	srv.SetRestartOnly(func(string) { writeLine(restartOnlyMarker, "restart_only_called") })
	_ = model.Task{}

	reqLog := filepath.Join(*home, "requests.log")
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Next()
		writeLine(reqLog, fmt.Sprintf("%s %s %d", c.Request.Method, c.Request.URL.Path, c.Writer.Status()))
	})
	srv.Register(r)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		fmt.Fprintln(os.Stderr, "listen:", err)
		os.Exit(2)
	}
	token, err := creds.RoleToken(auth.HostRoleAdmin)
	if err != nil {
		fmt.Fprintln(os.Stderr, "admin token:", err)
		os.Exit(2)
	}
	if err := os.WriteFile(filepath.Join(*home, "g5admintoken.txt"), []byte(token), 0600); err != nil {
		fmt.Fprintln(os.Stderr, "write token:", err)
		os.Exit(2)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	if err := os.WriteFile(filepath.Join(*home, "g5port.txt"), []byte(fmt.Sprintf("%d", port)), 0600); err != nil {
		fmt.Fprintln(os.Stderr, "write port:", err)
		os.Exit(2)
	}
	fmt.Printf("G5_SERVER_READY pid=%d addr=%s\n", os.Getpid(), ln.Addr().String())
	if err := http.Serve(ln, r); err != nil {
		fmt.Fprintln(os.Stderr, "serve:", err)
		os.Exit(1)
	}
}