//go:build windows

package sandbox

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
)

func TestTaskFilesystem_ReadFileSameHandleWindows(t *testing.T) {
	base := t.TempDir()
	work := filepath.Join(base, "work")
	privateRoot := filepath.Join(base, "private")
	if err := ensureTestDir(work); err != nil {
		t.Fatal(err)
	}
	tf, okFile, secretFile, privateRoot := newReadTestTaskFS(t, work, privateRoot)

	canonical, data, err := tf.ReadFile(context.Background(), okFile)
	if err != nil {
		t.Fatalf("ReadFile ok.txt: %v", err)
	}
	if !sameResolvedPath(canonical, okFile) || string(data) != "hello" {
		t.Fatalf("ReadFile canonical=%q data=%q", canonical, string(data))
	}
	// 私有读取根同样可用同句柄读。
	_, data, err = tf.ReadFile(context.Background(), filepath.Join(privateRoot, "memory.md"))
	if err != nil || string(data) != "private" {
		t.Fatalf("ReadFile private root data=%q err=%v", string(data), err)
	}
	// SecretDeny 拒绝发生在打开句柄之前（返回结构化 *FsRejection）。
	_, _, err = tf.ReadFile(context.Background(), secretFile)
	var rej *FsRejection
	if !errors.As(err, &rej) || rej.Code != ReasonSecretDenied {
		t.Fatalf("ReadFile secret err=%v want *FsRejection %s", err, ReasonSecretDenied)
	}
	// 越界路径拒绝。
	outside := filepath.Join(base, "outside.txt")
	if err := writeTestFile(outside, "outside"); err != nil {
		t.Fatal(err)
	}
	_, _, err = tf.ReadFile(context.Background(), outside)
	rej = nil
	if !errors.As(err, &rej) || rej.Code != FsCodeOutOfLease {
		t.Fatalf("ReadFile outside err=%v want *FsRejection %s", err, FsCodeOutOfLease)
	}
	// 已取消上下文 fail-closed。
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := tf.ReadFile(ctx, okFile); err == nil {
		t.Fatal("ReadFile canceled context must fail")
	}
}
