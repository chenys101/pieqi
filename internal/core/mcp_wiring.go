package core

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"sort"
	"strings"
	"time"

	"pieqi/internal/agent"
	"pieqi/internal/model"
	"pieqi/internal/sandbox"

	"go.uber.org/zap"
)

// MCP 进程身份透传环境变量（sta 等 MCP server 按 OwnerIdentity 查个人数据）。
const (
	MCPEnvOwnerIdentity  = "PIEQI_OWNER_IDENTITY"
	MCPEnvOriginIdentity = "PIEQI_ORIGIN_IDENTITY"
	MCPEnvOriginChannel  = "PIEQI_ORIGIN_CHANNEL"
	MCPEnvOwnerKey       = "PIEQI_OWNER_KEY"
	MCPEnvBotID          = "PIEQI_BOT_ID"
)

// MCPTaskPlan 一个任务实际生效的 MCP 策略快照（生产注入 + 任务级只读白名单 + 沙箱过滤）。
type MCPTaskPlan struct {
	BotID             string
	BoundServers      []model.MCPServer
	Servers           []agent.MCPServer
	ReadonlyAllowlist []string
	ReadonlySources   map[string]string
	Filtered          []agent.MCPRejectedServer
}

// BuildMCPTaskPlan 按任务来源 bot 绑定（启用）的 server 组装 SessionConfig.MCP 与
// 任务级只读 allowlist。无绑定的任务返回零值（不改变任何现状行为）。
func BuildMCPTaskPlan(task *model.Task, bots BotResolver, reg *MCPRegistry) MCPTaskPlan {
	plan := MCPTaskPlan{}
	if task == nil || strings.TrimSpace(task.OriginBotID) == "" || bots == nil || reg == nil {
		return plan
	}
	bot, ok := bots.Get(task.OriginBotID)
	if !ok {
		return plan
	}
	bound := reg.BoundServers(bot)
	if len(bound) == 0 {
		return plan
	}
	plan.BotID = bot.ID
	plan.BoundServers = bound

	identity := strings.TrimSpace(task.OriginIdentity)
	ownerKey := ""
	if identity != "" {
		ownerKey = NormalizeOwnerKey(task.OriginChannel, identity)
	}
	for _, srv := range bound {
		env := make(map[string]string, len(srv.Env)+5)
		for k, v := range srv.Env {
			env[k] = v
		}
		if identity != "" {
			env[MCPEnvOwnerIdentity] = identity
			env[MCPEnvOriginIdentity] = identity
			if ownerKey != "" {
				env[MCPEnvOwnerKey] = ownerKey
			}
		}
		if task.OriginChannel != "" {
			env[MCPEnvOriginChannel] = task.OriginChannel
		}
		if task.OriginBotID != "" {
			env[MCPEnvBotID] = task.OriginBotID
		}
		plan.Servers = append(plan.Servers, agent.MCPServer{
			Name:      srv.Name,
			URL:       srv.URL,
			Transport: srv.Transport,
			Command:   srv.Command,
			Args:      append([]string{}, srv.Args...),
			Env:       env,
		})
	}

	// 复用既有沙箱过滤策略（不重写）：记录被拒绝的 server 及原因码；任务不失败。
	filtered := agent.FilterMCPServersForSandbox(plan.Servers, task.IsSandbox())
	plan.Filtered = filtered.Rejected

	effectiveBound := bound
	if task.IsSandbox() && len(filtered.Rejected) > 0 {
		rejected := make(map[string]struct{}, len(filtered.Rejected))
		for _, rj := range filtered.Rejected {
			rejected[rj.Name] = struct{}{}
		}
		effectiveBound = make([]model.MCPServer, 0, len(bound))
		for _, srv := range bound {
			if _, isRejected := rejected[srv.Name]; isRejected {
				continue
			}
			effectiveBound = append(effectiveBound, srv)
		}
	}
	allowlist, sources := sandbox.MCPTaskAllowlist(effectiveBound)
	plan.ReadonlyAllowlist = allowlist
	plan.ReadonlySources = sources
	return plan
}

