package store

// SandboxPoolLeaseRow 是预热租约池表 sandbox_pool_leases 的一行（Phase 2，默认关闭）。
//
// 约定（与 core/sandbox_pool.go 对齐）：
//   - LeaseID 未来直接作为认领任务的 TaskID（leaseID=taskID），不另建隐藏 task；
//   - 状态迁移一律走 CAS（UpdateSandboxPoolLeaseCAS：期望 state + 期望 generation），
//     返回 false 表示被并发写或启动对账改写，由调用方 fail-closed 丢弃该 Lease；
//   - 时间列为 RFC3339Nano UTC 字符串；空串表示无截止/零值；
//   - PoolKey 为 SandboxPoolKey 的 JSON 编码（匹配键与安全指纹）。
type SandboxPoolLeaseRow struct {
	LeaseID      string
	State        string
	PoolKey      string
	OwnerKind    string
	OwnerID      string
	TaskID       string
	ProjectPath  string
	WorktreePath string
	PrivateRoot  string
	Generation   uint64
	Attempt      int
	Err          string
	CreatedAt    string
	UpdatedAt    string
	ExpiresAt    string
}

// SandboxPoolRepo 预热租约池持久化接口（SQLite pieqi.db 的 sandbox_pool_leases 表）。
//
// 不并入 Store 接口：旧测试 fake Store 无需实现；生产由 TaskStore.SandboxPoolRepo()
// 类型断言底层实现提供，nil 即池功能不可用（feature flag 默认关闭不影响现有路径）。
type SandboxPoolRepo interface {
	ListSandboxPoolLeases() ([]SandboxPoolLeaseRow, error)
	// InsertSandboxPoolLease 插入新 Lease；LeaseID 重复必须返回错误（不静默覆盖）。
	InsertSandboxPoolLease(row SandboxPoolLeaseRow) error
	// UpdateSandboxPoolLeaseCAS 仅当当前行 state==fromState && generation==fromGeneration
	// 时用 row 覆写并返回 true；否则返回 false,nil（调用方按 CAS 冲突处理）。
	UpdateSandboxPoolLeaseCAS(row SandboxPoolLeaseRow, fromState string, fromGeneration uint64) (bool, error)
	DeleteSandboxPoolLease(leaseID string) error
}
