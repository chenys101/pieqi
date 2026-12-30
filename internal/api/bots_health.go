package api

import (
	"context"
	"net/http"
	"os"
	"strings"
	"time"

	"pieqi/internal/agent"
	"pieqi/internal/core"
	"pieqi/internal/model"

	"github.com/chenys101/pieqi/sandboxd/doctor"
	"github.com/gin-gonic/gin"
)

// 员工 P1-D：健康诊断聚合检查项 + 模型/渠道单项测试（TK-16 / AC-26.1～26.3）。
//
// 健康项统一结构：{id, name, category, status, message, action?}，
// status 取值 healthy / warning / error；打开 / 刷新时实时计算（live=true）。

const (
	healthStatusHealthy = "healthy"
	healthStatusWarning = "warning"
	healthStatusError   = "error"
)

type healthAction struct {
	Label string `json:"label"`
	Route string `json:"route"`
}

type botHealthCheck struct {
	ID       string        `json:"id"`
	Name     string        `json:"name"`
	Category string        `json:"category"`
	Status   string        `json:"status"`
	Message  string        `json:"message"`
	Action   *healthAction `json:"action,omitempty"`
	Details  []string      `json:"details,omitempty"`
}

// SandboxDoctorRunner 复用现有 sandboxd doctor 的实时报告（生产由 SandboxRuntime 注入）。
type SandboxDoctorRunner func(ctx context.Context) (doctor.Report, error)

type modelTestResult struct {
	OK              bool      `json:"ok"`
	Status          string    `json:"status"`
	LatencyMS       int64     `json:"latency_ms"`
	Agent           string    `json:"agent"`
	Model           string    `json:"model,omitempty"`
	Message         string    `json:"message"`
	Error           string    `json:"error,omitempty"`
	AvailableModels []string  `json:"available_models,omitempty"`
	CheckedAt       time.Time `json:"checked_at"`
}

type modelTestFunc func(ctx context.Context, agentName, targetModel string) modelTestResult

type channelTestResult struct {
	OK            bool      `json:"ok"`
	Status        string    `json:"status"`
	LatencyMS     int64     `json:"latency_ms"`
	Channel       string    `json:"channel"`
	ChannelStatus string    `json:"channel_status"`
	Bound         bool      `json:"bound"`
	Message       string    `json:"message"`
	Error         string    `json:"error,omitempty"`
	CheckedAt     time.Time `json:"checked_at"`
}

// SetSandboxDoctorRunner 注入复用现有 doctor 的实时健康报告（main.go 接线；nil-safe）。
func (s *Server) SetSandboxDoctorRunner(fn SandboxDoctorRunner) {
	s.sandboxDoctor = fn
}

// SetModelTester 注入模型单项测试实现（单测 / 诊断用；nil 用 agent.ListAgentModels）。
func (s *Server) SetModelTester(fn func(ctx context.Context, agentName, targetModel string) modelTestResult) {
	if fn == nil {
		s.modelTester = nil
		return
	}
	s.modelTester = fn
}

func healthActionOf(label, route string) *healthAction {
	return &healthAction{Label: label, Route: route}
}

func healthOverall(checks []botHealthCheck) (string, string) {
	hasWarn := false
	var bad []string
	for _, ck := range checks {
		switch ck.Status {
		case healthStatusError:
			bad = append(bad, ck.Name)
		case healthStatusWarning:
			hasWarn = true
		}
	}
	if len(bad) > 0 {
		return healthStatusError, "发现 " + strings.Join(bad, " / ") + " 异常"
	}
	if hasWarn {
		return healthStatusWarning, "存在需要处理的警告项"
	}
	return healthStatusHealthy, "全部检查项正常"
}

func (s *Server) checkBotConfig(b model.Bot) botHealthCheck {
	ck := botHealthCheck{
		ID: "bot_config", Name: "员工配置完整性", Category: "config",
		Action: healthActionOf("去配置", "/employees"),
	}
	var details []string
	if strings.TrimSpace(b.ExecConfig.Agent) == "" {
		details = append(details, "未配置执行引擎（agent）")
	}
	if strings.TrimSpace(b.ExecConfig.ProjectPath) == "" {
		details = append(details, "未配置项目路径（project_path）")
	} else if info, err := os.Stat(b.ExecConfig.ProjectPath); err != nil {
		details = append(details, "项目路径不存在或不可访问")
	} else if !info.IsDir() {
		details = append(details, "项目路径不是目录")
	}
	if b.Disabled {
		ck.Status = healthStatusWarning
		ck.Message = "员工已停用"
		if len(details) > 0 {
			ck.Details = details
			ck.Status = healthStatusError
			ck.Message = "员工已停用，且配置不完整：" + strings.Join(details, "；")
		}
		return ck
	}
	if len(details) > 0 {
		ck.Status = healthStatusError
		ck.Message = "员工配置不完整：" + strings.Join(details, "；")
		ck.Details = details
		return ck
	}
	ck.Status = healthStatusHealthy
	ck.Message = "员工配置完整"
	if strings.TrimSpace(b.ExecConfig.Model) == "" {
		ck.Details = append(ck.Details, "未指定模型（使用引擎默认模型）")
	}
	return ck
}

