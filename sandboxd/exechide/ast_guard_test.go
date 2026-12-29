package exechide

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestSandboxdExecCommandsUseExechide 保证 sandboxd 内每个裸 exec.Command /
// exec.CommandContext 赋值后紧跟 exechide.Command(<var>)，避免无控制台父进程
// 下反复唤起可见控制台窗口。
func TestSandboxdExecCommandsUseExechide(t *testing.T) {
	wantSites := map[string]int{
		"doctor/real.go":                1,
		"doctor/real_fshelper.go":       1,
		"doctor/winsta_exec_windows.go": 1,
		"trust/sid_discover.go":         1,
	}
	gotSites := map[string]int{}
	fset := token.NewFileSet()
	root := ".."
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		file, err := parser.ParseFile(fset, path, src, 0)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		ast.Inspect(file, func(n ast.Node) bool {
			stmtList := statementList(n)
			for i, stmt := range stmtList {
				as, ok := stmt.(*ast.AssignStmt)
				if !ok {
					continue
				}
				for rIdx, rhs := range as.Rhs {
					if !isExecCommandCall(rhs) {
						continue
					}
					gotSites[rel]++
					if rIdx >= len(as.Lhs) {
						t.Errorf("%s: exec.Command assignment missing target", fset.Position(as.Pos()))
						continue
					}
					lhs, ok := as.Lhs[rIdx].(*ast.Ident)
					if !ok {
						t.Errorf("%s: exec.Command target is not an identifier", fset.Position(as.Pos()))
						continue
					}
					if i+1 >= len(stmtList) || !isExechideCommandStmt(stmtList[i+1], lhs.Name) {
						t.Errorf("%s: exec.Command(%s) must be immediately followed by exechide.Command(%s)",
							fset.Position(as.Pos()), lhs.Name, lhs.Name)
					}
				}
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatalf("walk sandboxd: %v", err)
	}
	if len(gotSites) != len(wantSites) {
		t.Fatalf("exec.Command sites = %v, want %v", gotSites, wantSites)
	}
	for path, want := range wantSites {
		if gotSites[path] != want {
			t.Fatalf("exec.Command sites = %v, want %v", gotSites, wantSites)
		}
	}
}

func statementList(n ast.Node) []ast.Stmt {
	switch x := n.(type) {
	case *ast.BlockStmt:
		return x.List
	case *ast.CaseClause:
		return x.Body
	case *ast.CommClause:
		return x.Body
	}
	return nil
}

func isExecCommandCall(expr ast.Expr) bool {
	call, ok := expr.(*ast.CallExpr)
	if !ok {
		return false
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	pkg, ok := sel.X.(*ast.Ident)
	if !ok || pkg.Name != "exec" {
		return false
	}
	return sel.Sel.Name == "Command" || sel.Sel.Name == "CommandContext"
}

func isExechideCommandStmt(stmt ast.Stmt, varName string) bool {
	exprStmt, ok := stmt.(*ast.ExprStmt)
	if !ok {
		return false
	}
	call, ok := exprStmt.X.(*ast.CallExpr)
	if !ok || len(call.Args) != 1 {
		return false
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "Command" {
		return false
	}
	pkg, ok := sel.X.(*ast.Ident)
	if !ok || pkg.Name != "exechide" {
		return false
	}
	arg, ok := call.Args[0].(*ast.Ident)
	return ok && arg.Name == varName
}
