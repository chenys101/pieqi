package sandbox

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func makeDirJunctionOrSkip(t *testing.T, link, target string) {
	t.Helper()
	if runtime.GOOS != "windows" {
		if err := os.Symlink(target, link); err != nil {
			t.Skipf("symlink unavailable: %v", err)
		}
		t.Cleanup(func() { _ = os.Remove(link) })
		return
	}
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatalf("mkdir target: %v", err)
	}
	out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput()
	if err != nil {
		t.Skipf("mklink /J unavailable: %v (%s)", err, strings.TrimSpace(string(out)))
	}
	t.Cleanup(func() { _ = os.Remove(link) })
}

func TestResolvePath_RejectsUnsafeForms(t *testing.T) {
	base := t.TempDir()
	bs := string(rune(92))
	cases := []struct {
		name string
		path string
		code string
	}{
		{"empty", "", ReasonInvalidPath},
		{"dotdot-leading", "../escape.txt", ReasonPathTraversal},
		{"dotdot-middle", "sub/../../escape.txt", ReasonPathTraversal},
		{"unc", bs + bs + "server" + bs + "share" + bs + "evil.txt", ReasonUNCDevicePath},
		{"unc-forward", "//server/share/evil.txt", ReasonUNCDevicePath},
		{"extended-prefix", bs + bs + "?" + bs + "C:/evil.txt", ReasonUNCDevicePath},
		{"device-prefix", bs + bs + "." + bs + "NUL", ReasonUNCDevicePath},
		{"ads-colon", "file.txt:stream", ReasonColonADS},
		{"drive-relative", "C:relative.txt", ReasonColonADS},
		{"short-name-8-3-dir", "PROGRA~1/evil.txt", ReasonShortName},
		{"short-name-8-3-file", "sub~1.txt", ReasonShortName},
		{"reserved-con", "CON", ReasonReservedDeviceName},
		{"reserved-nul-with-ext", "sub/NUL.txt", ReasonReservedDeviceName},
		{"reserved-com1", "COM1", ReasonReservedDeviceName},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ResolvePath(tc.path, ResolveOptions{BaseDir: base})
			if err == nil {
				t.Fatalf("ResolvePath(%q) = nil, want error code %s", tc.path, tc.code)
			}
			if got := ReasonCode(err); got != tc.code {
				t.Fatalf("ResolvePath(%q) reason=%q, want %q (err=%v)", tc.path, got, tc.code, err)
			}
		})
	}
}

func TestResolvePath_NonexistentAndExisting(t *testing.T) {
	base := t.TempDir()
	work := filepath.Join(base, "work")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(work, "a.txt")
	if err := os.WriteFile(file, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 不存在路径：最近存在祖先 realpath + 规范化后缀。
	res, err := ResolvePath("work/newdir/new.txt", ResolveOptions{BaseDir: base})
	if err != nil {
		t.Fatalf("resolve nonexistent: %v", err)
	}
	if res.Exists {
		t.Fatalf("nonexistent path marked exists: %+v", res)
	}
	realWork, err := resolveExistingRealPath(work)
	if err != nil {
		t.Fatal(err)
	}
	wantCanon := filepath.Join(realWork, "newdir", "new.txt")
	if !sameResolvedPath(res.CanonicalPath, wantCanon) {
		t.Fatalf("canonical=%q, want %q", res.CanonicalPath, wantCanon)
	}
	if res.FileIdentity.Valid {
		t.Fatalf("nonexistent path must not have file identity: %+v", res.FileIdentity)
	}

	// 已存在文件：真实路径 + 身份。
	res, err = ResolvePath(file, ResolveOptions{})
	if err != nil {
		t.Fatalf("resolve existing: %v", err)
	}
	if !res.Exists || res.IsReparse {
		t.Fatalf("existing result=%+v, want exists non-reparse", res)
	}
	if !sameResolvedPath(res.CanonicalPath, file) {
		t.Fatalf("canonical=%q, want %q", res.CanonicalPath, file)
	}
	if runtime.GOOS == "windows" && !res.FileIdentity.Valid {
		t.Fatalf("windows existing file should have identity: %+v", res)
	}

	// 相对路径缺 BaseDir。
	if _, err := ResolvePath("relative.txt", ResolveOptions{}); ReasonCode(err) != ReasonInvalidPath {
		t.Fatalf("relative without base dir err=%v, want invalid_path", err)
	}

	// 把文件当目录继续走。
	if _, err := ResolvePath(file+"/child.txt", ResolveOptions{}); err == nil {
		t.Fatalf("path under regular file must be rejected")
	}
}

func TestResolvePath_JunctionRealTargetAndAuthorization(t *testing.T) {
	base := t.TempDir()
	work := filepath.Join(base, "work")
	outside := filepath.Join(base, "outside")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(secret, []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(work, "linked")
	makeDirJunctionOrSkip(t, link, outside)

	req := filepath.Join(link, "secret.txt")
	if _, err := ResolvePath(req, ResolveOptions{}); ReasonCode(err) != ReasonUnauthorizedReparse {
		t.Fatalf("unauthorized reparse err=%v (code=%q), want %q", err, ReasonCode(err), ReasonUnauthorizedReparse)
	}

	res, err := ResolvePath(req, ResolveOptions{AuthorizedReparsePaths: []string{link}})
	if err != nil {
		t.Fatalf("authorized reparse resolve failed: %v", err)
	}
	if !res.IsReparse || len(res.ReparseAncestors) == 0 {
		t.Fatalf("expected reparse metadata, got %+v", res)
	}
	if !sameResolvedPath(res.CanonicalPath, secret) {
		t.Fatalf("canonical=%q, want real target %q", res.CanonicalPath, secret)
	}
	if !res.Exists {
		t.Fatalf("secret should exist: %+v", res)
	}
	if runtime.GOOS == "windows" && !res.FileIdentity.Valid {
		t.Fatalf("expected valid identity: %+v", res)
	}

	// 不存在后缀走真实祖先。
	missing := filepath.Join(link, "newdir", "new.txt")
	res, err = ResolvePath(missing, ResolveOptions{AuthorizedReparsePaths: []string{link}})
	if err != nil {
		t.Fatalf("authorized missing resolve: %v", err)
	}
	want := filepath.Join(outside, "newdir", "new.txt")
	if !sameResolvedPath(res.CanonicalPath, want) {
		t.Fatalf("canonical=%q, want %q", res.CanonicalPath, want)
	}
}

func TestResolvePath_HardLinkSharesIdentity(t *testing.T) {
	base := t.TempDir()
	target := filepath.Join(base, "target.txt")
	link := filepath.Join(base, "alias.txt")
	if err := os.WriteFile(target, []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(target, link); err != nil {
		t.Skipf("hard link unavailable: %v", err)
	}
	r1, err := ResolvePath(target, ResolveOptions{})
	if err != nil {
		t.Fatal(err)
	}
	r2, err := ResolvePath(link, ResolveOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		t.Skip("file identity not available on non-windows")
	}
	if !r1.FileIdentity.Valid || !r2.FileIdentity.Valid {
		t.Fatalf("identities invalid: %+v %+v", r1.FileIdentity, r2.FileIdentity)
	}
	if !r1.FileIdentity.Same(r2.FileIdentity) {
		t.Fatalf("hard link identities differ: %+v vs %+v", r1.FileIdentity, r2.FileIdentity)
	}
	if sameResolvedPath(r1.CanonicalPath, r2.CanonicalPath) {
		t.Fatalf("canonical paths should differ for hard links: %q", r1.CanonicalPath)
	}
}
