package sandbox

import (
	"encoding/json"
	"regexp"
	"sort"
	"strings"
	"sync"

	"pieqi/internal/agent"
	"pieqi/internal/model"
)

// ResolutionState Resolver 两态：能可靠分类 / 不能可靠分类。
//
// 解析失败 ≠ 只读；Unclassified 默认人工审批（不得自动批准），只有 Forbidden 类才直接拒。
type ResolutionState string

const (
	Classified   ResolutionState = "classified"
	Unclassified ResolutionState = "unclassified"
)

// ResolverVersion 当前 canonical parser 版本（写入请求 ParserVersion；单一来源 model.SandboxParserVersion）。
const ResolverVersion = model.SandboxParserVersion

// PolicyVersion 当前策略/租约版本（单一来源 model.SandboxPolicyVersion）。
const PolicyVersion = model.SandboxPolicyVersion

// UnregisteredParserVersion 未注册 parser 时写入请求的版本标识。
const UnregisteredParserVersion = "unregistered"

// CanonicalOp 规范化操作取值（M1-2 起请求携带）。
const (
	OpShellExec  = "shell.exec"
	OpGitExec    = "git.exec"
	OpFSRead     = "fs.read"
	OpFSSearch   = "fs.search"
	OpFSWrite    = "fs.write"
	OpFSDelete   = "fs.delete"
	OpFSMove     = "fs.move"
	OpNetFetch   = "net.fetch"
	OpMCPCall    = "mcp.call"
	OpToolCall   = "tool.call"
	OpToolRead   = "tool.read"
	OpModeSwitch = "mode.switch"
)

// ParseResult 单个 parser 的输出。
type ParseResult struct {
	CanonicalOp string
	Resources   []string
	OK          bool
	Reason      string
}

// Parser 一个注册的工具解析器（工具 kind 强制注册制；未注册构造性 Unclassified）。
type Parser struct {
	Name    string
	Version string
	// Kinds 该 parser 覆盖的 ACP ToolKind（用于覆盖度自检）。
	Kinds []string
	Parse func(req agent.PermissionRequest, agentType string) ParseResult
}

// ResolvedRequest 一次分类的完整结果；请求结构对应 RawInput/CanonicalOp/Resources/ParserVersion。
type ResolvedRequest struct {
	State         ResolutionState
	RawInput      json.RawMessage
	CanonicalOp   string
	Resources     []string
	ParserVersion string
	Parser        string
	ToolKind      string
	Reason        string
}

type prefixParser struct {
	prefix string
	parser Parser
}

// Resolver Canonical Permission Resolver（注册制 + 两态输出）。
type Resolver struct {
	byName map[string]Parser
	prefix []prefixParser
	kinds  map[string]struct{}

	// mcpMu/mcpReadonly 显式声明的只读 MCP 工具白名单（mcp__server__tool）。
	// 默认空（M2-10：MCP 工具不进只读白名单，未知工具默认 L2 人工）。
	mcpMu       sync.RWMutex
	mcpReadonly map[string]struct{}
}

var (
	defaultResolverOnce sync.Once
	defaultResolver     *Resolver
)

// DefaultResolver 返回进程级默认 Resolver（注册表只读；注册在构造时完成）。
func DefaultResolver() *Resolver {
	defaultResolverOnce.Do(func() {
		defaultResolver = NewResolver()
	})
	return defaultResolver
}