// recordTaskMCPPolicy 把任务级 MCP 策略写入任务事件与审计（AC-16.4 / AC-14.3 原因码）。
func (tr *TaskRunner) recordTaskMCPPolicy(task *model.Task, plan MCPTaskPlan) {
	if tr == nil || task == nil {
		return
	}
	if len(plan.Servers) == 0 && len(plan.ReadonlyAllowlist) == 0 && len(plan.Filtered) == 0 {
		return
	}
	var lines []string
	if len(plan.ReadonlyAllowlist) > 0 {
		srcParts := make([]string, 0, len(plan.ReadonlyAllowlist))
		for _, tool := range plan.ReadonlyAllowlist {
			src := plan.ReadonlySources[tool]
			if src == "" {
				src = "declared"
			}
			srcParts = append(srcParts, tool+" <- "+src)
		}
		lines = append(lines, "MCP 只读白名单（任务级，来源 bot="+plan.BotID+"）："+strings.Join(srcParts, "；"))
	}
	if len(plan.Filtered) > 0 {
		rj := make([]string, 0, len(plan.Filtered))
		for _, r := range plan.Filtered {
			rj = append(rj, fmt.Sprintf("%s(%s:%s)", r.Name, r.Transport, r.Reason))
		}
		lines = append(lines, "MCP 沙箱过滤（任务不失败）："+strings.Join(rj, "，"))
	}
	if len(lines) > 0 {
		tr.appendEvent(task.ID, model.TaskEvent{
			Type: model.EventStatus,
			Text: strings.Join(lines, "\n"),
		})
	}
	sink := tr.auditSinkRef()
	if sink == nil {
		return
	}
	logical := task.ID
	if strings.TrimSpace(task.LogicalTaskID) != "" {
		logical = task.LogicalTaskID
	}
	attempt := task.EffectiveAttempt()
	rejected := make([]string, 0, len(plan.Filtered))
	for _, r := range plan.Filtered {
		rejected = append(rejected, r.Name+":"+r.Transport+":"+r.Reason)
	}
	srcParts := make([]string, 0, len(plan.ReadonlySources))
	for _, k := range plan.ReadonlyAllowlist {
		srcParts = append(srcParts, k+"="+plan.ReadonlySources[k])
	}
	rec := sandbox.AuditRecord{
		EventType:     sandbox.AuditEventTypeMCPPolicy,
		Source:        model.DenialSourcePolicy,
		Timestamp:     time.Now().UTC().Format(time.RFC3339Nano),
		LogicalTaskID: logical,
		TaskID:        task.ID,
		Attempt:       attempt,
		Principal:     sandbox.AttemptPrincipal(task.ID, attempt),
		Operation:     "mcp.readonly_allowlist",
		Verdict:       "allowlist",
		ReasonCode:    "task_scoped_mcp_readonly",
		PolicyVersion: model.SandboxPolicyVersion,
		Payload: map[string]any{
			"mcp_readonly_tools":   append([]string{}, plan.ReadonlyAllowlist...),
			"mcp_readonly_source":  strings.Join(srcParts, ";"),
			"mcp_rejected_servers": rejected,
			"detail":               "bot=" + plan.BotID + " servers=" + strings.Join(plan.ServerNames(), ","),
			"read_only":            true,
		},
	}
	if err := sink.Record(rec); err != nil && tr.logger != nil {
		tr.logger.Warn("record task mcp policy audit failed", zap.String("task", task.ID), zap.Error(err))
	}
}

// ServerNames 返回 plan 内绑定 server 名（诊断 / 审计）。
func (p MCPTaskPlan) ServerNames() []string {
	out := make([]string, 0, len(p.BoundServers))
	for _, s := range p.BoundServers {
		out = append(out, s.Name)
	}
	return out
}

