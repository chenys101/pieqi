//go:build windows

package core

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"pieqi/internal/model"
	"pieqi/internal/sandbox"
)

// TestSandboxFSProvider_DefaultRestrictedTokenLaunch 默认 TokenFactory（per-Attempt 受限令牌）
// 启动真实 fs-helper 子进程并完成写入；证明修复后生产默认路径在非提权账户下可用且未回退宿主令牌。
func TestSandboxFSProvider_DefaultRestrictedTokenLaunch(t *testing.T) {
	work := t.TempDir()
	task := sandboxProviderTask("t-restricted", work)
	p := NewSandboxFSProvider(context.Background(), SandboxFSProviderConfig{
		HelperExe:   os.Args[0],
		HelperArgs:  testHelperProcessArgs(),
		HostEnv:     append([]string(nil), os.Environ()...),
		CallTimeout: 15 * time.Second,
		PlanFor: func(tk *model.Task) (sandbox.LeasePlan, error) {
			return coreFSPlan(tk.ID, tk.EffectiveAttempt(), tk.WorktreePath), nil
		},
	})
	t.Cleanup(p.Close)
	tf, err := p.TaskFilesystemFor(task)
	if err != nil || tf == nil {
		t.Fatalf("default restricted token helper start: fs=%v err=%v", tf, err)
	}
	if !tf.IsFsHelperBacked() || tf.HelperPID() <= 0 {
		t.Fatalf("helper not running: backed=%v pid=%d", tf.IsFsHelperBacked(), tf.HelperPID())
	}
	target := filepath.Join(work, "restricted-helper.txt")
	if _, err := tf.WriteFile(context.Background(), target, []byte("restricted-ok")); err != nil {
		t.Fatalf("write via restricted helper: %v", err)
	}
	b, err := os.ReadFile(target)
	if err != nil || string(b) != "restricted-ok" {
		t.Fatalf("target content=%q err=%v", string(b), err)
	}
}