func (s *Server) checkBotMCP(ctx context.Context, b model.Bot) botHealthCheck {
	ck := botHealthCheck{
		ID: "mcp", Name: "MCP 连接", Category: "mcp",
		Action: healthActionOf("去测试", "/settings"),
	}
	boundRefs := b.ExecConfig.MCPServers
	if len(boundRefs) == 0 {
		ck.Status = healthStatusHealthy
		ck.Message = "未绑定 MCP 服务"
		return ck
	}
	if s.mcpServers == nil {
		ck.Status = healthStatusWarning
		ck.Message = "MCP 注册表未接入，无法检查绑定"
		return ck
	}
	bound := s.mcpServers.BoundServers(b)
	if len(bound) == 0 {
		ck.Status = healthStatusError
		ck.Message = "绑定的 MCP 服务不可用（未找到或已停用）：" + strings.Join(boundRefs, ", ")
		return ck
	}
	tester := s.mcpTester
	if tester == nil {
		tester = core.TestMCPConnection
	}
	var details []string
	hasError := false
	hasWarning := false
	// 未启用 / 未找到的绑定也如实提示（BoundServers 会跳过它们）。
	if len(bound) < len(boundRefs) {
		hasWarning = true
		details = append(details, "部分绑定未启用或不存在："+strings.Join(boundRefs, ", "))
	}
	for _, srv := range bound {
		tctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		res := tester(tctx, srv)
		cancel()
		if res.OK {
			msg := "MCP 连接：" + srv.Name + " 正常（" + itoa64(res.LatencyMS) + "ms）"
			if len(res.Tools) > 0 {
				msg += " · " + itoa64(int64(len(res.Tools))) + " 个工具"
			}
			details = append(details, msg)
		} else {
			hasError = true
			errMsg := strings.TrimSpace(res.Error)
			if errMsg == "" {
				errMsg = "连接失败"
			}
			details = append(details, "MCP 连接："+srv.Name+" 失败："+errMsg)
		}
	}
	ck.Details = details
	switch {
	case hasError:
		ck.Status = healthStatusError
		ck.Message = strings.Join(details, "；")
	case hasWarning:
		ck.Status = healthStatusWarning
		ck.Message = strings.Join(details, "；")
	default:
		ck.Status = healthStatusHealthy
		ck.Message = strings.Join(details, "；")
	}
	if ck.Message == "" {
		ck.Message = "MCP 连接正常"
	}
	return ck
}

func itoa64(n int64) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [24]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

func (s *Server) checkBotChannel(b model.Bot, now time.Time) (botHealthCheck, core.BotChannelHealth) {
	h := core.BotChannelHealthFor(b, s.channelHealth, now)
	ck := botHealthCheck{
		ID: "channel", Name: "渠道", Category: "channel",
		Action: healthActionOf("查看渠道", "/settings"),
	}
	switch h.Status {
	case core.ChannelStatusConnected:
		ck.Status = healthStatusHealthy
		ck.Message = "渠道：" + h.Message
	case core.ChannelStatusDisconnected:
		ck.Status = healthStatusError
		ck.Message = "渠道：" + h.Message
	case core.ChannelStatusUnbound:
		ck.Status = healthStatusError
		ck.Message = "渠道未绑定渠道"
		ck.Action = healthActionOf("去配置", "/employees")
	case core.ChannelStatusUnknown:
		ck.Status = healthStatusUnknownToWarning()
		ck.Message = "渠道：" + h.Message
	default:
		ck.Status = healthStatusWarning
		ck.Message = "渠道：" + h.Message
	}
	if ck.Message == "" {
		ck.Message = "渠道状态未知"
	}
	return ck, h
}

func healthStatusUnknownToWarning() string { return healthStatusWarning }

