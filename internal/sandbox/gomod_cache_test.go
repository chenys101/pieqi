package sandbox

import (
	"os"
	"path/filepath"
	"testing"
)

func TestResolveHostGoModCache(t *testing.T) {
	base := t.TempDir()
	explicit := filepath.Join(base, "explicit-mod")
	gopath := filepath.Join(base, "gopath")
	home := filepath.Join(base, "home")

	cases := []struct {
		name string
		env  []string
		want string
	}{
		{"GOMODCACHE wins", []string{"GOMODCACHE=" + explicit, "GOPATH=" + gopath, "USERPROFILE=" + home}, explicit},
		{"GOPATH fallback", []string{"GOPATH=" + gopath, "USERPROFILE=" + home}, filepath.Join(gopath, "pkg", "mod")},
		{"USERPROFILE fallback", []string{"USERPROFILE=" + home}, filepath.Join(home, "go", "pkg", "mod")},
		{"HOME fallback", []string{"HOME=" + home}, filepath.Join(home, "go", "pkg", "mod")},
		{"none", []string{"PATH=C:\\tools"}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ResolveHostGoModCache(tc.env)
			if tc.want == "" {
				if got != "" {
					t.Fatalf("ResolveHostGoModCache=%q, want empty", got)
				}
				return
			}
			if !sameCleanPath(got, tc.want) {
				t.Fatalf("ResolveHostGoModCache=%q, want %q", got, tc.want)
			}
		})
	}
}

func TestResolveExistingHostGoModCacheFailClosed(t *testing.T) {
	base := t.TempDir()
	modDir := filepath.Join(base, "mod")
	if err := os.MkdirAll(modDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := ResolveExistingHostGoModCache([]string{"GOMODCACHE=" + modDir}); !sameCleanPath(got, modDir) {
		t.Fatalf("existing cache=%q, want %q", got, modDir)
	}

	missing := filepath.Join(base, "missing-mod")
	if got := ResolveExistingHostGoModCache([]string{"GOMODCACHE=" + missing}); got != "" {
		t.Fatalf("missing cache=%q, want empty (fail-closed)", got)
	}

	file := filepath.Join(base, "mod-file")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := ResolveExistingHostGoModCache([]string{"GOMODCACHE=" + file}); got != "" {
		t.Fatalf("file cache=%q, want empty (fail-closed)", got)
	}
	if got := ResolveExistingHostGoModCache([]string{"PATH=C:\\tools"}); got != "" {
		t.Fatalf("no env cache=%q, want empty", got)
	}
}

func TestDefaultPathSpecs_GoModIsReadOnly(t *testing.T) {
	for _, spec := range DefaultPathSpecs() {
		if spec.Key != "go_mod" {
			continue
		}
		if spec.Mode != "r" {
			t.Fatalf("go_mod mode=%q, want r", spec.Mode)
		}
		return
	}
	t.Fatal("go_mod spec missing")
}