// NewResolver 构造带全部内置 parser 的 Resolver。
func NewResolver() *Resolver {
	r := &Resolver{
		byName:      make(map[string]Parser),
		kinds:       make(map[string]struct{}),
		mcpReadonly: make(map[string]struct{}),
	}
	shell := Parser{Name: "shell", Version: ResolverVersion, Kinds: []string{"execute"}, Parse: parseShell}
	git := Parser{Name: "git", Version: ResolverVersion, Kinds: []string{"execute"}, Parse: parseGit}
	file := Parser{
		Name: "file", Version: ResolverVersion,
		Kinds: []string{"read", "search", "fetch", "think", "edit", "move", "delete"},
		Parse: parseFile,
	}
	mcp := Parser{Name: "mcp", Version: ResolverVersion, Kinds: []string{"other"}, Parse: parseMCP}
	noncmd := Parser{Name: "noncommand", Version: ResolverVersion, Kinds: []string{"other", "read"}, Parse: parseNonCommand}
	sw := Parser{Name: "switch", Version: ResolverVersion, Kinds: []string{"switch_mode"}, Parse: parseSwitch}

	for _, n := range []string{
		"bash", "bash.exe", "sh", "zsh", "shell", "shell_command", "terminal", "command",
		"pwsh", "powershell", "powershell.exe", "cmd", "cmd.exe", "execute",
	} {
		r.Register(n, shell)
	}
	for _, n := range []string{"git", "git.exe"} {
		r.Register(n, git)
	}
	for _, n := range []string{
		"read", "read_file", "ls", "list_dir", "write", "write_file", "edit", "multiedit", "multi_edit",
		"notebookedit", "notebook_edit", "delete", "move", "rename",
		"grep", "glob", "search", "fetch", "webfetch", "web_fetch", "websearch", "web_search",
		"task", "agent",
	} {
		r.Register(n, file)
	}
	for _, n := range []string{
		"mcp", "callmcptool", "call_mcp_tool", "calldynamictool", "call_dynamic_tool",
	} {
		r.Register(n, mcp)
	}
	for _, n := range []string{
		"lsp", "lsp_grep", "lsp_hover", "lsp_definition", "lsp_references", "lsp_symbols",
		"lsp_diagnostics", "lsp_workspace_symbols", "lsp_rename",
		"definition", "declaration", "references", "hover", "symbols",
		"workspace_symbols", "diagnostics", "document_symbols",
		"job_output", "job_list", "job_status", "job_wait", "job_kill",
		"todo_write", "write_todos", "todowrite",
		"get_goal", "create_goal", "update_goal", "list_skills", "skill",
	} {
		r.Register(n, noncmd)
	}
	for _, n := range []string{"switch_mode", "exitplanmode", "enterplanmode"} {
		r.Register(n, sw)
	}
	r.prefix = []prefixParser{
		{prefix: "mcp__", parser: mcp},
		{prefix: "memory_", parser: mcp},
	}
	return r
}

// Register 注册一个工具名 → parser（工具 kind 强制注册制；未注册构造性 Unclassified）。
func (r *Resolver) Register(toolName string, p Parser) {
	name := strings.ToLower(strings.TrimSpace(toolName))
	if name == "" || p.Parse == nil {
		return
	}
	if p.Version == "" {
		p.Version = ResolverVersion
	}
	r.byName[name] = p
	for _, k := range p.Kinds {
		r.kinds[strings.ToLower(strings.TrimSpace(k))] = struct{}{}
	}
}

// RegisteredKinds 返回已被 parser 覆盖的 ToolKind 集合（测试用于确保所有工具 kind 有 parser）。
func (r *Resolver) RegisteredKinds() map[string]bool {
	out := make(map[string]bool, len(r.kinds))
	for k := range r.kinds {
		out[k] = true
	}
	return out
}

// Lookup 按工具名查找 parser（导出供测试/扩展检查）。
func (r *Resolver) Lookup(toolName string) (Parser, bool) {
	name := strings.ToLower(strings.TrimSpace(toolName))
	if name == "" {
		return Parser{}, false
	}
	if p, ok := r.byName[name]; ok {
		return p, true
	}
	if head := headWordLower(name); head != "" {
		if p, ok := r.byName[head]; ok {
			return p, true
		}
	}
	for _, pp := range r.prefix {
		if strings.HasPrefix(name, pp.prefix) {
			return pp.parser, true
		}
	}
	if strings.Contains(name, "__") {
		parts := strings.Split(name, "__")
		if last := strings.TrimSpace(parts[len(parts)-1]); last != "" {
			if p, ok := r.byName[last]; ok {
				return p, true
			}
		}
	}
	return Parser{}, false
}