func (s *Server) checkBotSandboxDoctor(ctx context.Context, b model.Bot) botHealthCheck {
	ck := botHealthCheck{
		ID: "sandbox_doctor", Name: "沙箱 doctor", Category: "sandbox",
		Action: healthActionOf("查看沙箱", "/settings"),
	}
	if !b.ExecConfig.Sandbox {
		ck.Status = healthStatusHealthy
		ck.Message = "沙箱未启用（当前员工非沙箱模式）"
		return ck
	}
	if s.sandboxDoctor == nil {
		ck.Status = healthStatusWarning
		ck.Message = "沙箱 doctor 未接入运行态，无法检查"
		return ck
	}
	rep, err := s.sandboxDoctor(ctx)
	if err != nil && strings.TrimSpace(rep.Health) == "" {
		ck.Status = healthStatusError
		ck.Message = "沙箱 doctor 执行失败：" + err.Error()
		ck.Action = healthActionOf("去排障", "/settings")
		return ck
	}
	summary := "通过 " + itoa64(int64(rep.Summary.Passed)) + "/" + itoa64(int64(rep.Summary.Total)) + " 项"
	switch rep.Health {
	case doctor.HealthHealthy:
		ck.Status = healthStatusHealthy
		ck.Message = "沙箱 doctor 正常（" + summary + "）"
	case doctor.HealthDegraded:
		ck.Status = healthStatusWarning
		ck.Message = "沙箱 doctor 降级（" + summary + "）"
		if err != nil {
			ck.Message += "：" + err.Error()
		}
	case doctor.HealthUnhealthy:
		ck.Status = healthStatusError
		ck.Message = "沙箱 doctor 不健康（" + summary + "）"
		if err != nil {
			ck.Message += "：" + err.Error()
		}
	default:
		ck.Status = healthStatusWarning
		ck.Message = "沙箱 doctor 状态未知（" + summary + "）"
	}
	return ck
}

// getBotHealth 处理 GET /api/bots/:id/health（别名 /health-checks、/health-diagnosis）——
// 聚合 4 类检查项（员工配置完整性 / MCP 连接 / 渠道 / 沙箱 doctor），每项
// {status, message, action}；实时计算（live=true）。
func (s *Server) getBotHealth(c *gin.Context) {
	if s.bots == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "bot store not configured"})
		return
	}
	b, ok := s.bots.Get(c.Param("id"))
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "bot not found"})
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 8*time.Second)
	defer cancel()
	now := time.Now()
	channelCheck, chHealth := s.checkBotChannel(b, now)
	checks := []botHealthCheck{
		s.checkBotConfig(b),
		s.checkBotMCP(ctx, b),
		channelCheck,
		s.checkBotSandboxDoctor(ctx, b),
	}
	overall, msg := healthOverall(checks)
	c.JSON(http.StatusOK, gin.H{
		"bot_id":         b.ID,
		"status":         overall,
		"overall_status": overall,
		"message":        msg,
		"checks":         checks,
		"health_checks":  checks,
		"live":           true,
		"checked_at":     now,
		// 兼容 N7 渠道健康字段（/health 旧响应形态）。
		"health":          chHealth,
		"channel_health":  chHealth,
		"channel":         chHealth.Channel,
		"bound":           chHealth.Bound,
		"mode":            chHealth.Mode,
		"connected":       chHealth.Connected,
		"channel_status":  chHealth.Status,
		"channel_message": chHealth.Message,
	})
}

