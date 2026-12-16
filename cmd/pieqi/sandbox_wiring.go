package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"pieqi/internal/config"
	"pieqi/internal/core"
	"pieqi/internal/sandbox"

	"github.com/chenys101/pieqi/sandboxd/doctor"
	"go.uber.org/zap"
)

// sandboxDoctorPortConfig 把当前监听/隧道配置注入 doctor 敏感端口告警分析（不 bind/dial/scan）。
func sandboxDoctorPortConfig(cfg *config.Config) *doctor.PortConfig {
	if cfg == nil {
		return nil
	}
	authMode := "host_credential"
	if cfg.Auth.Access.Enabled {
		authMode = "cf_access"
	} else if strings.TrimSpace(cfg.Auth.Cloudflared.Mode) != "" {
		authMode = "token"
	}
	mode := strings.TrimSpace(cfg.Auth.Cloudflared.Mode)
	addr := cfg.Server.ListenAddress()
	return &doctor.PortConfig{
		Listeners: []doctor.ListenerInfo{{
			Name:      "server",
			Kind:      "http",
			Address:   addr,
			Port:      cfg.Server.Port,
			Sensitive: true,
			AuthMode:  authMode,
		}},
		CloudTunnelEnabled: mode != "",
		CloudTunnelMode:    mode,
	}
}

// productionSandboxACLBackend 构造生产 srt-win ACL adapter。
// 安装/身份解析（sandbox SID）由 M5-3 installer 提供；缺失即 fail-closed（不伪造 SID）。
func productionSandboxACLBackend() (sandbox.ACLBackend, error) {
	binary := strings.TrimSpace(os.Getenv("PIEQI_SANDBOX_SRTWIN_PATH"))
	if binary == "" {
		binary = `C:\ProgramData\pqsrt\srt-win.exe`
	}
	sid := strings.TrimSpace(os.Getenv("PIEQI_SANDBOX_USER_SID"))
	if sid == "" {
		return nil, errors.New("PIEQI_SANDBOX_USER_SID is required (sandboxd installer M5-3 not wired)")
	}
	return sandbox.NewSrtWinACLBackend(binary, strconv.Itoa(os.Getpid()), sid, nil), nil
}

// sandboxSecretPolicyBuilder 可注入（测试可替换）；生产默认为配置驱动构建器。
var sandboxSecretPolicyBuilder = core.BuildSandboxSecretDenyPolicy

// assembleSandboxRuntimeForServer 是 main 的生产装配入口；enabled=false 时直接返回 (nil, nil)。
func assembleSandboxRuntimeForServer(ctx context.Context, cfg *config.Config, dataRoot string, logger *zap.Logger, store *core.TaskStore, execPath string) (*core.SandboxRuntime, error) {
	if cfg == nil || !cfg.Sandbox.Enabled {
		return nil, nil
	}
	if store == nil {
		return nil, &core.SandboxWiringError{Code: core.SandboxWiringCodeLeaseStoreFailed, Detail: "task store is nil"}
	}
	backend, err := productionSandboxACLBackend()
	if err != nil {
		return nil, &core.SandboxWiringError{Code: core.SandboxWiringCodeACLBackendUnavailable, Detail: err.Error()}
	}
	// M5-6 secret-policy：enabled=true 时必须从生产配置构造显式秘密 deny 策略并注入；
	// 配置缺失/空/非法返回结构化错误（fail-closed，不进入后续审计/doctor/租约装配）。
	secretPolicy, err := sandboxSecretPolicyBuilder(cfg, dataRoot)
	if err != nil {
		return nil, err
	}
	return core.AssembleSandboxRuntime(ctx, core.SandboxWiringOptions{
		Enabled:          true,
		DataRoot:         dataRoot,
		Logger:           logger,
		LeaseRepo:        store.SandboxLeaseRepo(),
		ActiveAttempts:   core.ActiveSandboxAttempts(store),
		AuditDir:         filepath.Join(dataRoot, "sandbox", "audit"),
		ACLBackend:       backend,
		DoctorListeners:  sandboxDoctorPortConfig(cfg),
		HelperExe:        execPath,
		HelperArgs:       []string{"fs-helper"},
		HostEnv:          os.Environ(),
		Now:              time.Now,
		SecretDenyPolicy: secretPolicy,
	})
}
