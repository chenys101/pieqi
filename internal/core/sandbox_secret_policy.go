package core

import (
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"

	"pieqi/internal/config"
	"pieqi/internal/model"
	"pieqi/internal/sandbox"
)

// M5-6 secret-policy 接线：生产 SecretDenyPolicy 来源 = 宿主私有秘密基线 + 显式 sandbox.secret_deny。
//
// 设计口径：
//   - 显式 sandbox.secret_deny 缺失/为空 => sandbox_secret_policy_unconfigured fail-closed，
//     绝不静默退化为空策略或"无 deny"；
//   - 基线（DefaultSandboxSecretDenySpecs(dataRoot) + 配置中的凭据文件路径）始终合并，
//     显式条目只能追加，不能去掉宿主私有凭据保护；
//   - 路径必须是当前平台绝对路径（Windows 盘符/UNC 由 ResolveTargets 进一步校验），
//     相对路径/空路径/非法标志 => sandbox_secret_policy_invalid fail-closed；
//   - 仅在 enabled=true 的启动装配调用本函数；enabled=false 不触发、不读路径、不建库；
//   - 错误/日志不含秘密路径明文（Error/Detail 只含结构化码，不拼接路径）。

const (
	// SandboxWiringCodeSecretPolicyUnconfigured 未配置显式 secret deny 策略（fail-closed）。
	SandboxWiringCodeSecretPolicyUnconfigured = "sandbox_secret_policy_unconfigured"
	// SandboxWiringCodeSecretPolicyInvalid 显式 secret deny 策略条目非法（fail-closed）。
	SandboxWiringCodeSecretPolicyInvalid = "sandbox_secret_policy_invalid"
)

// BuildSandboxSecretDenyPolicy 从生产配置构造 SecretDenyPolicy 回调。
//
// 返回的回调只返回规范化后的 DenySpec 列表；实际解析（给定/真实双路径、junction/symlink、
// 硬链接 fail-closed）仍由 sandbox.PlanLeaseForTask/SecretPolicy.ResolveTargets 在任务规划时执行。
func BuildSandboxSecretDenyPolicy(cfg *config.Config, dataRoot string) (func(*model.Task) ([]sandbox.DenySpec, error), error) {
	if cfg == nil || len(cfg.Sandbox.SecretDeny) == 0 {
		return nil, &SandboxWiringError{
			Code:   SandboxWiringCodeSecretPolicyUnconfigured,
			Detail: "sandbox.secret_deny is not configured (at least one host-private path is required; fail-closed)",
		}
	}
	root := strings.TrimSpace(dataRoot)
	if root == "" {
		return nil, &SandboxWiringError{
			Code:   SandboxWiringCodeSecretPolicyInvalid,
			Detail: "data root is required to build default secret deny policy (fail-closed)",
		}
	}
	extraPaths := make([]string, 0, 3)
	for _, p := range []string{
		cfg.Auth.FeishuBindingFile,
		cfg.Channels.Lark.CredentialsFile,
		cfg.Auth.Cloudflared.TunnelTokenFile,
	} {
		if strings.TrimSpace(p) != "" {
			extraPaths = append(extraPaths, p)
		}
	}
	baseline := config.DefaultSandboxSecretDenySpecs(root, extraPaths...)
	if len(baseline) == 0 {
		return nil, &SandboxWiringError{
			Code:   SandboxWiringCodeSecretPolicyInvalid,
			Detail: "default host-private secret deny baseline is empty (fail-closed)",
		}
	}
	var specs []sandbox.DenySpec
	for i, sp := range baseline {
		norm, err := normalizeSandboxSecretDenyPath(sp.Path)
		if err != nil {
			return nil, &SandboxWiringError{
				Code:   SandboxWiringCodeSecretPolicyInvalid,
				Detail: fmt.Sprintf("default secret deny baseline[%d] invalid: %s (path redacted)", i, err.Error()),
			}
		}
		reason := strings.TrimSpace(sp.Reason)
		if reason == "" {
			reason = "host_private"
		}
		specs = append(specs, sandbox.DenySpec{
			Path:      norm,
			DenyRead:  true,
			DenyWrite: true,
			Reason:    reason,
		})
	}
	for i, sp := range cfg.Sandbox.SecretDeny {
		norm, err := normalizeSandboxSecretDenyPath(sp.Path)
		if err != nil {
			return nil, &SandboxWiringError{
				Code:   SandboxWiringCodeSecretPolicyInvalid,
				Detail: fmt.Sprintf("sandbox.secret_deny[%d] invalid: %s (path redacted)", i, err.Error()),
			}
		}
		if !sp.DenyRead && !sp.DenyWrite {
			return nil, &SandboxWiringError{
				Code:   SandboxWiringCodeSecretPolicyInvalid,
				Detail: fmt.Sprintf("sandbox.secret_deny[%d] must set deny_read and/or deny_write (fail-closed)", i),
			}
		}
		reason := strings.TrimSpace(sp.Reason)
		if reason == "" {
			reason = "configured_secret"
		}
		specs = append(specs, sandbox.DenySpec{
			Path:      norm,
			DenyRead:  sp.DenyRead,
			DenyWrite: sp.DenyWrite,
			Reason:    reason,
		})
	}
	specs = dedupeSandboxSecretDenySpecs(specs)
	if len(specs) == 0 {
		return nil, &SandboxWiringError{
			Code:   SandboxWiringCodeSecretPolicyInvalid,
			Detail: "resolved secret deny policy is empty (fail-closed)",
		}
	}
	frozen := append([]sandbox.DenySpec(nil), specs...)
	return func(*model.Task) ([]sandbox.DenySpec, error) {
		return append([]sandbox.DenySpec(nil), frozen...), nil
	}, nil
}

