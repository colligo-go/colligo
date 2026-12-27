package archtest

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"
)

const longestGoDoc = 3

func exportedDocs(file *ast.File) map[*ast.CommentGroup]bool {
	docs := map[*ast.CommentGroup]bool{file.Doc: true}
	ast.Inspect(file, func(n ast.Node) bool {
		switch d := n.(type) {
		case *ast.FuncDecl:
			docs[d.Doc] = d.Name.IsExported()
			return false
		case *ast.GenDecl:
			docs[d.Doc] = true
			for _, spec := range d.Specs {
				if ts, ok := spec.(*ast.TypeSpec); ok && !ts.Name.IsExported() {
					docs[d.Doc] = false
				}
				if vs, ok := spec.(*ast.ValueSpec); ok && !vs.Names[0].IsExported() {
					docs[d.Doc] = false
				}
			}
		case *ast.TypeSpec:
			if !d.Name.IsExported() {
				return false
			}
			docs[d.Doc] = true
		case *ast.ValueSpec:
			docs[d.Doc] = d.Names[0].IsExported()
		case *ast.Field:
			docs[d.Doc] = len(d.Names) > 0 && d.Names[0].IsExported()
		}
		return true
	})
	return docs
}

func TestEveryPublicPackageSaysWhatItIsFor(t *testing.T) {
	fset := token.NewFileSet()
	documented := map[string]bool{}
	for _, path := range goFiles(t) {
		folder := filepath.ToSlash(filepath.Dir(path))
		if strings.Contains(folder, "/internal") || strings.HasSuffix(path, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, path, nil, parser.PackageClauseOnly|parser.ParseComments)
		if err != nil {
			t.Fatal(err)
		}
		documented[folder] = documented[folder] || file.Doc != nil
	}
	if len(documented) == 0 {
		t.Fatal("no public package was found")
	}
	for folder, has := range documented {
		if !has {
			t.Errorf("%s: no file has the documentation of the package", folder)
		}
	}
}

func TestTheOnlyCommentsAreShortGoDoc(t *testing.T) {
	fset := token.NewFileSet()
	for _, path := range goFiles(t) {
		file, err := parser.ParseFile(fset, path, nil, parser.ParseComments)
		if err != nil {
			t.Fatal(err)
		}
		docs := exportedDocs(file)
		for _, group := range file.Comments {
			at := fset.Position(group.Pos())
			lines := fset.Position(group.End()).Line - at.Line + 1
			switch {
			case strings.HasPrefix(group.List[0].Text, "//go:"):
			case strings.HasSuffix(path, "example_test.go") && strings.HasPrefix(group.List[0].Text, "// Output:"):
			case !docs[group]:
				t.Errorf("%s:%d: a comment that is not the GoDoc of an exported name: say it with the code, or in docs/", at.Filename, at.Line)
			case lines > longestGoDoc:
				t.Errorf("%s:%d: a GoDoc of %d lines: at most %d, and the rest goes to docs/", at.Filename, at.Line, lines, longestGoDoc)
			}
		}
	}
}