// normalizeMCPReadonlyKey 规范化显式只读 MCP 工具声明（必须含 server+tool，不接受裸工具名）。
func normalizeMCPReadonlyKey(raw string) (string, bool) {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return "", false
	}
	if id := agent.ParseToolIdentity(s); id.IsMCP {
		return agent.MCPToolKey(id.Server, id.Tool), true
	}
	for _, sep := range []string{"__", ":", "/"} {
		if i := strings.Index(s, sep); i > 0 && i+len(sep) < len(s) {
			server := strings.TrimSpace(s[:i])
			tool := strings.TrimSpace(s[i+len(sep):])
			if server == "" || tool == "" {
				continue
			}
			if id := agent.ParseToolIdentity(agent.MCPToolKey(server, tool)); id.IsMCP {
				return agent.MCPToolKey(id.Server, id.Tool), true
			}
		}
	}
	return "", false
}

// SetMCPReadonlyToolAllowlist 显式设置沙箱只读 MCP 工具白名单（默认空；清空即关闭）。
// 条目必须显式含 server+tool（mcp__server__tool / server__tool / server:tool）；
// 裸工具名（如 memory_recall）不会被当成只读声明。
func (r *Resolver) SetMCPReadonlyToolAllowlist(tools []string) {
	if r == nil {
		return
	}
	next := make(map[string]struct{}, len(tools))
	for _, raw := range tools {
		if key, ok := normalizeMCPReadonlyKey(raw); ok {
			next[key] = struct{}{}
		}
	}
	r.mcpMu.Lock()
	r.mcpReadonly = next
	r.mcpMu.Unlock()
}