func defaultBotModelTest(ctx context.Context, agentName, targetModel string) modelTestResult {
	start := time.Now()
	res := modelTestResult{Agent: agentName, Model: targetModel}
	if strings.TrimSpace(agentName) == "" {
		res.Status = healthStatusError
		res.Message = "模型测试失败：员工未配置执行引擎（agent）"
		res.Error = res.Message
		res.CheckedAt = time.Now()
		return res
	}
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 12*time.Second)
		defer cancel()
	}
	cat, err := agent.ListAgentModels(ctx, agentName)
	res.LatencyMS = time.Since(start).Milliseconds()
	res.CheckedAt = time.Now()
	if err != nil {
		res.OK = false
		res.Status = healthStatusError
		res.Error = err.Error()
		res.Message = "模型测试失败：" + err.Error()
		return res
	}
	if cat.Current != "" {
		res.AvailableModels = append(res.AvailableModels, cat.Current)
	}
	names := make([]string, 0, len(cat.Options))
	matched := false
	for _, o := range cat.Options {
		label := o.Name
		if strings.TrimSpace(label) == "" {
			label = o.Value
		}
		names = append(names, label)
		if targetModel != "" && o.Value == targetModel {
			matched = true
		}
	}
	res.AvailableModels = names
	if len(names) == 0 {
		res.OK = true
		res.Status = healthStatusHealthy
		if targetModel != "" {
			res.Message = "Agent 可连通（延迟 " + itoa64(res.LatencyMS) + "ms）；该 Agent 未提供模型清单，无法校验收到的模型 " + targetModel
		} else {
			res.Message = "Agent 可连通（延迟 " + itoa64(res.LatencyMS) + "ms）；未提供模型清单，使用 Agent 默认模型"
		}
		return res
	}
	if targetModel != "" && !matched {
		res.OK = false
		res.Status = healthStatusError
		res.Error = "模型不可用：agent " + agentName + " 不支持模型 " + targetModel
		res.Message = res.Error + "（已探测延迟 " + itoa64(res.LatencyMS) + "ms）"
		return res
	}
	res.OK = true
	res.Status = healthStatusHealthy
	if targetModel != "" {
		res.Message = "模型可用（延迟 " + itoa64(res.LatencyMS) + "ms）"
	} else {
		res.Message = "Agent 可连通（延迟 " + itoa64(res.LatencyMS) + "ms，可选 " + itoa64(int64(len(names))) + " 个模型）"
	}
	return res
}

// postBotModelTest 处理 POST /api/bots/:id/test-model（别名 /model-test、/test/model）——
// 模型单项测试：延迟 / 可用性；失败返回可读中文原因（200 + ok=false，与 MCP 测试同形）。
func (s *Server) postBotModelTest(c *gin.Context) {
	if s.bots == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "bot store not configured"})
		return
	}
	b, ok := s.bots.Get(c.Param("id"))
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "bot not found"})
		return
	}
	var body struct {
		Model string `json:"model"`
		Agent string `json:"agent"`
	}
	if c.Request.Body != nil {
		_ = c.ShouldBindJSON(&body)
	}
	agentName := strings.TrimSpace(firstNonEmpty(body.Agent, b.ExecConfig.Agent))
	target := strings.TrimSpace(firstNonEmpty(body.Model, b.ExecConfig.Model))
	tester := s.modelTester
	if tester == nil {
		tester = defaultBotModelTest
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 15*time.Second)
	defer cancel()
	res := tester(ctx, agentName, target)
	if res.CheckedAt.IsZero() {
		res.CheckedAt = time.Now()
	}
	if res.Status == "" {
		if res.OK {
			res.Status = healthStatusHealthy
		} else {
			res.Status = healthStatusError
		}
	}
	c.JSON(http.StatusOK, res)
}

// postBotChannelTest 处理 POST /api/bots/:id/test-channel（别名 /channel-test、/test/channel）——
// 渠道单项测试：延迟（运行态探测耗时）/ 可用性，失败可读。
func (s *Server) postBotChannelTest(c *gin.Context) {
	if s.bots == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "bot store not configured"})
		return
	}
	b, ok := s.bots.Get(c.Param("id"))
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "bot not found"})
		return
	}
	start := time.Now()
	h := core.BotChannelHealthFor(b, s.channelHealth, time.Now())
	latency := time.Since(start).Milliseconds()
	res := channelTestResult{
		Channel:       h.Channel,
		ChannelStatus: h.Status,
		Bound:         h.Bound,
		LatencyMS:     latency,
		CheckedAt:     time.Now(),
	}
	if !h.Bound {
		res.OK = false
		res.Status = healthStatusError
		res.Message = "渠道测试失败：未绑定渠道"
		res.Error = res.Message
	} else {
		switch h.Status {
		case core.ChannelStatusConnected:
			res.OK = true
			res.Status = healthStatusHealthy
			res.Message = "渠道可用（" + h.Message + "，延迟 " + itoa64(latency) + "ms）"
		case core.ChannelStatusDisconnected:
			res.OK = false
			res.Status = healthStatusError
			res.Message = "渠道不可用：" + h.Message
			res.Error = res.Message
		case core.ChannelStatusUnknown:
			res.OK = false
			res.Status = healthStatusWarning
			res.Message = "渠道测试失败：" + h.Message
			res.Error = res.Message
		default:
			res.OK = false
			res.Status = healthStatusWarning
			res.Message = "渠道测试：" + h.Message
			res.Error = res.Message
		}
	}
	c.JSON(http.StatusOK, res)
}
