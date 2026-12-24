// Package noleak is the go/analysis check of CONFIDENTIALITY.md §3.1: the real
// value of a secret.* taken outside the authorized packages, a name made out of
// the text of another, and a string named like a path or a credential.
package noleak

import (
	"go/ast"
	"go/token"
	"go/types"
	"regexp"
	"strings"

	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/analysis/passes/inspect"
	"golang.org/x/tools/go/ast/inspector"
	"golang.org/x/tools/go/types/typeutil"
)

const module = "github.com/colligo-go/colligo/"

var Analyzer = &analysis.Analyzer{
	Name:     "noleak",
	Doc:      "bans raw string where the domain requires secret.*, and real-value access outside the authorized packages",
	Requires: []*analysis.Analyzer{inspect.Analyzer},
	Run:      run,
}

var (
	suspectName = regexp.MustCompile(`(?i)(path|url|uri|file|name|token|secret|key)`)
	readsText   = regexp.MustCompile(`^(strings|path/filepath)\.`)
)

func allowedToReveal(pkgPath string) bool {
	switch strings.TrimPrefix(pkgPath, module) {
	case "internal/fsaccess", "internal/fsfake", "transport":
		return true
	}
	return false
}

func allowedPathAsText(pkgPath string) bool {
	switch strings.TrimPrefix(pkgPath, module) {
	case "secret", "internal/store", "internal/format":
		return true
	}
	return allowedToReveal(pkgPath)
}

func comparesDocumentText(pkgPath string) bool {
	return strings.TrimPrefix(pkgPath, module) == "internal/lockfile"
}

func exemptFromStringCheck(pkgPath string) bool {
	inner := strings.TrimPrefix(pkgPath, module)
	return allowedToReveal(pkgPath) ||
		inner == "internal/noleak" ||
		strings.HasPrefix(inner, "source/") ||
		strings.Contains("/"+inner, "/cmd/")
}

func isTestFile(pass *analysis.Pass, pos ast.Node) bool {
	return strings.HasSuffix(pass.Fset.Position(pos.Pos()).Filename, "_test.go")
}

func run(pass *analysis.Pass) (any, error) {
	insp := pass.ResultOf[inspect.Analyzer].(*inspector.Inspector)
	pkgPath := pass.Pkg.Path()

	if !allowedToReveal(pkgPath) {
		insp.Preorder([]ast.Node{(*ast.CallExpr)(nil)}, func(n ast.Node) {
			call := n.(*ast.CallExpr)
			if isTestFile(pass, call) {
				return
			}
			if name, ok := givesPathAsText(pass, call); ok {
				if !allowedPathAsText(pkgPath) {
					pass.Reportf(call.Pos(), "fsaccess.%s gives a path as text, for secret, internal/store and internal/format alone: use the methods of secret.Name, which keep it restricted", name)
				}
				return
			}
			if shown, ok := namedAfterText(pass, call); ok {
				pass.Reportf(call.Pos(), "a name made from what %s prints, which is not its path when it is restricted: use the methods of secret.Name", shown)
			}
			switch fn := call.Fun.(type) {
			case *ast.SelectorExpr:
				if fn.Sel.Name == "Raw" || fn.Sel.Name == "Reveal" {
					pass.Reportf(call.Pos(), "call to %s.%s outside internal/fsaccess or transport/: a secret.* real value can't leave the authorized package", receiverName(fn.X), fn.Sel.Name)
				}
			case *ast.Ident:
				if fn.Name == "Reveal" {
					pass.Reportf(call.Pos(), "call to %s outside internal/fsaccess or transport/: a secret.* real value can't leave the authorized package", fn.Name)
				}
			}
		})
		insp.WithStack([]ast.Node{(*ast.SelectorExpr)(nil)}, func(n ast.Node, push bool, stack []ast.Node) bool {
			sel := n.(*ast.SelectorExpr)
			if push && !isTestFile(pass, sel) && keepsAccessor(pass, sel, stack[len(stack)-2]) {
				pass.Reportf(sel.Pos(), "%s.%s is kept as a value: hand it only to a function of internal/fsaccess or transport/", receiverName(sel.X), sel.Sel.Name)
			}
			return true
		})
	}

	if !comparesDocumentText(pkgPath) {
		insp.Preorder([]ast.Node{(*ast.BinaryExpr)(nil), (*ast.IndexExpr)(nil), (*ast.SwitchStmt)(nil), (*ast.CallExpr)(nil)}, func(n ast.Node) {
			if isTestFile(pass, n) {
				return
			}
			for _, decided := range decidedOn(pass, n) {
				if shown, ok := textOfName(pass, decided); ok {
					pass.Reportf(decided.Pos(), "a decision on what %s prints, which is not its path when it is restricted: ask fsaccess, as in KeyOf, or use the methods of secret.Name", shown)
				}
			}
		})
	}

	if !exemptFromStringCheck(pkgPath) {
		insp.Preorder([]ast.Node{(*ast.Field)(nil)}, func(n ast.Node) {
			field := n.(*ast.Field)
			if len(field.Names) == 0 || isTestFile(pass, field) {
				return
			}
			t := pass.TypesInfo.TypeOf(field.Type)
			if t == nil || !types.Identical(t, types.Typ[types.String]) {
				return
			}
			for _, name := range field.Names {
				if suspectName.MatchString(name.Name) {
					pass.Reportf(name.Pos(), "field/parameter %q is a raw string where the domain requires secret.Name, secret.Endpoint or secret.Secret", name.Name)
				}
			}
		})
	}

	return nil, nil
}

