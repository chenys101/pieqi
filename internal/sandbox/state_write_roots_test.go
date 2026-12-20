package sandbox

import (
	"os"
	"path/filepath"
	"testing"
)

func TestTaskStateWriteRoots_OptionBAllowlistAndPrecreate(t *testing.T) {
	dataRoot := t.TempDir()
	roots, err := TaskStateWriteRoots(dataRoot, "task-1", 2)
	if err != nil {
		t.Fatalf("TaskStateWriteRoots: %v", err)
	}
	privateRoot, err := filepath.Abs(TaskPrivateRoot(dataRoot, "task-1", 2))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		filepath.Join(privateRoot, "home", ".codebuddy", "projects"),
		filepath.Join(privateRoot, "tmp"),
	}
	if len(roots) != len(want) {
		t.Fatalf("roots=%v want %v", roots, want)
	}
	for i := range want {
		if !filepath.IsAbs(roots[i]) || filepath.Clean(roots[i]) != filepath.Clean(want[i]) {
			t.Fatalf("root[%d]=%q want %q", i, roots[i], want[i])
		}
		st, err := os.Stat(roots[i])
		if err != nil || !st.IsDir() {
			t.Fatalf("root[%d] not precreated dir: %v", i, err)
		}
	}
	// 最小写面：绝不授写整个私有根、.codebuddy 父目录或只读副本所在路径。
	for _, r := range roots {
		clean := filepath.Clean(r)
		if clean == filepath.Clean(privateRoot) || clean == filepath.Join(privateRoot, "home", ".codebuddy") {
			t.Fatalf("write root too broad: %q", r)
		}
		for _, forbidden := range []string{"models.json", "settings.json", "auth", "gitconfig"} {
			if filepath.Base(clean) == forbidden {
				t.Fatalf("write root must not include readonly config %q", r)
			}
		}
	}
	// 幂等 + attempt 0 归一到 1。
	again, err := TaskStateWriteRoots(dataRoot, "task-1", 2)
	if err != nil || len(again) != 2 || again[0] != roots[0] {
		t.Fatalf("idempotent roots=%v err=%v", again, err)
	}
	a0, err := TaskStateWriteRoots(dataRoot, "task-1", 0)
	if err != nil {
		t.Fatalf("attempt 0: %v", err)
	}
	private1, _ := filepath.Abs(TaskPrivateRoot(dataRoot, "task-1", 1))
	if !filepath.HasPrefix(filepath.Clean(a0[0]), filepath.Clean(private1)) {
		t.Fatalf("attempt 0 root=%q want under %q", a0[0], private1)
	}
}

func TestTaskStateWriteRoots_InvalidAndSanitizedTaskID(t *testing.T) {
	if _, err := TaskStateWriteRoots("", "t", 1); err == nil {
		t.Fatal("empty dataRoot must fail")
	}
	if _, err := TaskStateWriteRoots(t.TempDir(), "  ", 1); err == nil {
		t.Fatal("empty taskID must fail")
	}
	dataRoot := t.TempDir()
	roots, err := TaskStateWriteRoots(dataRoot, "../evil/../task", 1)
	if err != nil {
		t.Fatalf("sanitized task id: %v", err)
	}
	absRoot, _ := filepath.Abs(dataRoot)
	for _, r := range roots {
		rel, err := filepath.Rel(absRoot, r)
		if err != nil || rel == ".." || filepath.IsAbs(rel) || len(rel) >= 3 && rel[:2] == ".." {
			t.Fatalf("root escapes dataRoot: root=%q rel=%q err=%v", r, rel, err)
		}
	}
}
