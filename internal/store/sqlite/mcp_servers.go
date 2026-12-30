package sqlite

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"pieqi/internal/model"
)

// ListMCPServers 返回全部 MCP server（按创建时间升序，同刻按 id）。
func (s *DB) ListMCPServers() ([]model.MCPServer, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil, fmt.Errorf("list mcp servers: store closed")
	}
	rows, err := s.db.Query(`
SELECT id, name, transport, command, args_json, env_json, url, enabled, readonly_tools_json, tools_json, created_at, updated_at
FROM mcp_servers ORDER BY created_at ASC, id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.MCPServer{}
	for rows.Next() {
		srv, err := scanMCPServer(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, srv)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// GetMCPServer 按 id 取一条。
func (s *DB) GetMCPServer(id string) (model.MCPServer, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return model.MCPServer{}, false, fmt.Errorf("get mcp server: store closed")
	}
	row := s.db.QueryRow(`
SELECT id, name, transport, command, args_json, env_json, url, enabled, readonly_tools_json, tools_json, created_at, updated_at
FROM mcp_servers WHERE id = ?`, id)
	srv, err := scanMCPServer(row)
	if err == sql.ErrNoRows {
		return model.MCPServer{}, false, nil
	}
	if err != nil {
		return model.MCPServer{}, false, err
	}
	return srv, true, nil
}

// CreateMCPServer 插入新记录；name 重复返回可读错误。
func (s *DB) CreateMCPServer(srv model.MCPServer) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return fmt.Errorf("create mcp server: store closed")
	}
	args, env, readonly, tools, err := marshalMCPFields(srv)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`
INSERT INTO mcp_servers (id, name, transport, command, args_json, env_json, url, enabled, readonly_tools_json, tools_json, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		srv.ID, srv.Name, srv.Transport, srv.Command, args, env, srv.URL, boolToInt(srv.Enabled),
		readonly, tools, srv.CreatedAt.UnixNano(), srv.UpdatedAt.UnixNano())
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return fmt.Errorf("mcp server name %q already exists", srv.Name)
		}
		return fmt.Errorf("insert mcp server: %w", err)
	}
	return nil
}

// UpdateMCPServer 按 id 全量更新；不存在返回错误。
func (s *DB) UpdateMCPServer(srv model.MCPServer) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return fmt.Errorf("update mcp server: store closed")
	}
	args, env, readonly, tools, err := marshalMCPFields(srv)
	if err != nil {
		return err
	}
	res, err := s.db.Exec(`
UPDATE mcp_servers SET name=?, transport=?, command=?, args_json=?, env_json=?, url=?, enabled=?, readonly_tools_json=?, tools_json=?, updated_at=?
WHERE id=?`,
		srv.Name, srv.Transport, srv.Command, args, env, srv.URL, boolToInt(srv.Enabled),
		readonly, tools, srv.UpdatedAt.UnixNano(), srv.ID)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return fmt.Errorf("mcp server name %q already exists", srv.Name)
		}
		return fmt.Errorf("update mcp server: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("mcp server %q not found", srv.ID)
	}
	return nil
}

// DeleteMCPServer 按 id 删除；不存在返回错误。
func (s *DB) DeleteMCPServer(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return fmt.Errorf("delete mcp server: store closed")
	}
	res, err := s.db.Exec(`DELETE FROM mcp_servers WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("delete mcp server: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("mcp server %q not found", id)
	}
	return nil
}

type mcpScanner interface {
	Scan(dest ...any) error
}

func scanMCPServer(sc mcpScanner) (model.MCPServer, error) {
	var srv model.MCPServer
	var argsRaw, envRaw, readonlyRaw, toolsRaw string
	var enabled int
	var createdAt, updatedAt int64
	if err := sc.Scan(&srv.ID, &srv.Name, &srv.Transport, &srv.Command, &argsRaw, &envRaw, &srv.URL,
		&enabled, &readonlyRaw, &toolsRaw, &createdAt, &updatedAt); err != nil {
		return model.MCPServer{}, err
	}
	srv.Enabled = enabled != 0
	srv.CreatedAt = time.Unix(0, createdAt).UTC()
	srv.UpdatedAt = time.Unix(0, updatedAt).UTC()
	if argsRaw != "" {
		if err := json.Unmarshal([]byte(argsRaw), &srv.Args); err != nil {
			return model.MCPServer{}, fmt.Errorf("decode mcp server args: %w", err)
		}
	}
	if envRaw != "" {
		if err := json.Unmarshal([]byte(envRaw), &srv.Env); err != nil {
			return model.MCPServer{}, fmt.Errorf("decode mcp server env: %w", err)
		}
	}
	if readonlyRaw != "" {
		if err := json.Unmarshal([]byte(readonlyRaw), &srv.ReadonlyTools); err != nil {
			return model.MCPServer{}, fmt.Errorf("decode mcp server readonly_tools: %w", err)
		}
	}
	if toolsRaw != "" {
		if err := json.Unmarshal([]byte(toolsRaw), &srv.Tools); err != nil {
			return model.MCPServer{}, fmt.Errorf("decode mcp server tools: %w", err)
		}
	}
	if srv.Args == nil {
		srv.Args = []string{}
	}
	if srv.Env == nil {
		srv.Env = map[string]string{}
	}
	if srv.ReadonlyTools == nil {
		srv.ReadonlyTools = []string{}
	}
	if srv.Tools == nil {
		srv.Tools = []model.MCPTool{}
	}
	return srv, nil
}

func marshalMCPFields(srv model.MCPServer) (args, env, readonly, tools string, err error) {
	argList := srv.Args
	if argList == nil {
		argList = []string{}
	}
	b, err := json.Marshal(argList)
	if err != nil {
		return "", "", "", "", fmt.Errorf("encode mcp server args: %w", err)
	}
	args = string(b)
	envMap := srv.Env
	if envMap == nil {
		envMap = map[string]string{}
	}
	b, err = json.Marshal(envMap)
	if err != nil {
		return "", "", "", "", fmt.Errorf("encode mcp server env: %w", err)
	}
	env = string(b)
	ro := srv.ReadonlyTools
	if ro == nil {
		ro = []string{}
	}
	b, err = json.Marshal(ro)
	if err != nil {
		return "", "", "", "", fmt.Errorf("encode mcp server readonly_tools: %w", err)
	}
	readonly = string(b)
	tl := srv.Tools
	if tl == nil {
		tl = []model.MCPTool{}
	}
	b, err = json.Marshal(tl)
	if err != nil {
		return "", "", "", "", fmt.Errorf("encode mcp server tools: %w", err)
	}
	tools = string(b)
	return args, env, readonly, tools, nil
}

func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}
