// Package sandbox 提供沙箱 v5 的权限判定骨架（M1）。
//
// 权限链：Classify → ForbiddenPolicy（两模式恒执行）→（沙箱? LeaseCheck）→ autoApprove → 卡片。
// 非沙箱实现恒返回 InLease：编排层对有无沙箱无感知是构造性的，不靠调用方约定。
// Forbidden 类能力级资源两种模式都直接拒、不产生卡；非沙箱模式不宣称抵御同用户 agent 直接调用。
package sandbox

import (
	"encoding/json"
	"regexp"
	"strings"
	"time"

	"pieqi/internal/agent"
	"pieqi/internal/model"
)

// Verdict 沙箱/权限判定三值契约。
type Verdict int

const (
	// InLease 交回原链路：L0/L1 可免审，L2/L3 照旧弹卡。
	InLease Verdict = iota
	// OutOfLease 租约外：强制人工卡（沙箱模式允许 = 扩租约；拒绝 = 同今天）。
	OutOfLease
	// Forbidden 永不可申请：两模式都直接拒，不产生卡。
	Forbidden
)

func (v Verdict) String() string {
	switch v {
	case InLease:
		return "in_lease"
	case OutOfLease:
		return "out_of_lease"
	case Forbidden:
		return "forbidden"
	default:
		return "unknown"
	}
}

// Scope Grant 的占位范围（可去重、可过期；M1-5 接入 LeasePlan/LeaseGrant）。
type Scope struct {
	Resource  string
	Operation string
	TTL       time.Duration
	MaxUses   int
}

// Sandbox 沙箱 backend 接口（M1 只落骨架；Grant 为占位）。
type Sandbox interface {
	// Check 在 autoApprove 之前执行；Forbidden 直接拒、OutOfLease 强制人工、InLease 交回原链路。
	Check(task *model.Task, req agent.PermissionRequest) Verdict
	// Grant 允许后如何落地：非沙箱 = 空操作；沙箱 = 扩 ACL / 挂卷 / 放行域名。
	Grant(task *model.Task, req agent.PermissionRequest, scope Scope) error
}

// NoSandbox 非沙箱实现：Check 恒 InLease，Grant 空操作（无感知是构造性的）。
type NoSandbox struct{}

func (NoSandbox) Check(*model.Task, agent.PermissionRequest) Verdict { return InLease }
func (NoSandbox) Grant(*model.Task, agent.PermissionRequest, Scope) error {
	return nil
}

// NonSandbox 是 NoSandbox 的兼容别名。
type NonSandbox = NoSandbox

// ForbiddenPolicy 永不可申请能力/路径清单（能力级、模式无关、两模式恒执行）。
//
// 它挡的是「能力本身不该有」而不是「需要人点一下」：管理 API、hook 入口、
// 设置写入（spawn_overrides / PATCH settings）、.ssh 与 .git 关键元数据。
// 非沙箱模式只保证未鉴权 API 拒绝 + 中介路径策略一致，不宣称抵御同用户 agent。
type ForbiddenPolicy struct{}

var (
	patchWordRe = regexp.MustCompile(`(?i)\bpatch\b`)
)

// Evaluate 返回 Forbidden/原因；不在禁止清单内返回 InLease（ForbiddenPolicy 不产生 OutOfLease）。
func (ForbiddenPolicy) Evaluate(req agent.PermissionRequest) (Verdict, string) {
	texts := forbiddenTexts(req)
	writeish := forbiddenWriteish(req)
	for _, t := range texts {
		lower := strings.ToLower(strings.ReplaceAll(t, "\\", "/"))
		if hasPathComponent(lower, ".ssh") || hasPathSequence(lower, ".git", "commondir") {
			return Forbidden, "forbidden_path"
		}
		if writeish && (hasPathSequence(lower, ".git", "config") ||
			hasPathSequence(lower, ".git", "hooks") ||
			hasPathSequence(lower, ".git", "info") ||
			strings.HasSuffix(strings.TrimRight(lower, "/"), "/.git")) {
			return Forbidden, "forbidden_git_metadata"
		}
		for _, cap := range []string{
			"/api/admin", "/internal/hook", "/api/auth/bind", "/api/auth/unbind",
			"/api/larkreg/", "spawn_overrides",
		} {
			if strings.Contains(lower, cap) {
				return Forbidden, "forbidden_capability"
			}
		}
		if strings.Contains(lower, "/api/settings") && patchWordRe.MatchString(lower) {
			return Forbidden, "forbidden_settings_mutation"
		}
	}
	return InLease, ""
}

// Check 满足统一判定形状（ForbiddenPolicy 模式无关；task 参数保留给未来租约交集判断）。
func (p ForbiddenPolicy) Check(_ *model.Task, req agent.PermissionRequest) Verdict {
	v, _ := p.Evaluate(req)
	return v
}

// Reason 返回 Forbidden 原因（非 Forbidden 时为空）。
func (p ForbiddenPolicy) Reason(req agent.PermissionRequest) string {
	_, reason := p.Evaluate(req)
	return reason
}

func forbiddenTexts(req agent.PermissionRequest) []string {
	var out []string
	seen := make(map[string]struct{})
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s == "" {
			return
		}
		if _, ok := seen[s]; ok {
			return
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	add(req.ToolTitle)
	add(req.CanonicalOp)
	add(req.ContentText)
	for _, r := range req.Resources {
		add(r)
	}
	if len(req.RawInput) > 0 {
		add(string(req.RawInput))
		if m, ok := rawObject(req.RawInput); ok {
			for _, k := range []string{
				"command", "cmd", "code", "script", "input", "shell",
				"url", "uri", "path", "file_path", "notebook_path", "filename",
				"target_file", "source", "destination", "old_path", "new_path",
				"toolName", "tool_name", "tool", "name", "method",
			} {
				if s, ok := m[k].(string); ok {
					add(s)
				}
			}
			for _, k := range []string{"paths", "args"} {
				if arr, ok := m[k].([]any); ok {
					for _, e := range arr {
						if s, ok := e.(string); ok {
							add(s)
						}
					}
				}
			}
		}
	}
	return out
}

func forbiddenWriteish(req agent.PermissionRequest) bool {
	switch strings.ToLower(strings.TrimSpace(req.ToolKind)) {
	case "edit", "move", "delete", "execute":
		return true
	}
	title := strings.ToLower(strings.TrimSpace(req.ToolTitle))
	for _, w := range []string{"write", "edit", "multiedit", "notebookedit", "delete", "move", "rename"} {
		if title == w || strings.HasPrefix(title, w+" ") {
			return true
		}
	}
	return false
}

func rawObject(raw []byte) (map[string]any, bool) {
	if len(raw) == 0 {
		return nil, false
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil || m == nil {
		return nil, false
	}
	return m, true
}

func hasPathComponent(s, comp string) bool {
	for _, p := range strings.Split(s, "/") {
		if strings.TrimSpace(p) == comp {
			return true
		}
	}
	return false
}

func hasPathSequence(s string, parts ...string) bool {
	segs := strings.Split(s, "/")
	for i := 0; i+len(parts) <= len(segs); i++ {
		ok := true
		for j, want := range parts {
			if strings.TrimSpace(segs[i+j]) != want {
				ok = false
				break
			}
		}
		if ok {
			return true
		}
	}
	return false
}
