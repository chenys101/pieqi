// Package sandbox 提供沙箱 v5 的权限判定骨架（M1）。
//
// 权限链：Classify → ForbiddenPolicy（两模式恒执行）→（沙箱? LeaseCheck）→ autoApprove → 卡片。
// 非沙箱实现恒返回 InLease：编排层对有无沙箱无感知是构造性的，不靠调用方约定。
// Forbidden 类能力级资源两种模式都直接拒、不产生卡；非沙箱模式不宣称抵御同用户 agent 直接调用。
package sandbox

import (
	"encoding/json"
	"path/filepath"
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
	// hostPortRe 识别 URL 里的 host:port（如 127.0.0.1:3000/api/...）；用于把
	// 「真在调管理端点」与「只是读源码文件 internal/api/admin.go」区分开。
	hostPortRe = regexp.MustCompile(`(?i)[a-z0-9._\-]+:\d+/`)
)

// containsEndpointCapability 判断文本里是否真的出现了某个管理端点能力。
//
// 不能简单 strings.Contains：源码路径 internal/api/admin.go 也含 "/api/admin"，
// 2026-12-28 就因此把 `sed -n ... internal/api/admin.go` 这种纯读源码命令判成
// forbidden_capability 整票 failed。端点必须出现在 URL 语境里才算能力申请：
//   - 带 scheme（http://…/api/admin/…）或 host:port（127.0.0.1:3000/api/admin/…）；
//   - 或以该端点开头的绝对路径词（/api/admin/restart，如 curl 参数）；
//   - 且端点后是边界（/、?、#、引号、空白或结尾），不能是 .go 这种文件名后缀。
func containsEndpointCapability(text, cap string) bool {
	lower := strings.ToLower(text)
	idx := 0
	for {
		i := strings.Index(lower[idx:], cap)
		if i < 0 {
			return false
		}
		pos := idx + i
		end := pos + len(cap)
		okAfter := end >= len(lower) || isEndpointBoundary(lower[end]) || strings.HasSuffix(cap, "/")
		if okAfter {
			// 取包含该端点的词（空白/引号/括号切分），判断它是不是 URL 形态。
			start := pos
			for start > 0 && !isWordBoundary(lower[start-1]) {
				start--
			}
			wordEnd := end
			for wordEnd < len(lower) && !isWordBoundary(lower[wordEnd]) {
				wordEnd++
			}
			word := lower[start:wordEnd]
			urlLike := strings.Contains(word, "://") ||
				hostPortRe.MatchString(word) ||
				strings.HasPrefix(word, "/api/") || strings.HasPrefix(word, "/internal/")
			if urlLike {
				return true
			}
		}
		idx = pos + 1
	}
}

func isEndpointBoundary(b byte) bool {
	switch b {
	case '/', '?', '#', '"', '\'', '`', ' ', '\t', '\r', '\n', ')', ']', '}', ',', ';':
		return true
	}
	return false
}

func isWordBoundary(b byte) bool {
	switch b {
	case ' ', '\t', '\r', '\n', '"', '\'', '`', '(', ')', '{', '}', '[', ']', '<', '>', '|', ';', ',', '=':
		return true
	}
	return false
}

// isReadOnlyAdminRestartStatus 判断命令是否只是只读查询管理重启端点状态
// （GET /api/admin/restart 查 staged/available）：无副作用，允许；POST/带 body 仍禁。
func isReadOnlyAdminRestartStatus(text string) bool {
	lower := strings.ToLower(strings.ReplaceAll(text, "\\", "/"))
	if !strings.Contains(lower, "/api/admin/restart") {
		return false
	}
	if !strings.Contains(lower, "curl") && !strings.Contains(lower, "invoke-restmethod") &&
		!strings.Contains(lower, "invoke-webrequest") {
		return false
	}
	for _, m := range []string{
		"-x post", "-xpost", "--request post", "-d ", "--data", "-body",
		"-method post", "-method 'post'", `-method "post"`, "httpmethod post",
	} {
		if strings.Contains(lower, m) {
			return false
		}
	}
	stripped := strings.ReplaceAll(lower, "/api/admin/restart", "")
	for _, cap := range []string{
		"/api/admin", "/internal/hook", "/api/auth/bind", "/api/auth/unbind", "/api/larkreg/",
	} {
		if strings.Contains(stripped, cap) {
			return false
		}
	}
	return true
}

