package sandbox

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestSandboxExecCommandsUseExechide 守护所有沙箱生产子进程调用都经 exechide.Command
// 打上 HideWindow + CREATE_NO_WINDOW，避免 Windows 上后台 git/srt-win/icacls 闪黑窗。
func TestSandboxExecCommandsUseExechide(t *testing.T) {
	wantSites := map[string]int{
		"acl.go":               1,
		"forbidden.go":         1,
		"fshelper_process.go":  1,
		"g3c_probe_windows.go": 1,
		"git_hygiene.go":       1,
		"paths.go":             1,
		"setup_windows.go":     1,
		"w2.go":                1,
	}
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]int{}
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, name, src, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		type cmdSite struct {
			varName string
			pos     token.Pos
		}
		var sites []cmdSite
		hiddenPos := map[string][]token.Pos{}
		ast.Inspect(file, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.AssignStmt:
				for i, rhs := range x.Rhs {
					if !isExecCommandContext(rhs) {
						continue
					}
					if i >= len(x.Lhs) {
						continue
					}
					id, ok := x.Lhs[i].(*ast.Ident)
					if !ok {
						continue
					}
					sites = append(sites, cmdSite{varName: id.Name, pos: rhs.Pos()})
				}
			case *ast.CallExpr:
				sel, ok := x.Fun.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				pkg, ok := sel.X.(*ast.Ident)
				if !ok || pkg.Name != "exechide" || sel.Sel.Name != "Command" || len(x.Args) != 1 {
					return true
				}
				if id, ok := x.Args[0].(*ast.Ident); ok {
					hiddenPos[id.Name] = append(hiddenPos[id.Name], x.Pos())
				}
			}
			return true
		})
		if len(sites) == 0 {
			continue
		}
		for _, site := range sites {
			wrapped := false
			for _, pos := range hiddenPos[site.varName] {
				if pos > site.pos {
					wrapped = true
					break
				}
			}
			if !wrapped {
				t.Fatalf("%s: exec.CommandContext assigned to %q is not followed by exechide.Command(%s)", name, site.varName, site.varName)
			}
			found[name]++
		}
	}
	for name, want := range wantSites {
		if found[name] != want {
			t.Fatalf("%s: wrapped exec sites=%d want %d", name, found[name], want)
		}
	}
}

func isExecCommandContext(expr ast.Expr) bool {
	call, ok := expr.(*ast.CallExpr)
	if !ok {
		return false
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "CommandContext" {
		return false
	}
	pkg, ok := sel.X.(*ast.Ident)
	return ok && pkg.Name == "exec"
}
