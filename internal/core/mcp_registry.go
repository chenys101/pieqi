package core

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
	"time"

	"pieqi/internal/agent"
	"pieqi/internal/model"
	"pieqi/internal/store"
)

// MaskedMCPEnvValue 是 secret 类 env 的脱敏占位（列表 / 详情响应只回显它）。
const MaskedMCPEnvValue = "******"

// MCPRegistry MCP 注册表：包装 SQLite 持久化并负责校验 / 绑定解析 / 脱敏。
type MCPRegistry struct {
	repo store.MCPServerRepo
	now  func() time.Time
}

// NewMCPRegistry 对持久化后端（*sqlite.DB / TaskStore.Backend()）做接口断言。
// 不支持时返回 nil（nil-safe：列表为空、写入报未配置）。
func NewMCPRegistry(backend any) *MCPRegistry {
	repo, ok := backend.(store.MCPServerRepo)
	if !ok || repo == nil {
		return nil
	}
	return &MCPRegistry{repo: repo, now: time.Now}
}

// NewMCPRegistryWithRepo 用显式 repo 构造（测试 / 自定义后端）。
func NewMCPRegistryWithRepo(repo store.MCPServerRepo) *MCPRegistry {
	if repo == nil {
		return nil
	}
	return &MCPRegistry{repo: repo, now: time.Now}
}

func (r *MCPRegistry) nowTime() time.Time {
	if r != nil && r.now != nil {
		return r.now()
	}
	return time.Now()
}

// List 返回全部 MCP server（真实 env，调用方负责响应脱敏）。
func (r *MCPRegistry) List() ([]model.MCPServer, error) {
	if r == nil || r.repo == nil {
		return []model.MCPServer{}, nil
	}
	list, err := r.repo.ListMCPServers()
	if err != nil {
		return nil, err
	}
	if list == nil {
		list = []model.MCPServer{}
	}
	return list, nil
}

// Get 按 id 取。
func (r *MCPRegistry) Get(id string) (model.MCPServer, bool, error) {
	if r == nil || r.repo == nil {
		return model.MCPServer{}, false, nil
	}
	return r.repo.GetMCPServer(strings.TrimSpace(id))
}

// FindServer 按 id 或 name 查 server（绑定列表两种都接受，大小写不敏感）。
func (r *MCPRegistry) FindServer(ref string) (model.MCPServer, bool, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return model.MCPServer{}, false, nil
	}
	if srv, ok, err := r.Get(ref); err != nil || ok {
		return srv, ok, err
	}
	list, err := r.List()
	if err != nil {
		return model.MCPServer{}, false, err
	}
	for _, srv := range list {
		if strings.EqualFold(strings.TrimSpace(srv.Name), ref) {
			return srv, true, nil
		}
	}
	return model.MCPServer{}, false, nil
}

// ValidateBindings 校验绑定的 server 引用全部存在（id 或 name）；不存在返回可读错误。
func (r *MCPRegistry) ValidateBindings(refs []string) error {
	if len(refs) == 0 {
		return nil
	}
	if r == nil {
		return fmt.Errorf("MCP 注册表未配置，无法绑定：%s", strings.Join(refs, ", "))
	}
	list, err := r.List()
	if err != nil {
		return err
	}
	known := make(map[string]struct{}, len(list)*2)
	for _, srv := range list {
		known[strings.ToLower(strings.TrimSpace(srv.ID))] = struct{}{}
		known[strings.ToLower(strings.TrimSpace(srv.Name))] = struct{}{}
	}
	for _, ref := range refs {
		key := strings.ToLower(strings.TrimSpace(ref))
		if key == "" {
			continue
		}
		if _, ok := known[key]; !ok {
			return fmt.Errorf("未知 MCP server: %q", strings.TrimSpace(ref))
		}
	}
	return nil
}

