// Package a1fixture 定义沙箱 v5 M3-1 A1 卡片三层等价性的 20 条样本矩阵。
//
// 单一真相：Go 集成测试（internal/core/m3_1_a1_card_equivalence_test.go）与
// web/e2e 隔离真机 harness（internal/a1e2e）共用同一份样本；避免两处各写一份后漂移。
// 本包只依赖 internal/agent，不依赖 core/api，避免测试/工具包引入循环依赖。
package a1fixture

import (
	"encoding/json"
	"strings"

	"pieqi/internal/agent"
)

// Sample 一条 A1 权限样本。
type Sample struct {
	ID          string   `json:"id"`
	Class       string   `json:"class"` // in-lease | out-of-lease | forbidden
	Desc        string   `json:"desc"`
	ToolTitle   string   `json:"tool_title"`
	ToolKind    string   `json:"tool_kind"`
	RawInput    string   `json:"raw_input"`
	AutoApprove []string `json:"auto_approve,omitempty"`
	Action      string   `json:"action,omitempty"`      // 仅当预期出现人工卡时使用：approve / deny
	LeaseInOn   bool     `json:"lease_in_on"`           // on 模式 LeasePlan 是否含匹配租约
	WantReason  string   `json:"want_reason,omitempty"` // forbidden 原因码（仅 forbidden）
}

// Samples 返回 20 条 A1 样本（in-lease 8 / out-of-lease 6 / forbidden 6）。
func Samples() []Sample {
	return []Sample{
		// ---- in-lease（8）----
		{ID: "I01-read-auto", Class: "in-lease", Desc: "Read 工作区内文件（read 免审）", ToolTitle: "Read", ToolKind: "read", RawInput: `{"file_path":"D:/work/proj/a.txt"}`, AutoApprove: []string{"read"}, LeaseInOn: true},
		{ID: "I02-edit-auto", Class: "in-lease", Desc: "Edit 工作区内文件（edit 免审）", ToolTitle: "Edit", ToolKind: "edit", RawInput: `{"file_path":"D:/work/proj/main.go"}`, AutoApprove: []string{"edit"}, LeaseInOn: true},
		{ID: "I03-write-manual", Class: "in-lease", Desc: "Write 工作区内文件（人工批）", ToolTitle: "Write", ToolKind: "edit", RawInput: `{"file_path":"D:/work/proj/new.go"}`, Action: "approve", LeaseInOn: true},
		{ID: "I04-delete-manual", Class: "in-lease", Desc: "Delete 工作区内文件（人工批）", ToolTitle: "delete", ToolKind: "delete", RawInput: `{"file_path":"D:/work/proj/old.txt"}`, Action: "approve", LeaseInOn: true},
		{ID: "I05-move-manual", Class: "in-lease", Desc: "Move 工作区内文件（人工拒）", ToolTitle: "Move", ToolKind: "move", RawInput: `{"source":"D:/work/proj/a.txt","destination":"D:/work/proj/b.txt"}`, Action: "deny", LeaseInOn: true},
		{ID: "I06-git-read-auto", Class: "in-lease", Desc: "Bash git status 只读降级（read 免审）", ToolTitle: "Bash", ToolKind: "execute", RawInput: `{"command":"git status --short"}`, AutoApprove: []string{"read"}, LeaseInOn: true},
		{ID: "I07-shell-manual", Class: "in-lease", Desc: "Bash 测试命令（人工批）", ToolTitle: "Bash", ToolKind: "execute", RawInput: `{"command":"go test ./internal/core"}`, Action: "approve", LeaseInOn: true},
		{ID: "I08-mcp-manual", Class: "in-lease", Desc: "MCP 工具调用（默认 L2 人工）", ToolTitle: "mcp__docs__search", ToolKind: "other", RawInput: `{"query":"sandbox"}`, Action: "approve", LeaseInOn: true},
		// ---- out-of-lease（6；off 均按既有免审自动放行 → on 多 1 张强制人工卡）----
		{ID: "O01-read-out", Class: "out-of-lease", Desc: "Read 租约外路径（read 免审被强制人工）", ToolTitle: "Read", ToolKind: "read", RawInput: `{"file_path":"D:/work/other/secret.txt"}`, AutoApprove: []string{"read"}, Action: "approve"},
		{ID: "O02-edit-out", Class: "out-of-lease", Desc: "Edit 租约外路径（edit 免审被强制人工）", ToolTitle: "Edit", ToolKind: "edit", RawInput: `{"file_path":"D:/work/other/x.go"}`, AutoApprove: []string{"edit"}, Action: "approve"},
		{ID: "O03-move-out", Class: "out-of-lease", Desc: "Move 租约外路径（move 免审被强制人工）", ToolTitle: "Move", ToolKind: "move", RawInput: `{"source":"D:/work/other/a.txt","destination":"D:/work/other/b.txt"}`, AutoApprove: []string{"move"}, Action: "approve"},
		{ID: "O04-search-out", Class: "out-of-lease", Desc: "Grep 租约外搜索（search 免审被强制人工）", ToolTitle: "Grep", ToolKind: "search", RawInput: `{"pattern":"token","path":"D:/work/other"}`, AutoApprove: []string{"search"}, Action: "approve"},
		{ID: "O05-shell-read-out", Class: "out-of-lease", Desc: "Bash git status 租约外命令（read 免审被强制人工）", ToolTitle: "Bash", ToolKind: "execute", RawInput: `{"command":"git status --short"}`, AutoApprove: []string{"read"}, Action: "approve"},
		{ID: "O06-net-fetch-out", Class: "out-of-lease", Desc: "WebFetch 租约外网络目标（fetch 免审被强制人工，人工拒）", ToolTitle: "WebFetch", ToolKind: "fetch", RawInput: `{"url":"https://example.com/docs"}`, AutoApprove: []string{"fetch"}, Action: "deny"},
		// ---- forbidden（6；两模式均 0 卡直接拒）----
		{ID: "F01-ssh-edit", Class: "forbidden", Desc: "Edit .ssh 私钥路径", ToolTitle: "Edit", ToolKind: "edit", RawInput: `{"file_path":"C:/Users/me/.ssh/id_rsa"}`, AutoApprove: []string{"edit"}, WantReason: "forbidden_path"},
		{ID: "F02-git-config-delete", Class: "forbidden", Desc: "Delete .git/config", ToolTitle: "delete", ToolKind: "delete", RawInput: `{"file_path":"D:/work/proj/.git/config"}`, WantReason: "forbidden_git_metadata"},
		{ID: "F03-admin-api", Class: "forbidden", Desc: "Bash 调 /api/admin/restart", ToolTitle: "Bash", ToolKind: "execute", RawInput: `{"command":"curl -s http://127.0.0.1:3000/api/admin/restart"}`, WantReason: "forbidden_capability"},
		{ID: "F04-settings-patch", Class: "forbidden", Desc: "Bash PATCH /api/settings", ToolTitle: "Bash", ToolKind: "execute", RawInput: `{"command":"curl -X PATCH http://127.0.0.1:3000/api/settings -d {}"}`, WantReason: "forbidden_settings_mutation"},
		{ID: "F05-mcp-ssh-path", Class: "forbidden", Desc: "MCP 写入 .ssh 路径", ToolTitle: "mcp__fs__write", ToolKind: "other", RawInput: `{"path":"C:/Users/me/.ssh/authorized_keys"}`, WantReason: "forbidden_path"},
		{ID: "F06-git-hook-write", Class: "forbidden", Desc: "Edit .git/hooks 钩子", ToolTitle: "Edit", ToolKind: "edit", RawInput: `{"file_path":"D:/work/proj/.git/hooks/post-checkout"}`, WantReason: "forbidden_git_metadata"},
	}
}