// reqIsReadOnlyInspect 判断请求是不是纯读/检索 shell 命令（只看 command/cmd 字段）。
func reqIsReadOnlyInspect(req agent.PermissionRequest) bool {
	if len(req.RawInput) == 0 {
		return false
	}
	m, ok := rawObject(req.RawInput)
	if !ok {
		return false
	}
	for _, k := range []string{"command", "cmd"} {
		if s, ok := m[k].(string); ok && strings.TrimSpace(s) != "" {
			return isReadOnlyInspectText(s)
		}
	}
	return false
}

// isReadOnlyInspectText 判断一段文本是不是「纯读/检索」shell 命令（每段都以只读命令开头）：
// grep/rg/cat/head/tail/find/ls/wc/stat/echo/printf/cd，或 git 只读子命令。
// 这类命令里出现管理端点字面串只是搜源码/文档，不是能力申请。
func isReadOnlyInspectText(text string) bool {
	s := strings.TrimSpace(text)
	if s == "" || strings.ContainsAny(s, "\r\n") {
		return false
	}
	// 去掉引号内内容再按分隔符切段：grep 'a\|b' 里的 | 不是管道。
	unq := regexp.MustCompile(`'[^']*'|"[^"]*"`).ReplaceAllString(s, "''")
	segs := regexp.MustCompile(`&&|\|\||[;|]`).Split(unq, -1)
	saw := false
	for _, seg := range segs {
		fields := strings.Fields(strings.TrimSpace(seg))
		if len(fields) == 0 {
			continue
		}
		// 跳过前置环境变量赋值（GOCACHE=... grep ...）。
		for len(fields) > 0 && strings.Contains(fields[0], "=") && !strings.HasPrefix(fields[0], "=") {
			fields = fields[1:]
		}
		if len(fields) == 0 {
			continue
		}
		cmd := strings.ToLower(filepath.Base(fields[0]))
		cmd = strings.TrimSuffix(cmd, ".exe")
		switch cmd {
		case "grep", "egrep", "fgrep", "rg", "cat", "head", "tail", "find", "ls", "wc", "stat", "echo", "printf", "cd", "true":
			saw = true
		case "git":
			if len(fields) < 2 {
				return false
			}
			switch strings.ToLower(fields[1]) {
			case "grep", "log", "show", "diff", "status", "branch", "rev-parse", "ls-files", "blame", "describe":
				saw = true
			default:
				return false
			}
		default:
			return false
		}
	}
	return saw
}

// Evaluate 返回 Forbidden/原因；不在禁止清单内返回 InLease（ForbiddenPolicy 不产生 OutOfLease）。
//
// 扫描分两层（2026-12-28）：
//   - direct：工具名/命令/URL/路径/资源 —— 真正的「能力申请」，全部禁词照旧拦截；
//   - content：Write/Edit 的文件正文 —— 写文档/脚本时正文里提到管理端点属于正常内容，
//     不能当能力申请拦截（曾把含管理重启端点的报告/验证脚本整票判 failed）。
//     正文只保留一条硬边界：改 config*.yaml/yml 时出现 spawn_overrides 仍禁（设置写入能力）。
func (ForbiddenPolicy) Evaluate(req agent.PermissionRequest) (Verdict, string) {
	direct, content := forbiddenTexts(req)
	writeish := forbiddenWriteish(req)
	inspect := reqIsReadOnlyInspect(req)
	for _, t := range direct {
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
		// 纯读/检索命令（grep/cat/git log…）里出现管理端点字面串是在搜源码/文档，
		// 不是调用能力：跳过端点能力判定（2026-12-28：grep 'api/admin/restart' 曾误杀 N3）。
		if inspect {
			continue
		}
		// 只读查询管理重启端点状态（GET restart 看 staged/available）无副作用，
		// 验收票需要它核对交接是否完成；带 POST/-d/-Method Post 等写语义仍按能力拦截。
		if isReadOnlyAdminRestartStatus(t) {
			continue
		}
		for _, cap := range []string{
			"/api/admin", "/internal/hook", "/api/auth/bind", "/api/auth/unbind", "/api/larkreg/",
		} {
			if containsEndpointCapability(lower, cap) {
				return Forbidden, "forbidden_capability"
			}
		}
		if strings.Contains(lower, "spawn_overrides") {
			return Forbidden, "forbidden_capability"
		}
		if containsEndpointCapability(lower, "/api/settings") && patchWordRe.MatchString(lower) {
			return Forbidden, "forbidden_settings_mutation"
		}
	}
	if len(content) > 0 && forbiddenEditsRuntimeConfig(req) {
		for _, t := range content {
			lower := strings.ToLower(strings.ReplaceAll(t, "\\", "/"))
			if strings.Contains(lower, "spawn_overrides") {
				return Forbidden, "forbidden_capability"
			}
		}
	}
	return InLease, ""
}

