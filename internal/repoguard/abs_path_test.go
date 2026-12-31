package repoguard

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// 绝对路径静态扫描（P5）：
//   - 只扫 Go AST 的字符串字面量（注释天然不进入 AST，不误杀注释里的示例路径）；
//   - 排除 _test.go、internal/a1fixture（夹具占位）、testdata、本包自测夹具；
//   - 存量命中必须在 scripts/abs-path-waivers.json 显式豁免（file + reason），
//     新增命中直接 FAIL，不靠改无关代码绕过。
//
// 路径一律运行时解析：仓库根从 go.mod 向上定位，不写死盘符/用户名/home。

var (
	// Windows 盘符绝对路径（前置非字母数字，避开 http:// 之类的 scheme）
	winAbsRe = regexp.MustCompile(`(^|[^A-Za-z0-9_])[A-Za-z]:[\\/]`)
	// Unix home 绝对路径
	unixHomeRe = regexp.MustCompile(`/(Users|home)/[A-Za-z0-9_.-]+`)
)

type absWaivers struct {
	Go []struct {
		File   string `json:"file"`
		Reason string `json:"reason"`
	} `json:"go"`
}

func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("未找到 go.mod，无法定位仓库根")
		}
		dir = parent
	}
}

func loadGoWaivers(t *testing.T, root string) map[string]string {
	t.Helper()
	path := filepath.Join(root, "scripts", "abs-path-waivers.json")
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]string{}
		}
		t.Fatal(err)
	}
	var w absWaivers
	if err := json.Unmarshal(data, &w); err != nil {
		t.Fatalf("解析 %s 失败: %v", path, err)
	}
	out := map[string]string{}
	for _, e := range w.Go {
		if strings.TrimSpace(e.File) == "" || strings.TrimSpace(e.Reason) == "" {
			t.Fatalf("waiver 条目缺 file/reason: %+v", e)
		}
		out[filepath.ToSlash(e.File)] = e.Reason
	}
	return out
}

func skipGoDir(rel string) bool {
	rel = filepath.ToSlash(rel)
	if rel == "internal/a1fixture" || rel == "internal/repoguard" {
		return true
	}
	return strings.HasPrefix(rel, "internal/a1fixture/") ||
		strings.HasPrefix(rel, "internal/repoguard/") ||
		strings.HasSuffix(rel, "/testdata") ||
		strings.Contains(rel, "/testdata/")
}

func TestNoHardcodedAbsolutePathsInGo(t *testing.T) {
	root := repoRoot(t)
	waivers := loadGoWaivers(t, root)
	fset := token.NewFileSet()
	type hit struct {
		file string
		line int
		text string
	}
	var hits []hit
	for _, top := range []string{"cmd", "internal"} {
		base := filepath.Join(root, top)
		err := filepath.WalkDir(base, func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				rel, _ := filepath.Rel(root, path)
				if skipGoDir(rel) {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			rel, _ := filepath.Rel(root, path)
			rel = filepath.ToSlash(rel)
			if _, ok := waivers[rel]; ok {
				return nil
			}
			f, perr := parser.ParseFile(fset, path, nil, 0)
			if perr != nil {
				return perr
			}
			ast.Inspect(f, func(n ast.Node) bool {
				lit, ok := n.(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					return true
				}
				val, uerr := strconv.Unquote(lit.Value)
				if uerr != nil {
					return true
				}
				if winAbsRe.MatchString(val) || unixHomeRe.MatchString(val) {
					hits = append(hits, hit{file: rel, line: fset.Position(lit.Pos()).Line, text: strings.TrimSpace(lit.Value)})
				}
				return true
			})
			return nil
		})
		if err != nil {
			t.Fatalf("扫描 %s 失败: %v", top, err)
		}
	}
	for _, h := range hits {
		t.Logf("存量命中（未豁免）: %s:%d %s", h.file, h.line, h.text)
	}
	if len(hits) > 0 {
		t.Fatalf("发现 %d 处 Go 字符串字面量硬编码绝对路径；请运行时解析路径，或在 scripts/abs-path-waivers.json 显式豁免", len(hits))
	}
}
