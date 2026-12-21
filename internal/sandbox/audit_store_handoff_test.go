package sandbox

import (
	"errors"
	"testing"
	"time"
)

// 回归：自重启交接时旧实例先让出审计库独占写者锁，新实例才能打开审计库；
// 新实例失败关闭后，旧实例可重新取回锁继续服务。
func TestAuditStore_WriterLockHandoff(t *testing.T) {
	dir := t.TempDir()
	s := openTestAuditStore(t, AuditStoreOptions{Dir: dir, BusyTimeout: 500 * time.Millisecond})

	if err := s.ReleaseWriterLockForHandoff(); err != nil {
		t.Fatalf("ReleaseWriterLockForHandoff: %v", err)
	}
	// 幂等：未持锁时再次释放无副作用。
	if err := s.ReleaseWriterLockForHandoff(); err != nil {
		t.Fatalf("ReleaseWriterLockForHandoff (idempotent): %v", err)
	}

	s2, err := OpenAuditStore(AuditStoreOptions{Dir: dir, BusyTimeout: time.Second})
	if err != nil {
		t.Fatalf("replacement OpenAuditStore after release: %v", err)
	}
	// 新实例持锁期间，旧实例重取必须被拒（单写者不变量仍成立）。
	if err := s.ReacquireWriterLockAfterFailedHandoff(); !errors.Is(err, ErrAuditStoreLocked) {
		t.Fatalf("ReacquireWriterLockAfterFailedHandoff while held err=%v, want ErrAuditStoreLocked", err)
	}
	if err := s2.Close(); err != nil {
		t.Fatalf("replacement Close: %v", err)
	}
	if err := s.ReacquireWriterLockAfterFailedHandoff(); err != nil {
		t.Fatalf("ReacquireWriterLockAfterFailedHandoff after failed handoff: %v", err)
	}
	// 幂等：已持锁时重取 no-op。
	if err := s.ReacquireWriterLockAfterFailedHandoff(); err != nil {
		t.Fatalf("ReacquireWriterLockAfterFailedHandoff (idempotent): %v", err)
	}
	// 重取后同目录再次打开仍被单写者锁拒绝。
	if _, err := OpenAuditStore(AuditStoreOptions{Dir: dir}); !errors.Is(err, ErrAuditStoreLocked) {
		t.Fatalf("second open after reacquire err=%v, want ErrAuditStoreLocked", err)
	}
}
