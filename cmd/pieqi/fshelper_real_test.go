package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"pieqi/internal/sandbox"
)

// TestRealPieqiFsHelperSubprocess 显式构建并启动真实 `pieqi fs-helper` 子进程（M3-4 G7
// 进程边界证据）：临时 web/dist 占位仅在缺失时创建并在测试结束清理。
func TestRealPieqiFsHelperSubprocess(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping real binary build in short mode")
	}
	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	distDir := filepath.Join(repoRoot, "web", "dist")
	indexPath := filepath.Join(distDir, "index.html")
	if _, statErr := os.Stat(indexPath); os.IsNotExist(statErr) {
		if mkErr := os.MkdirAll(distDir, 0o755); mkErr != nil {
			t.Fatal(mkErr)
		}
		if wrErr := os.WriteFile(indexPath, []byte("<!doctype html><html><body>placeholder</body></html>"), 0o644); wrErr != nil {
			t.Fatal(wrErr)
		}
		t.Cleanup(func() { _ = os.RemoveAll(distDir) })
	}
	binName := "pieqi-helper-test"
	if runtime.GOOS == "windows" {
		binName += ".exe"
	}
	bin := filepath.Join(t.TempDir(), binName)
	build := exec.Command("go", "build", "-o", bin, "./cmd/pieqi")
	build.Dir = repoRoot
	if out, berr := build.CombinedOutput(); berr != nil {
		t.Fatalf("build pieqi: %v\n%s", berr, out)
	}

	base := t.TempDir()
	work := filepath.Join(base, "work")
	outside := filepath.Join(base, "outside")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	plan := sandbox.LeasePlan{Revision: 1, Grants: []sandbox.LeaseGrant{{
		LeaseID: "lease-write", TaskID: "t-cli", Attempt: 1, Principal: sandbox.AttemptPrincipal("t-cli", 1),
		Resource: sandbox.Resource{Kind: "path", Value: work}, Operation: sandbox.OperationWrite, PolicyVersion: "v5",
	}}}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	tf, err := sandbox.StartFsHelperTaskFilesystem(ctx, sandbox.FsHelperTaskFilesystemOptions{
		TaskFilesystemOptions: sandbox.TaskFilesystemOptions{Plan: plan, TaskID: "t-cli", Attempt: 1},
		Exe:                   bin,
		Args:                  []string{"fs-helper"},
		HostEnv:               append([]string(nil), os.Environ()...),
		CallTimeout:           15 * time.Second,
	})
	if err != nil {
		t.Fatalf("start real pieqi fs-helper: %v", err)
	}
	defer func() { _ = tf.Close() }()
	if tf.HelperPID() <= 0 {
		t.Fatalf("real pieqi fs-helper pid=%d, want >0", tf.HelperPID())
	}
	target := filepath.Join(work, "cli.txt")
	if _, err := tf.WriteFile(ctx, target, []byte("from-real-pieqi-fs-helper")); err != nil {
		t.Fatalf("write via real pieqi fs-helper: %v", err)
	}
	if b, err := os.ReadFile(target); err != nil || string(b) != "from-real-pieqi-fs-helper" {
		t.Fatalf("target content=%q err=%v", string(b), err)
	}
	outsideFile := filepath.Join(outside, "x.txt")
	if _, err := tf.WriteFile(ctx, outsideFile, []byte("x")); !sandbox.IsFsRejectionCode(err, sandbox.FsCodeOutOfLease) {
		t.Fatalf("outside write err=%v, want %s", err, sandbox.FsCodeOutOfLease)
	}
	if _, err := os.Stat(outsideFile); !os.IsNotExist(err) {
		t.Fatalf("outside file created: %v", err)
	}
}
