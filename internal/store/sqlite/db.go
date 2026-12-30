// Package sqlite 是 ADR-0022 的默认 Store 实现（纯 Go modernc.org/sqlite，无 CGO）。
package sqlite

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"pieqi/internal/store"

	_ "modernc.org/sqlite"
)

// DB 实现 store.Store。
type DB struct {
	mu sync.Mutex
	db *sql.DB
	// path 库文件绝对路径（测试/诊断用）。
	path string
}

// Open 打开（或创建）dataDir 下的 pieqi.db，并执行 schema。
//
// 约定：库文件 = <dataDir>/pieqi.db。生产 dataDir 即 tasks 目录
// （main 传入 ~/.pieqi/tasks）；测试传入 t.TempDir()。同目录下遗留的
// *.json 由 MigrateJSONTasks 导入。
func Open(dataDir string) (*DB, error) {
	if err := os.MkdirAll(dataDir, 0755); err != nil {
		return nil, fmt.Errorf("mkdir store dir: %w", err)
	}
	path := filepath.Join(dataDir, "pieqi.db")
	sqlDB, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	// 单写者 + TaskStore 已有大锁；限制连接避免锁升级死锁。
	sqlDB.SetMaxOpenConns(1)
	if _, err := sqlDB.Exec(`PRAGMA journal_mode=WAL; PRAGMA foreign_keys=ON;`); err != nil {
		_ = sqlDB.Close()
		return nil, fmt.Errorf("pragma: %w", err)
	}
	s := &DB{db: sqlDB, path: path}
	if err := s.migrate(); err != nil {
		_ = sqlDB.Close()
		return nil, err
	}
	return s, nil
}

// Path 返回库文件路径。
func (s *DB) Path() string { return s.path }

// Close 关闭库。
func (s *DB) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil
	}
	err := s.db.Close()
	s.db = nil
	return err
}