func normalizeSandboxSecretDenyPath(raw string) (string, error) {
	p := strings.TrimSpace(raw)
	if p == "" {
		return "", errors.New("path is empty")
	}
	if strings.ContainsRune(p, 0) {
		return "", errors.New("path contains NUL byte")
	}
	if !filepath.IsAbs(p) {
		return "", errors.New("path must be absolute")
	}
	p = filepath.Clean(p)
	if p == "." || p == string(filepath.Separator) {
		return "", errors.New("path is a filesystem root")
	}
	return p, nil
}

func sandboxSecretDenyPathKey(p string) string {
	p = filepath.Clean(p)
	if runtime.GOOS == "windows" {
		return strings.ToLower(p)
	}
	return p
}

func dedupeSandboxSecretDenySpecs(in []sandbox.DenySpec) []sandbox.DenySpec {
	seen := make(map[string]int, len(in))
	out := make([]sandbox.DenySpec, 0, len(in))
	for _, sp := range in {
		key := sandboxSecretDenyPathKey(sp.Path)
		if idx, ok := seen[key]; ok {
			if sp.DenyRead {
				out[idx].DenyRead = true
			}
			if sp.DenyWrite {
				out[idx].DenyWrite = true
			}
			if out[idx].Reason == "" {
				out[idx].Reason = sp.Reason
			}
			continue
		}
		seen[key] = len(out)
		out = append(out, sp)
	}
	return out
}

// redactedSandboxReasonError 保留结构化原因码，但不把路径/底层错误文本拼进 Error()（防秘密路径明文外泄）。
// 原始错误经 Unwrap 保留，供 errors.As / ReasonCode 诊断。
type redactedSandboxReasonError struct {
	code   string
	detail string
	err    error
}

func (e *redactedSandboxReasonError) Error() string {
	if e == nil {
		return ""
	}
	msg := "sandbox: " + e.code
	if e.detail != "" {
		msg += ": " + e.detail
	}
	return sandbox.RedactAuditString(msg)
}

func (e *redactedSandboxReasonError) ReasonCode() string {
	if e == nil {
		return ""
	}
	return e.code
}

func (e *redactedSandboxReasonError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.err
}

// redactSandboxPolicyError 对沙箱策略/路径/ACL 错误做路径脱敏包装：
// 保留 ReasonCode/ACLError/HardLinkError 的结构化码与数量，去掉 path/aliases/下层含路径文本。
func redactSandboxPolicyError(err error) error {
	if err == nil {
		return nil
	}
	var hle *sandbox.HardLinkError
	if errors.As(err, &hle) && hle != nil {
		detail := strings.TrimSpace(hle.Detail)
		if detail == "" {
			detail = "secret hardlink check failed (path redacted)"
		}
		return &redactedSandboxReasonError{code: hle.Code, detail: detail, err: err}
	}
	var ae *sandbox.ACLError
	if errors.As(err, &ae) && ae != nil {
		detail := strings.TrimSpace(ae.Detail)
		if detail == "" {
			detail = "acl operation failed (path redacted)"
		}
		return &redactedSandboxReasonError{code: ae.Code, detail: sandbox.RedactAuditString(detail), err: err}
	}
	var re *sandbox.ReasonError
	if errors.As(err, &re) && re != nil {
		// ReasonError.Detail 可能包含路径（如 "unauthorized reparse point %q"），保守只保留码。
		return &redactedSandboxReasonError{code: re.Code, detail: "path policy rejected (path redacted)", err: err}
	}
	if code := sandbox.ReasonCode(err); code != "" {
		return &redactedSandboxReasonError{code: code, detail: "sandbox policy check failed (path redacted)", err: err}
	}
	return err
}
