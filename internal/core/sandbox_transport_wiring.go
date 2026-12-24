package core

import (
	"os"
	"path/filepath"
	"strings"

	"pieqi/internal/agent/transport"
	"pieqi/internal/model"
	"pieqi/internal/sandbox"
	"pieqi/internal/sandbox/pipe"
)

// SandboxTransportFactory 返回某沙箱任务当前 Attempt 的 ACP Named Pipe 传输工厂。
// 配置缺失/非法/租约未物化一律返回结构化错误（fail-closed）；非沙箱任务拒绝调用。
func (rt *SandboxRuntime) SandboxTransportFactory(task *model.Task) (transport.Factory, error) {
	if rt == nil {
		return nil, &SandboxWiringError{Code: SandboxWiringCodeRuntimeClosed, Detail: "sandbox runtime is nil"}
	}
	cfg, err := rt.sandboxTransportConfig(task)
	if err != nil {
		return nil, err
	}
	rt.mu.Lock()
	builder := rt.newSandboxTransportFactory
	rt.mu.Unlock()
	if builder == nil {
		builder = pipe.NewSandboxFactory
	}
	factory := builder(cfg)
	if factory == nil {
		return nil, &SandboxWiringError{Code: SandboxWiringCodeTransportUnavailable, Detail: "sandbox transport factory builder returned nil (fail-closed)"}
	}
	return factory, nil
}

// sandboxTransportConfig 从已物化 LeasePlan 与显式 deny 规格推导 Named Pipe 传输配置：
//   - WriteRoots：当前任务/Attempt 的 write 操作 path grants（每个持久根都必须传给
//     srt-win exec --write-root，否则不在 write-restricted token 里）+ 同仓共享 git roots；
//   - DenyReads/DenyWrites：显式 secret deny 规格 + 布局 deny overlay（与物化同源）；
//   - SID/srt-win/holder 仅取注入的传输配置，缺失即 fail-closed（不回退 LocalTransport）。
func (rt *SandboxRuntime) sandboxTransportConfig(task *model.Task) (pipe.SandboxConfig, error) {
	if rt == nil {
		return pipe.SandboxConfig{}, &SandboxWiringError{Code: SandboxWiringCodeRuntimeClosed, Detail: "sandbox runtime is nil"}
	}
	if task == nil || !task.IsSandbox() {
		return pipe.SandboxConfig{}, &SandboxWiringError{Code: SandboxWiringCodeTransportUnavailable, Detail: "sandbox transport requires a sandbox task"}
	}
	rt.mu.Lock()
	closed := rt.closed
	srtWin := strings.TrimSpace(rt.transportSrtWinPath)
	userSID := strings.TrimSpace(rt.transportUserSID)
	sandboxSID := strings.TrimSpace(rt.transportSandboxSID)
	holderPID := rt.transportHolderPID
	allowNetworkEgress := rt.allowNetworkEgress
	policy := rt.secretDenyPolicy
	rt.mu.Unlock()
	if closed {
		return pipe.SandboxConfig{}, &SandboxWiringError{Code: SandboxWiringCodeRuntimeClosed, Detail: "sandbox runtime is closed"}
	}
	if srtWin == "" || userSID == "" || sandboxSID == "" || holderPID == 0 {
		return pipe.SandboxConfig{}, &SandboxWiringError{Code: SandboxWiringCodeTransportUnavailable, Detail: "sandbox transport config is incomplete (fail-closed)"}
	}
	if err := sandbox.ValidateExecutable(srtWin); err != nil {
		return pipe.SandboxConfig{}, &SandboxWiringError{Code: SandboxWiringCodeTransportUnavailable, Detail: "sandbox transport srt-win executable unavailable", Err: err}
	}
	if err := sandbox.ValidateSandboxSID(userSID); err != nil {
		return pipe.SandboxConfig{}, &SandboxWiringError{Code: SandboxWiringCodeTransportUnavailable, Detail: "sandbox transport host user SID is invalid", Err: err}
	}
	if err := sandbox.ValidateSandboxSID(sandboxSID); err != nil {
		return pipe.SandboxConfig{}, &SandboxWiringError{Code: SandboxWiringCodeTransportUnavailable, Detail: "sandbox transport sandbox SID is invalid", Err: err}
	}
	if policy == nil {
		return pipe.SandboxConfig{}, &SandboxWiringError{Code: SandboxWiringCodeSecretPolicyMissing, Detail: "sandbox explicit secret deny policy is not configured"}
	}
	plan, err := rt.PlanForTask(task)
	if err != nil {
		return pipe.SandboxConfig{}, err
	}
	roots := make([]string, 0, 4)
	seenRoots := make(map[string]struct{})
	addRoot := func(raw string) {
		p := strings.TrimSpace(raw)
		if p == "" {
			return
		}
		key := strings.ToLower(filepath.Clean(p))
		if _, ok := seenRoots[key]; ok {
			return
		}
		seenRoots[key] = struct{}{}
		roots = append(roots, p)
	}
	for _, g := range plan.Grants {
		if g.Operation != sandbox.OperationWrite {
			continue
		}
		if !strings.EqualFold(strings.TrimSpace(g.Resource.Kind), "path") {
			continue
		}
		addRoot(g.Resource.Value)
	}
	if len(roots) == 0 {
		return pipe.SandboxConfig{}, &SandboxWiringError{Code: SandboxWiringCodeLeaseMissing, Detail: "sandbox transport has no write roots"}
	}
	// 同仓共享 git roots 走持久 grant（不入 LeasePlan）；srt-win exec 必须一并传入 --write-root。
	if repo := strings.TrimSpace(task.ProjectPath); repo != "" {
		if st, serr := os.Stat(filepath.Join(repo, ".git")); serr == nil && st.IsDir() {
			shared, serr := sandbox.SharedRootsForRepo(sandbox.CanonicalHostPath(repo))
			if serr != nil {
				return pipe.SandboxConfig{}, &SandboxWiringError{Code: SandboxWiringCodeTransportUnavailable, Detail: "resolve sandbox shared write roots failed", Err: serr}
			}
			for _, p := range shared {
				addRoot(p)
			}
		}
	}
	specs, err := resolveTaskDenySpecs(task, policy)
	if err != nil {
		return pipe.SandboxConfig{}, err
	}
	denyReads := make([]string, 0, len(specs))
	denyWrites := make([]string, 0, len(specs))
	seenReads := make(map[string]struct{})
	seenWrites := make(map[string]struct{})
	for _, spec := range specs {
		p := strings.TrimSpace(spec.Path)
		if p == "" {
			continue
		}
		key := strings.ToLower(filepath.Clean(p))
		if spec.DenyRead {
			if _, ok := seenReads[key]; !ok {
				seenReads[key] = struct{}{}
				denyReads = append(denyReads, p)
			}
		}
		if spec.DenyWrite {
			if _, ok := seenWrites[key]; !ok {
				seenWrites[key] = struct{}{}
				denyWrites = append(denyWrites, p)
			}
		}
	}
	return pipe.SandboxConfig{
		SrtWinPath:         srtWin,
		HolderPID:          holderPID,
		WriteRoots:         roots,
		DenyWrites:         denyWrites,
		DenyReads:          denyReads,
		UserSID:            userSID,
		SandboxSID:         sandboxSID,
		AllowNetworkEgress: allowNetworkEgress,
	}, nil
}
