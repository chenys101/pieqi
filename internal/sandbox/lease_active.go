package sandbox

// ActiveLeaseSource 可选的活跃租约查询接口（不改变 LeaseManager 既有契约语义）。
type ActiveLeaseSource interface {
	ActiveGrants() []LeaseGrant
}

// ActiveGrants 返回当前活跃租约（只读快照；按创建顺序）。
func (m *MemoryLeaseManager) ActiveGrants() []LeaseGrant {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]LeaseGrant, 0, len(m.order))
	for _, id := range m.order {
		e, ok := m.leases[id]
		if !ok || e.state != LeaseActive {
			continue
		}
		out = append(out, e.grant)
	}
	return out
}