// MCPReadonlyToolAllowlist 返回规范化后的只读 MCP 工具白名单（排序后供声明/诊断）。
func (r *Resolver) MCPReadonlyToolAllowlist() []string {
	if r == nil {
		return []string{}
	}
	r.mcpMu.RLock()
	defer r.mcpMu.RUnlock()
	out := make([]string, 0, len(r.mcpReadonly))
	for k := range r.mcpReadonly {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func (r *Resolver) mcpToolReadonly(req agent.PermissionRequest) bool {
	if r == nil {
		return false
	}
	r.mcpMu.RLock()
	defer r.mcpMu.RUnlock()
	if len(r.mcpReadonly) == 0 {
		return false
	}
	id, ok := agent.ResolveMCPToolIdentity(req.ToolTitle, req.RawInput)
	if !ok || !id.IsMCP || id.Server == "" || id.Tool == "" {
		return false
	}
	_, allowed := r.mcpReadonly[agent.MCPToolKey(id.Server, id.Tool)]
	return allowed
}

// Resolve 对请求做 canonical 分类。先复用既有 applyToolKindFix / DowngradeReadonlyPermission 语义，
// 再按工具名找注册 parser；未注册或解析失败返回 Unclassified（并收紧可免审 kind）。
func (r *Resolver) Resolve(req agent.PermissionRequest, agentType string) ResolvedRequest {
	fixed := agent.ApplyToolKindFix(req, agentType)
	fixed = agent.DowngradeReadonlyPermission(fixed)
	res := ResolvedRequest{
		RawInput: append(json.RawMessage(nil), req.RawInput...),
		ToolKind: fixed.ToolKind,
	}
	p, ok := r.lookupRequest(fixed, agentType)
	if !ok {
		res.State = Unclassified
		res.ParserVersion = UnregisteredParserVersion
		res.Reason = "no registered parser"
		res.ToolKind = guardUnclassifiedKind(res.ToolKind)
		return res
	}
	res.Parser = p.Name
	res.ParserVersion = p.Version
	out := p.Parse(fixed, agentType)
	if !out.OK {
		res.State = Unclassified
		res.Reason = out.Reason
		if res.Reason == "" {
			res.Reason = "parser could not classify request"
		}
		res.ToolKind = guardUnclassifiedKind(res.ToolKind)
		return res
	}
	res.State = Classified
	res.CanonicalOp = out.CanonicalOp
	res.Resources = append([]string(nil), out.Resources...)
	if p.Name == "mcp" {
		// M2-10：MCP 工具默认非只读（other/L2 人工）；只有显式声明在白名单里的才赋予 read。
		if r.mcpToolReadonly(fixed) {
			res.ToolKind = "read"
		} else {
			res.ToolKind = "other"
		}
	}
	return res
}

func (r *Resolver) lookupRequest(req agent.PermissionRequest, agentType string) (Parser, bool) {
	// 工具 kind=execute 且 RawInput 带合法命令文本时走 shell parser（qoder/dsh 的
	// title 可能只是命令首词或工具名；壳类工具一律以命令原文分类，不按名字判只读）。
	if strings.EqualFold(strings.TrimSpace(req.ToolKind), "execute") && rawHasCommand(req.RawInput) {
		if p, ok := r.byName["bash"]; ok {
			return p, true
		}
	}
	title := strings.TrimSpace(req.ToolTitle)
	if p, ok := r.Lookup(title); ok {
		return p, true
	}
	if strings.EqualFold(strings.TrimSpace(req.ToolKind), "switch_mode") {
		if p, ok := r.byName["switch_mode"]; ok {
			return p, true
		}
	}
	// qoder 的 shell 工具可能把命令首词/命令文本放进 title；kind=execute 且 raw 带 command 时走 shell。
	if agent.NormalizeAgentType(agentType) == "qoder" && strings.EqualFold(req.ToolKind, "execute") && rawHasCommand(req.RawInput) {
		return r.byName["bash"], true
	}
	// 无 title 但明确是 execute 且 raw 带 command（dsh 兜底回填前的形态）走 shell。
	if title == "" && (req.ToolKind == "execute" || req.ToolKind == "") && rawHasCommand(req.RawInput) {
		return r.byName["bash"], true
	}
	return Parser{}, false
}

// Apply 把分类结果写回请求结构（RawInput/CanonicalOp/Resources/ParserVersion/Unclassified）。
func (r *Resolver) Apply(req agent.PermissionRequest, agentType string) agent.PermissionRequest {
	res := r.Resolve(req, agentType)
	out := req
	out.ToolKind = res.ToolKind
	out.RawInput = res.RawInput
	out.CanonicalOp = res.CanonicalOp
	out.Resources = append([]string(nil), res.Resources...)
	out.ParserVersion = res.ParserVersion
	out.Unclassified = res.State != Classified
	return out
}

// Reparse 扩权/重试路径：一律丢弃 agent 回报的旧分类字段，从 RawInput 重新规范化。
func (r *Resolver) Reparse(req agent.PermissionRequest, agentType string) ResolvedRequest {
	req.CanonicalOp = ""
	req.Resources = nil
	req.ParserVersion = ""
	req.Unclassified = false
	return r.Resolve(req, agentType)
}

// ReparseOnStderr stderr 仅作为「触发重新解析」的信号；其文本不参与分类，也不信任其中路径。
func (r *Resolver) ReparseOnStderr(req agent.PermissionRequest, agentType, stderr string) ResolvedRequest {
	_ = stderr
	return r.Reparse(req, agentType)
}

func guardUnclassifiedKind(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "read", "search", "fetch", "think", "edit", "move":
		return "other"
	default:
		return kind
	}
}

func headWordLower(name string) string {
	name = strings.TrimSpace(name)
	if i := strings.IndexAny(name, " \t\r\n"); i >= 0 {
		name = name[:i]
	}
	return strings.ToLower(name)
}

func rawHasCommand(raw []byte) bool {
	_, ok := extractCommand(raw)
	return ok
}

func extractCommand(raw []byte) (string, bool) {
	m, ok := rawObject(raw)
	if !ok {
		return "", false
	}
	for _, k := range []string{"command", "cmd", "code", "script", "input", "shell"} {
		if s, ok := m[k].(string); ok && strings.TrimSpace(s) != "" {
			return s, true
		}
	}
	return "", false
}

var urlRe = regexp.MustCompile(`https?://[^\s"<>]+`)

func parseShell(req agent.PermissionRequest, _ string) ParseResult {
	cmd, ok := extractCommand(req.RawInput)
	if !ok {
		return ParseResult{OK: false, Reason: "shell raw input missing/invalid command"}
	}
	resources := []string{cmd}
	resources = append(resources, urlRe.FindAllString(cmd, -1)...)
	return ParseResult{CanonicalOp: OpShellExec, Resources: resources, OK: true}
}

func parseGit(req agent.PermissionRequest, _ string) ParseResult {
	if len(req.RawInput) > 0 {
		if _, ok := rawObject(req.RawInput); !ok {
			return ParseResult{OK: false, Reason: "git raw input invalid JSON"}
		}
	}
	cmd, ok := extractCommand(req.RawInput)
	if !ok {
		t := strings.TrimSpace(req.ToolTitle)
		if strings.HasPrefix(strings.ToLower(t), "git ") {
			cmd, ok = t, true
		}
	}
	if !ok {
		return ParseResult{OK: false, Reason: "git raw input missing command"}
	}
	return ParseResult{CanonicalOp: OpGitExec, Resources: []string{cmd}, OK: true}
}

var (
	filePathKeys  = []string{"file_path", "path", "paths", "filename", "notebook_path", "target_file", "destination", "old_path", "new_path", "source", "dir", "directory", "root"}
	searchKeys    = []string{"pattern", "query", "path", "file_path", "paths", "glob", "include", "url", "uri"}
	fetchKeys     = []string{"url", "uri", "query"}
	searchToolSet = map[string]struct{}{"grep": {}, "glob": {}, "search": {}}
	fetchToolSet  = map[string]struct{}{"fetch": {}, "webfetch": {}, "web_fetch": {}, "websearch": {}, "web_search": {}}
	thinkToolSet  = map[string]struct{}{"task": {}, "agent": {}}
	writeToolSet  = map[string]struct{}{"write": {}, "write_file": {}, "edit": {}, "multiedit": {}, "multi_edit": {}, "notebookedit": {}, "notebook_edit": {}}
	deleteToolSet = map[string]struct{}{"delete": {}}
	moveToolSet   = map[string]struct{}{"move": {}, "rename": {}}
)

func fileBaseToolFn(tool string) string {
	t := strings.ToLower(strings.TrimSpace(tool))
	if i := strings.IndexAny(t, " \t\r\n"); i >= 0 {
		t = t[:i]
	}
	return t
}

func parseFile(req agent.PermissionRequest, _ string) ParseResult {
	tool := fileBaseToolFn(req.ToolTitle)
	kind := strings.ToLower(strings.TrimSpace(req.ToolKind))
	if len(req.RawInput) == 0 {
		// 既有免审行为依赖：Edit/Write 等无入参时按 kind 分类（不因缺路径被误伤），
		// 但不把任何解析失败降级为只读。
		return ParseResult{CanonicalOp: fileOp(tool, kind), OK: true}
	}
	m, ok := rawObject(req.RawInput)
	if !ok {
		return ParseResult{OK: false, Reason: "file raw input invalid JSON"}
	}
	if _, isFetch := fetchToolSet[tool]; isFetch || kind == "fetch" {
		vals, found, bad := extractStrings(m, fetchKeys)
		if bad || !found || len(vals) == 0 {
			return ParseResult{OK: false, Reason: "fetch raw input missing/invalid url"}
		}
		return ParseResult{CanonicalOp: OpNetFetch, Resources: vals, OK: true}
	}
	if _, isSearch := searchToolSet[tool]; isSearch || kind == "search" {
		vals, found, bad := extractStrings(m, searchKeys)
		if bad || !found || len(vals) == 0 {
			return ParseResult{OK: false, Reason: "search raw input missing recognized fields"}
		}
		return ParseResult{CanonicalOp: OpFSSearch, Resources: vals, OK: true}
	}
	if _, isThink := thinkToolSet[tool]; isThink || kind == "think" {
		return ParseResult{CanonicalOp: OpToolCall, OK: true}
	}
	vals, found, bad := extractStrings(m, filePathKeys)
	if bad || !found || len(vals) == 0 {
		return ParseResult{OK: false, Reason: "file raw input missing/unknown path"}
	}
	return ParseResult{CanonicalOp: fileOp(tool, kind), Resources: vals, OK: true}
}

func extractStrings(m map[string]any, keys []string) ([]string, bool, bool) {
	var out []string
	found := false
	for _, k := range keys {
		v, ok := m[k]
		if !ok {
			continue
		}
		found = true
		switch vv := v.(type) {
		case string:
			if s := strings.TrimSpace(vv); s != "" {
				out = append(out, s)
			}
		case []any:
			for _, e := range vv {
				s, ok := e.(string)
				if !ok {
					return nil, found, true
				}
				if s = strings.TrimSpace(s); s != "" {
					out = append(out, s)
				}
			}
		default:
			return nil, found, true
		}
	}
	return out, found, false
}

func fileOp(tool, kind string) string {
	switch kind {
	case "edit":
		return OpFSWrite
	case "delete":
		return OpFSDelete
	case "move":
		return OpFSMove
	case "search":
		return OpFSSearch
	case "fetch":
		return OpNetFetch
	case "think":
		return OpToolCall
	case "read":
		return OpFSRead
	}
	if _, ok := writeToolSet[tool]; ok {
		return OpFSWrite
	}
	if _, ok := deleteToolSet[tool]; ok {
		return OpFSDelete
	}
	if _, ok := moveToolSet[tool]; ok {
		return OpFSMove
	}
	if _, ok := searchToolSet[tool]; ok {
		return OpFSSearch
	}
	if _, ok := fetchToolSet[tool]; ok {
		return OpNetFetch
	}
	return OpFSRead
}

func parseNonCommand(req agent.PermissionRequest, _ string) ParseResult {
	if len(req.RawInput) > 0 {
		if _, ok := rawObject(req.RawInput); !ok {
			return ParseResult{OK: false, Reason: "non-command raw input invalid JSON"}
		}
	}
	var resources []string
	if t := strings.TrimSpace(req.ToolTitle); t != "" {
		resources = []string{t}
	}
	if _, ok := agent.NonCommandToolKind(req.ToolTitle, req.RawInput); ok {
		return ParseResult{CanonicalOp: OpToolRead, Resources: resources, OK: true}
	}
	return ParseResult{CanonicalOp: OpToolCall, Resources: resources, OK: true}
}

func parseMCP(req agent.PermissionRequest, _ string) ParseResult {
	if len(req.RawInput) > 0 {
		if _, ok := rawObject(req.RawInput); !ok {
			return ParseResult{OK: false, Reason: "mcp raw input invalid JSON"}
		}
	}
	// M2-10：保留 server/tool 身份（不再只取末段工具名），并附目标路径供审批卡/策略使用。
	var resources []string
	seen := map[string]struct{}{}
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s == "" {
			return
		}
		if _, dup := seen[s]; dup {
			return
		}
		seen[s] = struct{}{}
		resources = append(resources, s)
	}
	name := strings.TrimSpace(req.ToolTitle)
	if name != "" {
		add(name)
	}
	if id, ok := agent.ResolveMCPToolIdentity(req.ToolTitle, req.RawInput); ok {
		add(id.Raw)
		add(id.Server)
		add(id.Tool)
	} else {
		id := agent.ParseToolIdentity(req.ToolTitle)
		add(id.Server)
		add(id.Tool)
	}
	if name == "" {
		if r := agent.ToolRecipeFromRawInput(req.RawInput); r != "" {
			add(r)
		}
	}
	if target := agent.MCPToolTargetFromRawInput(req.RawInput); target != "" {
		add(target)
	}
	return ParseResult{CanonicalOp: OpMCPCall, Resources: resources, OK: true}
}

func parseSwitch(_ agent.PermissionRequest, _ string) ParseResult {
	return ParseResult{CanonicalOp: OpModeSwitch, OK: true}
}