func (s *DB) migrate() error {
	const schema = `
CREATE TABLE IF NOT EXISTS tasks (
  id TEXT PRIMARY KEY,
  requirement_id TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL,
  role TEXT NOT NULL DEFAULT '',
  project_path TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL,
  payload BLOB NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_tasks_requirement ON tasks(requirement_id);
CREATE INDEX IF NOT EXISTS idx_tasks_status ON tasks(status);

CREATE TABLE IF NOT EXISTS requirements (
  id TEXT PRIMARY KEY,
  status TEXT NOT NULL,
  project_path TEXT NOT NULL DEFAULT '',
  graph_version INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL,
  payload BLOB NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_requirements_status ON requirements(status);

CREATE TABLE IF NOT EXISTS acceptance (
  requirement_id TEXT NOT NULL,
  id TEXT NOT NULL,
  text TEXT NOT NULL,
  verifiable INTEGER NOT NULL DEFAULT 1,
  deferred INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (requirement_id, id),
  FOREIGN KEY (requirement_id) REFERENCES requirements(id) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS issues (
  requirement_id TEXT NOT NULL,
  id TEXT NOT NULL,
  status TEXT NOT NULL,
  severity TEXT NOT NULL,
  fix_task_id TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL,
  payload BLOB NOT NULL,
  PRIMARY KEY (requirement_id, id),
  FOREIGN KEY (requirement_id) REFERENCES requirements(id) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS meta (
  key TEXT PRIMARY KEY,
  value TEXT NOT NULL
);

-- 会话主题层（AC-5.x）。元数据列 + payload，与 tasks/requirements 同构。
-- Conversation 是 (bot, chat, user) 容器；Topic 承载 agent session；
-- ConversationTurn 是一轮用户消息（表名 turns 沿用设计稿）。
CREATE TABLE IF NOT EXISTS conversations (
  id TEXT PRIMARY KEY,
  bot_id TEXT NOT NULL DEFAULT '',
  chat_id TEXT NOT NULL DEFAULT '',
  user_id TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL,
  payload BLOB NOT NULL,
  UNIQUE(bot_id, chat_id, user_id)
);

CREATE TABLE IF NOT EXISTS topics (
  id TEXT PRIMARY KEY,
  conversation_id TEXT NOT NULL DEFAULT '',
  state TEXT NOT NULL DEFAULT 'active',
  session_id TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL,
  payload BLOB NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_topics_conversation ON topics(conversation_id, state);

CREATE TABLE IF NOT EXISTS turns (
  id TEXT PRIMARY KEY,
  conversation_id TEXT NOT NULL DEFAULT '',
  topic_id TEXT NOT NULL DEFAULT '',
  message_id TEXT NOT NULL DEFAULT '',
  task_id TEXT NOT NULL DEFAULT '',
  seq INTEGER NOT NULL DEFAULT 0,
  state TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL,
  payload BLOB NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_turns_topic ON turns(topic_id, seq);
-- 幂等键：同一会话内 message_id 只记一轮。空 message_id（老路径/渠道未给）
-- 不参与唯一约束，否则多条空 id 会互相冲突。
CREATE UNIQUE INDEX IF NOT EXISTS idx_turns_message ON turns(conversation_id, message_id) WHERE message_id <> '';

-- M1-5/M5-6：沙箱租约计划持久化（冻结 schema 见 docs/notes/sandbox-m0-decisions.md §9.1）。
CREATE TABLE IF NOT EXISTS sandbox_leases (
  lease_id          TEXT PRIMARY KEY,
  logical_task_id   TEXT NOT NULL,
  task_id           TEXT NOT NULL,
  attempt           INTEGER NOT NULL DEFAULT 1,
  principal         TEXT NOT NULL,
  resource          TEXT NOT NULL,
  operation         TEXT NOT NULL,
  policy_version    TEXT NOT NULL,
  ttl_seconds       INTEGER NOT NULL,
  max_uses          INTEGER NOT NULL DEFAULT 0,
  used_count        INTEGER NOT NULL DEFAULT 0,
  revision          INTEGER NOT NULL,
  applied_revision  INTEGER NOT NULL DEFAULT 0,
  state             TEXT NOT NULL,
  backend           TEXT NOT NULL,
  contract_version  TEXT NOT NULL,
  created_at        TEXT NOT NULL,
  updated_at        TEXT NOT NULL,
  expires_at        TEXT,
  shared            INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_sandbox_leases_task ON sandbox_leases(task_id, attempt);
CREATE INDEX IF NOT EXISTS idx_sandbox_leases_logical ON sandbox_leases(logical_task_id, attempt);
CREATE INDEX IF NOT EXISTS idx_sandbox_leases_state ON sandbox_leases(state);

-- Phase 2 预热租约池（sandbox.pool_enabled，默认关闭）：状态机 + generation fencing；
-- 认领后 lease_id 直接作为任务 TaskID（lease_id=task_id）。CAS 条件 state+generation。
CREATE TABLE IF NOT EXISTS sandbox_pool_leases (
  lease_id       TEXT PRIMARY KEY,
  state          TEXT NOT NULL,
  pool_key       TEXT NOT NULL,
  owner_kind     TEXT NOT NULL DEFAULT '',
  owner_id       TEXT NOT NULL DEFAULT '',
  task_id        TEXT NOT NULL DEFAULT '',
  project_path   TEXT NOT NULL DEFAULT '',
  worktree_path  TEXT NOT NULL DEFAULT '',
  private_root   TEXT NOT NULL DEFAULT '',
  generation     INTEGER NOT NULL DEFAULT 0,
  attempt        INTEGER NOT NULL DEFAULT 1,
  err            TEXT NOT NULL DEFAULT '',
  created_at     TEXT NOT NULL,
  updated_at     TEXT NOT NULL,
  expires_at     TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_sandbox_pool_leases_key_state ON sandbox_pool_leases(pool_key, state);

-- 员工 P1-B：MCP 注册表（与 tasks/requirements 同库，纯增量空表）。
CREATE TABLE IF NOT EXISTS mcp_servers (
  id TEXT PRIMARY KEY,
  name TEXT NOT NULL UNIQUE,
  transport TEXT NOT NULL DEFAULT 'stdio',
  command TEXT NOT NULL DEFAULT '',
  args_json TEXT NOT NULL DEFAULT '[]',
  env_json TEXT NOT NULL DEFAULT '{}',
  url TEXT NOT NULL DEFAULT '',
  enabled INTEGER NOT NULL DEFAULT 1,
  readonly_tools_json TEXT NOT NULL DEFAULT '[]',
  tools_json TEXT NOT NULL DEFAULT '[]',
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
);
`
	if _, err := s.db.Exec(schema); err != nil {
		return fmt.Errorf("schema: %w", err)
	}
	// 增量迁移：旧库的 sandbox_leases 没有 shared 列（共享项目根标记）。
	// CREATE TABLE IF NOT EXISTS 不会补列，这里按 table_info 探测后 ALTER。
	if err := s.ensureColumn("sandbox_leases", "shared", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		return fmt.Errorf("schema migrate sandbox_leases.shared: %w", err)
	}
	return nil
}

// ensureColumn 幂等给已有表补列（SQLite 无 ADD COLUMN IF NOT EXISTS）。
func (s *DB) ensureColumn(table, column, ddl string) error {
	rows, err := s.db.Query(fmt.Sprintf("PRAGMA table_info(%s)", table))
	if err != nil {
		return err
	}
	found := false
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull int
		var dflt sql.NullString
		var pk int
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			_ = rows.Close()
			return err
		}
		if name == column {
			found = true
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	// 单连接（MaxOpenConns(1)）：必须先关结果集再 Exec，否则自锁。
	if err := rows.Close(); err != nil {
		return err
	}
	if found {
		return nil
	}
	_, err = s.db.Exec(fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s %s", table, column, ddl))
	return err
}

var _ store.Store = (*DB)(nil)
