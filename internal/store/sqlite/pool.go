package sqlite

import (
	"fmt"

	"pieqi/internal/store"
)

var _ store.SandboxPoolRepo = (*DB)(nil)

// ListSandboxPoolLeases 读取全部预热池 Lease 行（按创建时间、LeaseID 升序）。
func (s *DB) ListSandboxPoolLeases() ([]store.SandboxPoolLeaseRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil, fmt.Errorf("list sandbox pool leases: store closed")
	}
	rows, err := s.db.Query(`
SELECT lease_id, state, pool_key, owner_kind, owner_id, task_id,
       project_path, worktree_path, private_root, generation, attempt, err,
       created_at, updated_at, expires_at
FROM sandbox_pool_leases
ORDER BY created_at, lease_id`)
	if err != nil {
		return nil, fmt.Errorf("query sandbox pool leases: %w", err)
	}
	defer rows.Close()
	var out []store.SandboxPoolLeaseRow
	for rows.Next() {
		var r store.SandboxPoolLeaseRow
		var gen int64
		if err := rows.Scan(
			&r.LeaseID, &r.State, &r.PoolKey, &r.OwnerKind, &r.OwnerID, &r.TaskID,
			&r.ProjectPath, &r.WorktreePath, &r.PrivateRoot, &gen, &r.Attempt, &r.Err,
			&r.CreatedAt, &r.UpdatedAt, &r.ExpiresAt,
		); err != nil {
			return nil, fmt.Errorf("scan sandbox pool lease: %w", err)
		}
		if gen < 0 {
			return nil, fmt.Errorf("sandbox pool lease %s has negative generation", r.LeaseID)
		}
		r.Generation = uint64(gen)
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate sandbox pool leases: %w", err)
	}
	return out, nil
}

// InsertSandboxPoolLease 插入新 Lease（重复 LeaseID 返回错误，不覆盖）。
func (s *DB) InsertSandboxPoolLease(row store.SandboxPoolLeaseRow) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return fmt.Errorf("insert sandbox pool lease: store closed")
	}
	if row.Generation > uint64(1<<62) {
		return fmt.Errorf("insert sandbox pool lease %s: generation out of range", row.LeaseID)
	}
	_, err := s.db.Exec(`
INSERT INTO sandbox_pool_leases (
  lease_id, state, pool_key, owner_kind, owner_id, task_id,
  project_path, worktree_path, private_root, generation, attempt, err,
  created_at, updated_at, expires_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		row.LeaseID, row.State, row.PoolKey, row.OwnerKind, row.OwnerID, row.TaskID,
		row.ProjectPath, row.WorktreePath, row.PrivateRoot, int64(row.Generation), row.Attempt, row.Err,
		row.CreatedAt, row.UpdatedAt, row.ExpiresAt)
	if err != nil {
		return fmt.Errorf("insert sandbox pool lease %s: %w", row.LeaseID, err)
	}
	return nil
}

// UpdateSandboxPoolLeaseCAS 期望 state+generation 匹配才覆写整行。
func (s *DB) UpdateSandboxPoolLeaseCAS(row store.SandboxPoolLeaseRow, fromState string, fromGeneration uint64) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return false, fmt.Errorf("update sandbox pool lease: store closed")
	}
	if row.Generation > uint64(1<<62) || fromGeneration > uint64(1<<62) {
		return false, fmt.Errorf("update sandbox pool lease %s: generation out of range", row.LeaseID)
	}
	res, err := s.db.Exec(`
UPDATE sandbox_pool_leases SET
  state = ?, pool_key = ?, owner_kind = ?, owner_id = ?, task_id = ?,
  project_path = ?, worktree_path = ?, private_root = ?, generation = ?, attempt = ?, err = ?,
  created_at = ?, updated_at = ?, expires_at = ?
WHERE lease_id = ? AND state = ? AND generation = ?`,
		row.State, row.PoolKey, row.OwnerKind, row.OwnerID, row.TaskID,
		row.ProjectPath, row.WorktreePath, row.PrivateRoot, int64(row.Generation), row.Attempt, row.Err,
		row.CreatedAt, row.UpdatedAt, row.ExpiresAt,
		row.LeaseID, fromState, int64(fromGeneration))
	if err != nil {
		return false, fmt.Errorf("update sandbox pool lease %s: %w", row.LeaseID, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("update sandbox pool lease %s rows: %w", row.LeaseID, err)
	}
	return n == 1, nil
}

// DeleteSandboxPoolLease 删除已终结的 Lease 行（只做存储删除；状态约束由上层保证）。
func (s *DB) DeleteSandboxPoolLease(leaseID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return fmt.Errorf("delete sandbox pool lease: store closed")
	}
	if _, err := s.db.Exec(`DELETE FROM sandbox_pool_leases WHERE lease_id = ?`, leaseID); err != nil {
		return fmt.Errorf("delete sandbox pool lease %s: %w", leaseID, err)
	}
	return nil
}