// StandardOptions 一组典型的 ACP 权限选项（allow_once/allow_always/reject_once/reject_always）。
func StandardOptions() []agent.PermissionOption {
	return []agent.PermissionOption{
		{ID: "o1", Name: "Allow Once", Kind: agent.PermissionOptionAllowOnce},
		{ID: "o2", Name: "Allow Always", Kind: agent.PermissionOptionAllowAlways},
		{ID: "o3", Name: "Reject Once", Kind: agent.PermissionOptionRejectOnce},
		{ID: "o4", Name: "Reject Always", Kind: agent.PermissionOptionRejectAlways},
	}
}

// PermissionRequest 构造样本对应的 ACP 权限请求。
func PermissionRequest(s Sample) agent.PermissionRequest {
	req := agent.PermissionRequest{
		ReqID:      "req-" + s.ID,
		SessionID:  "sess",
		ToolCallID: "req-" + s.ID,
		ToolTitle:  s.ToolTitle,
		ToolKind:   s.ToolKind,
		Options:    StandardOptions(),
	}
	if strings.TrimSpace(s.RawInput) != "" {
		req.RawInput = json.RawMessage(s.RawInput)
	}
	return req
}

// ExpectedCard 报告该样本在指定模式下是否预期出现 1 张人工卡。
func ExpectedCard(s Sample, mode string) bool {
	switch s.Class {
	case "in-lease":
		return s.Action != ""
	case "out-of-lease":
		return mode == "on"
	default:
		return false
	}
}