// forbiddenEditsRuntimeConfig 判断本次写操作是否落在运行时配置文件上
// （config*.yaml/yml 或 settings.json）：只有这类文件的正文里出现 spawn_overrides 才按
// 设置写入能力拦截；写 Go 源码/文档/脚本提到该词不拦。
func forbiddenEditsRuntimeConfig(req agent.PermissionRequest) bool {
	paths := forbiddenDirectTexts(req)
	for _, p := range paths {
		lower := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(p), "\\", "/"))
		base := lower
		if i := strings.LastIndex(base, "/"); i >= 0 {
			base = base[i+1:]
		}
		if strings.HasSuffix(base, "settings.json") {
			return true
		}
		if strings.HasPrefix(base, "config") && (strings.HasSuffix(base, ".yaml") || strings.HasSuffix(base, ".yml")) {
			return true
		}
	}
	return false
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

func forbiddenDirectTexts(req agent.PermissionRequest) []string {
	d, _ := forbiddenTexts(req)
	return d
}

// isFileContentTool 判断是否是「写文件正文」类工具（Write/Edit/MultiEdit/NotebookEdit）。
// 这类工具的 RawInput 正文（content/new_string/text…）是文档/代码内容，不是能力申请。
func isFileContentTool(req agent.PermissionRequest) bool {
	title := strings.ToLower(strings.TrimSpace(req.ToolTitle))
	for _, w := range []string{"write", "edit", "multiedit", "notebookedit", "apply_patch"} {
		if title == w || strings.HasPrefix(title, w+" ") {
			return true
		}
	}
	switch strings.ToLower(strings.TrimSpace(req.CanonicalOp)) {
	case "fs.write", "fs.edit", "fs.create":
		return true
	}
	return false
}