// MissingMCPProvenance 检查工具返回 JSON 是否缺少溯源字段（batch_id / as_of / version）。
// 递归查找对象任意层级（兼容 Reactor/result 包装）；缺字段只返回名字，不编造任何值。
func MissingMCPProvenance(raw []byte) []string {
	missing := []string{"batch_id", "as_of", "version"}
	if len(bytes.TrimSpace(raw)) == 0 {
		return missing
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return missing
	}
	found := map[string]bool{}
	var walk func(any)
	walk = func(x any) {
		switch t := x.(type) {
		case map[string]any:
			for k, val := range t {
				lk := strings.ToLower(strings.TrimSpace(k))
				switch lk {
				case "batch_id", "batchid":
					if s := strings.TrimSpace(fmt.Sprint(val)); s != "" && s != "<nil>" {
						found["batch_id"] = true
					}
				case "as_of", "asof":
					if s := strings.TrimSpace(fmt.Sprint(val)); s != "" && s != "<nil>" {
						found["as_of"] = true
					}
				case "version", "schema_version":
					if s := strings.TrimSpace(fmt.Sprint(val)); s != "" && s != "<nil>" {
						found["version"] = true
					}
				}
				walk(val)
			}
		case []any:
			for _, e := range t {
				walk(e)
			}
		}
	}
	walk(v)
	out := make([]string, 0, len(missing))
	for _, f := range missing {
		if !found[f] {
			out = append(out, f)
		}
	}
	return out
}

// WarnMCPProvenance 缺溯源字段时只告警（不修改结果、不伪造字段），返回缺失字段列表。
func WarnMCPProvenance(logger *zap.Logger, toolName string, raw []byte) []string {
	missing := MissingMCPProvenance(raw)
	if len(missing) > 0 && logger != nil {
		logger.Warn("mcp result missing provenance fields (warn only, not fabricated)",
			zap.String("tool", toolName), zap.Strings("missing", missing))
	}
	return missing
}

// MCPRemoteTool 测试连接返回的工具清单项。
type MCPRemoteTool struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Readonly    bool   `json:"readonly,omitempty"`
}

// MCPTestResult 测试连接结果：延迟 + 工具清单 + 可读错误（失败时 OK=false、Error 非空）。
type MCPTestResult struct {
	OK        bool            `json:"ok"`
	LatencyMS int64           `json:"latency_ms"`
	Tools     []MCPRemoteTool `json:"tools"`
	Error     string          `json:"error,omitempty"`
}

type mcpRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type mcpRPCResponse struct {
	ID     json.RawMessage `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  *mcpRPCError    `json:"error"`
}

// TestMCPConnection 按注册表记录尝试连接 MCP server 并 tools/list（stdio 走子进程 JSON-RPC；
// http/sse 走 POST JSON-RPC）。不修改注册表，不返回 secret 环境变量。
func TestMCPConnection(ctx context.Context, srv model.MCPServer) MCPTestResult {
	start := time.Now()
	res := MCPTestResult{Tools: []MCPRemoteTool{}}
	transport := agent.MCPServerResolvedTransport(agent.MCPServer{
		Name: srv.Name, URL: srv.URL, Transport: srv.Transport, Command: srv.Command,
	})
	var tools []MCPRemoteTool
	var err error
	switch transport {
	case agent.MCPTransportStdio:
		tools, err = probeMCPStdio(ctx, srv)
	case agent.MCPTransportHTTP, agent.MCPTransportSSE:
		tools, err = probeMCPHTTP(ctx, srv, transport)
	default:
		err = fmt.Errorf("不支持的传输类型 %q（支持 stdio / http / sse）", transport)
	}
	res.LatencyMS = time.Since(start).Milliseconds()
	if err != nil {
		res.OK = false
		res.Error = sanitizeMCPTestError(err.Error(), srv.Env)
		res.Tools = []MCPRemoteTool{}
		return res
	}
	res.OK = true
	if tools != nil {
		res.Tools = tools
	}
	return res
}

func sanitizeMCPTestError(msg string, env map[string]string) string {
	msg = strings.TrimSpace(msg)
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		v := env[k]
		if len(strings.TrimSpace(v)) >= 4 && IsSecretMCPEnvKey(k) {
			msg = strings.ReplaceAll(msg, v, MaskedMCPEnvValue)
		}
	}
	return msg
}

func mcpInitializeRequest(id int) map[string]any {
	return map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  "initialize",
		"params": map[string]any{
			"protocolVersion": "2024-11-05",
			"capabilities":    map[string]any{},
			"clientInfo":      map[string]any{"name": "pieqi", "version": "1.0"},
		},
	}
}

func mcpToolsListRequest(id int) map[string]any {
	return map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  "tools/list",
		"params":  map[string]any{},
	}
}

func rpcIDMatches(raw json.RawMessage, want int) bool {
	if len(raw) == 0 {
		return false
	}
	var num float64
	if err := json.Unmarshal(raw, &num); err == nil {
		return int(num) == want
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return strings.TrimSpace(s) == fmt.Sprint(want)
	}
	return false
}

func parseMCPTools(raw json.RawMessage) ([]MCPRemoteTool, error) {
	if len(raw) == 0 {
		return []MCPRemoteTool{}, nil
	}
	var payload struct {
		Tools []struct {
			Name        string `json:"name"`
			Description string `json:"description"`
			Annotations struct {
				ReadOnlyHint bool `json:"readOnlyHint"`
			} `json:"annotations"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, fmt.Errorf("解析 tools/list 结果失败：%v", err)
	}
	out := make([]MCPRemoteTool, 0, len(payload.Tools))
	for _, t := range payload.Tools {
		name := strings.TrimSpace(t.Name)
		if name == "" {
			continue
		}
		out = append(out, MCPRemoteTool{
			Name:        name,
			Description: strings.TrimSpace(t.Description),
			Readonly:    t.Annotations.ReadOnlyHint,
		})
	}
	return out, nil
}

type limitedBuffer struct {
	buf bytes.Buffer
	max int
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	if l.buf.Len() < l.max {
		remain := l.max - l.buf.Len()
		if len(p) > remain {
			l.buf.Write(p[:remain])
		} else {
			l.buf.Write(p)
		}
	}
	return len(p), nil
}

func (l *limitedBuffer) String() string { return strings.TrimSpace(l.buf.String()) }

func probeMCPStdio(ctx context.Context, srv model.MCPServer) ([]MCPRemoteTool, error) {
	command := strings.TrimSpace(srv.Command)
	if command == "" {
		command = strings.TrimSpace(srv.URL)
	}
	if command == "" {
		return nil, fmt.Errorf("stdio MCP 未配置启动命令（command）")
	}
	cmd := exec.CommandContext(ctx, command, srv.Args...)
	env := os.Environ()
	keys := make([]string, 0, len(srv.Env))
	for k := range srv.Env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		env = append(env, k+"="+srv.Env[k])
	}
	cmd.Env = env
	stderr := &limitedBuffer{max: 2048}
	cmd.Stderr = stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("创建 MCP 进程 stdin 失败：%v", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("创建 MCP 进程 stdout 失败：%v", err)
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("启动 MCP 进程失败（%s）：%v", command, err)
	}
	defer func() {
		_ = stdin.Close()
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
	}()

	writeMsg := func(v any) error {
		b, err := json.Marshal(v)
		if err != nil {
			return err
		}
		_, err = stdin.Write(append(b, '\n'))
		return err
	}
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 64*1024), 2*1024*1024)
	readResp := func(wantID int, phase string) (json.RawMessage, error) {
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if line == "" {
				continue
			}
			if strings.HasPrefix(line, "data:") {
				line = strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			}
			var msg mcpRPCResponse
			if json.Unmarshal([]byte(line), &msg) != nil {
				continue
			}
			if !rpcIDMatches(msg.ID, wantID) {
				continue
			}
			if msg.Error != nil {
				return nil, fmt.Errorf("MCP %s 返回错误（code=%d）：%s", phase, msg.Error.Code, msg.Error.Message)
			}
			return msg.Result, nil
		}
		if err := scanner.Err(); err != nil && ctx.Err() == nil {
			return nil, fmt.Errorf("读取 MCP %s 响应失败：%v", phase, err)
		}
		if ctx.Err() != nil {
			return nil, fmt.Errorf("MCP %s 超时：%v", phase, ctx.Err())
		}
		if stderrText := stderr.String(); stderrText != "" {
			return nil, fmt.Errorf("MCP %s 无响应（进程提前退出）：%s", phase, stderrText)
		}
		return nil, fmt.Errorf("MCP %s 无响应（进程提前退出）", phase)
	}

	if err := writeMsg(mcpInitializeRequest(1)); err != nil {
		return nil, fmt.Errorf("发送 MCP initialize 失败：%v", err)
	}
	if _, err := readResp(1, "initialize"); err != nil {
		return nil, err
	}
	if err := writeMsg(map[string]any{
		"jsonrpc": "2.0",
		"method":  "notifications/initialized",
		"params":  map[string]any{},
	}); err != nil {
		return nil, fmt.Errorf("发送 MCP initialized 通知失败：%v", err)
	}
	if err := writeMsg(mcpToolsListRequest(2)); err != nil {
		return nil, fmt.Errorf("发送 MCP tools/list 失败：%v", err)
	}
	raw, err := readResp(2, "tools/list")
	if err != nil {
		return nil, err
	}
	return parseMCPTools(raw)
}

