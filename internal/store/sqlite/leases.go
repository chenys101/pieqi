package sqlite

import (
	"database/sql"
	"fmt"
	"strconv"

	"pieqi/internal/store"
)

const sandboxLeaseRevisionMetaKey = "sandbox_lease_revision"

// ListSandboxLeases 读取 sandbox_leases 全量行与当前 revision（meta 表）。
func (s *DB) ListSandboxLeases() ([]store.SandboxLeaseRow, uint64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil, 0, fmt.Errorf("list sandbox leases: store closed")
	}
	rows, err := s.db.Query(`
SELECT lease_id, logical_task_id, task_id, attempt, principal, resource, operation,
       policy_version, ttl_seconds, max_uses, used_count, revision, applied_revision,
       state, backend, contract_version, created_at, updated_at, COALESCE(expires_at, ''),
       COALESCE(shared, 0)
FROM sandbox_leases
ORDER BY lease_id`)
	if err != nil {
		return nil, 0, fmt.Errorf("query sandbox leases: %w", err)
	}
	defer rows.Close()
	var out []store.SandboxLeaseRow
	for rows.Next() {
		var r store.SandboxLeaseRow
		var rev, applied int64
		var shared int
		if err := rows.Scan(
			&r.LeaseID, &r.LogicalTaskID, &r.TaskID, &r.Attempt, &r.Principal, &r.Resource,
			&r.Operation, &r.PolicyVersion, &r.TTLSeconds, &r.MaxUses, &r.UsedCount,
			&rev, &applied, &r.State, &r.Backend, &r.ContractVersion,
			&r.CreatedAt, &r.UpdatedAt, &r.ExpiresAt, &shared,
		); err != nil {
			return nil, 0, fmt.Errorf("scan sandbox lease: %w", err)
		}
		r.Shared = shared != 0
		if rev < 0 || applied < 0 {
			return nil, 0, fmt.Errorf("sandbox lease %s has negative revision", r.LeaseID)
		}
		r.Revision = uint64(rev)
		r.AppliedRevision = uint64(applied)
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("iterate sandbox leases: %w", err)
	}
	revision, err := s.readSandboxLeaseRevisionLocked()
	if err != nil {
		return nil, 0, err
	}
	return out, revision, nil
}

func (s *DB) readSandboxLeaseRevisionLocked() (uint64, error) {
	var raw string
	err := s.db.QueryRow(`SELECT value FROM meta WHERE key = ?`, sandboxLeaseRevisionMetaKey).Scan(&raw)
	if err == sql.ErrNoRows {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("read sandbox lease revision: %w", err)
	}
	rev, perr := strconv.ParseUint(raw, 10, 64)
	if perr != nil {
		return 0, fmt.Errorf("invalid sandbox lease revision %q: %w", raw, perr)
	}
	return rev, nil
}

// SaveSandboxLeases 在单事务内替换 sandbox_leases 全量行并写入 revision（fail-closed：任一步失败整体回滚）。
func (s *DB) SaveSandboxLeases(rows []store.SandboxLeaseRow, revision uint64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return fmt.Errorf("save sandbox leases: store closed")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("begin sandbox lease tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`DELETE FROM sandbox_leases`); err != nil {
		return fmt.Errorf("clear sandbox leases: %w", err)
	}
	stmt, err := tx.Prepare(`
INSERT INTO sandbox_leases (
  lease_id, logical_task_id, task_id, attempt, principal, resource, operation,
  policy_version, ttl_seconds, max_uses, used_count, revision, applied_revision,
  state, backend, contract_version, created_at, updated_at, expires_at, shared
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, NULLIF(?, ''), ?)`)
	if err != nil {
		return fmt.Errorf("prepare sandbox lease insert: %w", err)
	}
	defer stmt.Close()
	for _, r := range rows {
		shared := 0
		if r.Shared {
			shared = 1
		}
		if _, err := stmt.Exec(
			r.LeaseID, r.LogicalTaskID, r.TaskID, r.Attempt, r.Principal, r.Resource,
			r.Operation, r.PolicyVersion, r.TTLSeconds, r.MaxUses, r.UsedCount,
			int64(r.Revision), int64(r.AppliedRevision), r.State, r.Backend,
			r.ContractVersion, r.CreatedAt, r.UpdatedAt, r.ExpiresAt, shared,
		); err != nil {
			return fmt.Errorf("insert sandbox lease %s: %w", r.LeaseID, err)
		}
	}
	if _, err := tx.Exec(`
INSERT INTO meta (key, value) VALUES (?, ?)
ON CONFLICT(key) DO UPDATE SET value=excluded.value`,
		sandboxLeaseRevisionMetaKey, strconv.FormatUint(revision, 10)); err != nil {
		return fmt.Errorf("write sandbox lease revision: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit sandbox leases: %w", err)
	}
	return nil
}

var _ store.SandboxLeaseRepo = (*DB)(nil)