// forbiddenTexts 把请求拆成 direct（能力申请：工具名/命令/URL/路径/资源）与
// content（写文件类工具的正文）两组文本；非写文件工具 content 为空，全部并入 direct。
func forbiddenTexts(req agent.PermissionRequest) (direct, content []string) {
	seenDirect := make(map[string]struct{})
	addDirect := func(s string) {
		s = strings.TrimSpace(s)
		if s == "" {
			return
		}
		if _, ok := seenDirect[s]; ok {
			return
		}
		seenDirect[s] = struct{}{}
		direct = append(direct, s)
	}
	seenContent := make(map[string]struct{})
	addContent := func(s string) {
		s = strings.TrimSpace(s)
		if s == "" {
			return
		}
		if _, ok := seenContent[s]; ok {
			return
		}
		seenContent[s] = struct{}{}
		content = append(content, s)
	}
	addDirect(req.ToolTitle)
	addDirect(req.CanonicalOp)
	if isFileContentTool(req) {
		addContent(req.ContentText)
	} else {
		addDirect(req.ContentText)
	}
	for _, r := range req.Resources {
		addDirect(r)
	}
	if len(req.RawInput) > 0 {
		fileTool := isFileContentTool(req)
		if !fileTool {
			addDirect(string(req.RawInput))
		}
		if m, ok := rawObject(req.RawInput); ok {
			directKeys := []string{
				"command", "cmd", "url", "uri", "path", "file_path", "notebook_path", "filename",
				"target_file", "source", "destination", "old_path", "new_path",
				"toolName", "tool_name", "tool", "name", "method",
			}
			if !fileTool {
				directKeys = append(directKeys, "code", "script", "input", "shell")
			}
			for _, k := range directKeys {
				if s, ok := m[k].(string); ok {
					addDirect(s)
				}
			}
			for _, k := range []string{"paths", "args"} {
				if arr, ok := m[k].([]any); ok {
					for _, e := range arr {
						if s, ok := e.(string); ok {
							addDirect(s)
						}
					}
				}
			}
			if fileTool {
				for _, k := range []string{
					"content", "contents", "file_text", "text",
					"new_string", "old_string", "new_str", "old_str",
					"new_text", "old_text", "replace", "insert_text",
					"code", "script", "input",
				} {
					if s, ok := m[k].(string); ok {
						addContent(s)
					}
				}
			}
		}
	}
	return direct, content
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

// SandboxBrowserE2EReason 沙箱侧浏览器 e2e 禁启的 policy_deny 原因码。
const SandboxBrowserE2EReason = "sandbox_browser_e2e_forbidden"

// sandboxBrowserE2ECmdRe 识别沙箱任务里会启动宿主系统 Chrome 的浏览器 e2e 命令。
// 沙箱身份（srt-sandbox）用受限令牌起 Chrome 时，Chrome 内部子进程会尝试交互式
// LogonUser(srt-sandbox) 且拿不到明文密码 → 4625 失败登录；10 次/10min 就会锁死
// 沙箱账户，连带 doctor 探针 0x80070775、整批沙箱任务 fail-closed。
// 真机 Chrome e2e 必须在宿主侧隔离实例执行（不在此受限身份下），沙箱侧一律拒绝。
// chrome.exe 仅匹配「作为命令执行」的位置，避免误伤 ls/where chrome.exe 等只读检索。
var sandboxBrowserE2ECmdRe = regexp.MustCompile(`(?i)(?:node\s+[^\s]*e2e/[^\s]*\.mjs|playwright\s+test|npm\s+run\s+test:e2e|channel\s*:\s*['"]chrome['"]|(?:^|[;&|]\s*|(?:start|exec|call)\s+)"?(?:[a-z]:[\\/][^"\r\n]*?[\\/])?chrome\.exe)`)

// SandboxBrowserE2EForbidden 判断一条请求是否为「在沙箱里启动浏览器 e2e」。
//
// 只针对命令执行文本；写文件正文、纯读检索命令（grep/cat/ls/where 等）不拦，
// 避免误伤 agent 阅读/编写 e2e 脚本源码。宿主侧非沙箱任务不走此判定。
//
// 唯一授权入口（2026-12-30）：`node .../e2e/run-sandbox.mjs` —— 该启动器强制
// executablePath 指向设置页配置的钉版 headless shell 并按仓库 manifest 校验
// SHA-256、拒绝 chrome channel。按命令分段（&&/||/;/|）判定：授权段放行，
// 其余段照旧拦截 —— `node web/e2e/run-sandbox.mjs && chrome.exe ...` 仍拒。
// 残余边界：文本策略挡不住蓄意改写 worktree 内启动器源码的绕过（需写根权限），
// 由锁定韧性层（sandbox_account_locked 退避）兜底 blast radius。
func SandboxBrowserE2EForbidden(req agent.PermissionRequest) bool {
	if isFileContentTool(req) || reqIsReadOnlyInspect(req) {
		return false
	}
	direct, _ := forbiddenTexts(req)
	for _, t := range direct {
		// RawInput 整段 JSON 不重复扫：可执行字段（command/cmd/args…）已被
		// forbiddenTexts 拆出；整段扫会把 JSON 转义反斜杠归一成双斜杠，误伤豁免判定。
		if _, ok := rawObject([]byte(t)); ok {
			continue
		}
		norm := strings.ReplaceAll(strings.ToLower(t), "\\", "/")
		for _, seg := range sandboxE2ESegmentRe.Split(norm, -1) {
			seg = strings.TrimSpace(seg)
			if seg == "" {
				continue
			}
			// 剥离授权入口调用本身，再对残余判禁：复合命令里的非授权段照旧拦截。
			rest := sanctionedSandboxE2EStripRe.ReplaceAllString(seg, "")
			if sandboxBrowserE2ECmdRe.MatchString(rest) {
				return true
			}
		}
	}
	return false
}

// sandboxE2ESegmentRe 命令分段（与 isReadOnlyInspectText 同一套分隔符）。
var sandboxE2ESegmentRe = regexp.MustCompile(`&&|\|\||[;|]`)

// sanctionedSandboxE2EStripRe 授权入口调用：node[d] .../e2e/run-sandbox.mjs（可带引号）。
// 脚本 token 必须以 e2e/run-sandbox.mjs 结尾且后接边界（空白/引号/结尾），
// run-sandbox.mjs.bak 不享受豁免。剥离后残余仍含禁启模式（如复合命令里的
// chrome.exe / channel:'chrome'）照旧拦截。
var sanctionedSandboxE2EStripRe = regexp.MustCompile(`(?i)node(?:\.exe)?\s+(?:"[^"]*e2e/run-sandbox\.mjs"|'[^']*e2e/run-sandbox\.mjs'|[^\s]*e2e/run-sandbox\.mjs)(?:[\s"]|$)`)