// BoundServers 返回 bot 绑定且启用的 MCP server（保持绑定顺序、按 server 去重）。
func (r *MCPRegistry) BoundServers(bot model.Bot) []model.MCPServer {
	if r == nil {
		return nil
	}
	refs := bot.ExecConfig.MCPServers
	if len(refs) == 0 {
		return nil
	}
	out := make([]model.MCPServer, 0, len(refs))
	seen := make(map[string]struct{}, len(refs))
	for _, ref := range refs {
		srv, ok, err := r.FindServer(ref)
		if err != nil || !ok || !srv.Enabled {
			continue
		}
		if _, dup := seen[srv.ID]; dup {
			continue
		}
		seen[srv.ID] = struct{}{}
		out = append(out, srv)
	}
	return out
}

// Create 校验并新增一条 MCP server。
func (r *MCPRegistry) Create(s model.MCPServer) (model.MCPServer, error) {
	if r == nil || r.repo == nil {
		return model.MCPServer{}, fmt.Errorf("MCP 注册表未配置")
	}
	now := r.nowTime()
	if strings.TrimSpace(s.ID) == "" {
		s.ID = newMCPID()
	}
	if s.CreatedAt.IsZero() {
		s.CreatedAt = now
	}
	s.UpdatedAt = now
	if err := normalizeValidateMCPServer(&s); err != nil {
		return model.MCPServer{}, err
	}
	list, err := r.List()
	if err != nil {
		return model.MCPServer{}, err
	}
	for _, existing := range list {
		if strings.EqualFold(strings.TrimSpace(existing.Name), s.Name) {
			return model.MCPServer{}, fmt.Errorf("MCP server 名称已存在: %q", s.Name)
		}
	}
	if err := r.repo.CreateMCPServer(s); err != nil {
		return model.MCPServer{}, err
	}
	return s, nil
}

// Update 全量更新（调用方传入合并后的完整对象）。保留 CreatedAt。
func (r *MCPRegistry) Update(s model.MCPServer) (model.MCPServer, error) {
	if r == nil || r.repo == nil {
		return model.MCPServer{}, fmt.Errorf("MCP 注册表未配置")
	}
	s.ID = strings.TrimSpace(s.ID)
	old, ok, err := r.Get(s.ID)
	if err != nil {
		return model.MCPServer{}, err
	}
	if !ok {
		return model.MCPServer{}, fmt.Errorf("MCP server %q 不存在", s.ID)
	}
	if s.CreatedAt.IsZero() {
		s.CreatedAt = old.CreatedAt
	}
	s.UpdatedAt = r.nowTime()
	if err := normalizeValidateMCPServer(&s); err != nil {
		return model.MCPServer{}, err
	}
	list, err := r.List()
	if err != nil {
		return model.MCPServer{}, err
	}
	for _, existing := range list {
		if existing.ID != s.ID && strings.EqualFold(strings.TrimSpace(existing.Name), s.Name) {
			return model.MCPServer{}, fmt.Errorf("MCP server 名称已存在: %q", s.Name)
		}
	}
	if err := r.repo.UpdateMCPServer(s); err != nil {
		return model.MCPServer{}, err
	}
	return s, nil
}

// Delete 删除一条 MCP server。
func (r *MCPRegistry) Delete(id string) error {
	if r == nil || r.repo == nil {
		return fmt.Errorf("MCP 注册表未配置")
	}
	return r.repo.DeleteMCPServer(strings.TrimSpace(id))
}

func newMCPID() string {
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("mcp_%d", time.Now().UnixNano())
	}
	return "mcp_" + hex.EncodeToString(b[:])
}