func givesPathAsText(pass *analysis.Pass, call *ast.CallExpr) (string, bool) {
	fn := typeutil.StaticCallee(pass.TypesInfo, call)
	if fn == nil || !strings.HasPrefix(fn.FullName(), module+"internal/fsaccess.") {
		return "", false
	}
	results := fn.Signature().Results()
	return fn.Name(), results.Len() > 0 && types.Identical(results.At(0).Type(), types.Typ[types.String])
}

func namedAfterText(pass *analysis.Pass, call *ast.CallExpr) (shown string, found bool) {
	fn := typeutil.StaticCallee(pass.TypesInfo, call)
	if fn == nil || fn.FullName() != module+"secret.NewName" {
		return "", false
	}
	return textOfName(pass, call.Args[0])
}

func decidedOn(pass *analysis.Pass, n ast.Node) []ast.Expr {
	switch n := n.(type) {
	case *ast.BinaryExpr:
		if n.Op == token.EQL || n.Op == token.NEQ {
			return []ast.Expr{n.X, n.Y}
		}
	case *ast.IndexExpr:
		return []ast.Expr{n.Index}
	case *ast.SwitchStmt:
		if n.Tag != nil {
			return []ast.Expr{n.Tag}
		}
	case *ast.CallExpr:
		if fn := typeutil.StaticCallee(pass.TypesInfo, n); fn != nil && readsText.MatchString(fn.FullName()) {
			return n.Args
		}
	}
	return nil
}

func textOfName(pass *analysis.Pass, e ast.Expr) (shown string, found bool) {
	ast.Inspect(e, func(n ast.Node) bool {
		inner, ok := n.(*ast.CallExpr)
		if !ok || found {
			return !found
		}
		if text := typeutil.StaticCallee(pass.TypesInfo, inner); text != nil && text.FullName() == "("+module+"secret.Name).String" {
			shown, found = receiverName(inner.Fun.(*ast.SelectorExpr).X), true
		}
		return !found
	})
	return shown, found
}

func keepsAccessor(pass *analysis.Pass, sel *ast.SelectorExpr, parent ast.Node) bool {
	if sel.Sel.Name != "Raw" && sel.Sel.Name != "Reveal" {
		return false
	}
	if chosen := pass.TypesInfo.Selections[sel]; chosen == nil || chosen.Kind() != types.MethodVal {
		return false
	}
	call, ok := parent.(*ast.CallExpr)
	if !ok {
		return true
	}
	if call.Fun == sel {
		return false
	}
	callee := typeutil.Callee(pass.TypesInfo, call)
	return callee == nil || callee.Pkg() == nil || !allowedToReveal(callee.Pkg().Path())
}

func receiverName(e ast.Expr) string {
	if id, ok := e.(*ast.Ident); ok {
		return id.Name
	}
	return "value"
}