func probeMCPHTTP(ctx context.Context, srv model.MCPServer, transport string) ([]MCPRemoteTool, error) {
	url := strings.TrimSpace(srv.URL)
	if url == "" {
		return nil, fmt.Errorf("%s MCP 未配置 url", transport)
	}
	client := &http.Client{Timeout: 10 * time.Second}
	sessionID := ""
	call := func(payload any, wantID int, phase string) (json.RawMessage, error) {
		b, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(b))
		if err != nil {
			return nil, fmt.Errorf("构造 MCP HTTP 请求失败：%v", err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		if sessionID != "" {
			req.Header.Set("Mcp-Session-Id", sessionID)
		}
		resp, err := client.Do(req)
		if err != nil {
			return nil, fmt.Errorf("连接 MCP HTTP 端点失败（%s）：%v", url, err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
		if sid := strings.TrimSpace(resp.Header.Get("Mcp-Session-Id")); sid != "" {
			sessionID = sid
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			snippet := strings.TrimSpace(string(body))
			if len(snippet) > 200 {
				snippet = snippet[:200]
			}
			return nil, fmt.Errorf("MCP HTTP %s 返回状态 %d：%s", phase, resp.StatusCode, snippet)
		}
		var msg mcpRPCResponse
		if err := json.Unmarshal(body, &msg); err != nil {
			// 兼容 SSE 流式响应：逐行找 data: 里的 JSON-RPC。
			for _, line := range strings.Split(string(body), "\n") {
				line = strings.TrimSpace(line)
				if !strings.HasPrefix(line, "data:") {
					continue
				}
				candidate := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
				var m mcpRPCResponse
				if json.Unmarshal([]byte(candidate), &m) == nil && rpcIDMatches(m.ID, wantID) {
					msg = m
					err = nil
					break
				}
			}
		}
		if err != nil {
			return nil, fmt.Errorf("解析 MCP HTTP %s 响应失败：%v", phase, err)
		}
		if !rpcIDMatches(msg.ID, wantID) {
			return nil, fmt.Errorf("MCP HTTP %s 响应缺少匹配的 id=%d", phase, wantID)
		}
		if msg.Error != nil {
			return nil, fmt.Errorf("MCP %s 返回错误（code=%d）：%s", phase, msg.Error.Code, msg.Error.Message)
		}
		return msg.Result, nil
	}

	if _, err := call(mcpInitializeRequest(1), 1, "initialize"); err != nil {
		return nil, err
	}
	raw, err := call(mcpToolsListRequest(2), 2, "tools/list")
	if err != nil {
		return nil, err
	}
	return parseMCPTools(raw)
}