func normalizeValidateMCPServer(s *model.MCPServer) error {
	s.Name = strings.TrimSpace(s.Name)
	if s.Name == "" {
		return fmt.Errorf("MCP server 名称不能为空")
	}
	s.Command = strings.TrimSpace(s.Command)
	s.URL = strings.TrimSpace(s.URL)

	transport := strings.ToLower(strings.TrimSpace(s.Transport))
	if transport == "" {
		transport = agent.MCPServerResolvedTransport(agent.MCPServer{
			Name: s.Name, URL: s.URL, Transport: s.Transport, Command: s.Command,
		})
	}
	switch transport {
	case agent.MCPTransportStdio, agent.MCPTransportHTTP, agent.MCPTransportSSE:
		s.Transport = transport
	default:
		return fmt.Errorf("不支持的 MCP transport: %q（支持 stdio / http / sse）", s.Transport)
	}
	if s.Transport == agent.MCPTransportStdio {
		if s.Command == "" && s.URL == "" {
			return fmt.Errorf("stdio MCP server 需要 command")
		}
		if s.Command == "" {
			// 兼容旧形状 / 测试直接把命令写在 url：统一落 command。
			s.Command = s.URL
			s.URL = ""
		}
	} else if s.URL == "" {
		return fmt.Errorf("%s MCP server 需要 url", s.Transport)
	}

	args := make([]string, 0, len(s.Args))
	for _, a := range s.Args {
		if strings.TrimSpace(a) == "" {
			continue
		}
		args = append(args, a)
	}
	s.Args = args
	env := make(map[string]string, len(s.Env))
	for k, v := range s.Env {
		k = strings.TrimSpace(k)
		if k == "" {
			continue
		}
		env[k] = v
	}
	s.Env = env

	roSeen := make(map[string]struct{}, len(s.ReadonlyTools))
	ro := make([]string, 0, len(s.ReadonlyTools))
	for _, t := range s.ReadonlyTools {
		name := strings.ToLower(strings.TrimSpace(t))
		if name == "" {
			continue
		}
		if id := agent.ParseToolIdentity(name); id.IsMCP && id.Tool != "" {
			name = strings.ToLower(strings.TrimSpace(id.Tool))
		}
		if _, dup := roSeen[name]; dup {
			continue
		}
		roSeen[name] = struct{}{}
		ro = append(ro, name)
	}
	s.ReadonlyTools = ro

	tools := make([]model.MCPTool, 0, len(s.Tools))
	toolSeen := make(map[string]struct{}, len(s.Tools))
	for _, t := range s.Tools {
		name := strings.ToLower(strings.TrimSpace(t.Name))
		if name == "" {
			continue
		}
		if _, dup := toolSeen[name]; dup {
			continue
		}
		toolSeen[name] = struct{}{}
		t.Name = name
		t.Description = strings.TrimSpace(t.Description)
		tools = append(tools, t)
	}
	s.Tools = tools
	sort.SliceStable(s.Tools, func(i, j int) bool { return s.Tools[i].Name < s.Tools[j].Name })
	return nil
}

// IsSecretMCPEnvKey 判断 env key 是否属于 secret 类（列表/详情脱敏，不决定注入）。
func IsSecretMCPEnvKey(key string) bool {
	k := strings.ToLower(strings.TrimSpace(key))
	if k == "" {
		return false
	}
	for _, needle := range []string{
		"secret", "token", "password", "passwd", "passphrase", "credential",
		"apikey", "api_key", "private_key", "access_key", "cookie", "authorization",
	} {
		if strings.Contains(k, needle) {
			return true
		}
	}
	if k == "key" || strings.HasSuffix(k, "_key") || strings.HasSuffix(k, "-key") {
		return true
	}
	return false
}

// MaskMCPServer 返回响应脱敏副本：secret 类 env 值替换为 MaskedMCPEnvValue。
func MaskMCPServer(srv model.MCPServer) model.MCPServer {
	out := srv
	if len(srv.Env) > 0 {
		out.Env = make(map[string]string, len(srv.Env))
		for k, v := range srv.Env {
			if IsSecretMCPEnvKey(k) {
				out.Env[k] = MaskedMCPEnvValue
			} else {
				out.Env[k] = v
			}
		}
	} else {
		out.Env = map[string]string{}
	}
	out.Args = append([]string{}, srv.Args...)
	out.ReadonlyTools = append([]string{}, srv.ReadonlyTools...)
	out.Tools = append([]model.MCPTool{}, srv.Tools...)
	return out
}

// MaskedEnvPreserved 把 incoming 中仍为脱敏占位的 secret 值替换为 old 的真实值
// （前端编辑配置时回显的是 ******，不应把真实 secret 覆盖成占位）。
func MaskedEnvPreserved(incoming, old map[string]string) map[string]string {
	out := make(map[string]string, len(incoming))
	for k, v := range incoming {
		if IsSecretMCPEnvKey(k) && (v == MaskedMCPEnvValue || v == "[REDACTED]") {
			if prev, ok := old[k]; ok {
				out[k] = prev
				continue
			}
		}
		out[k] = v
	}
	return out
}
