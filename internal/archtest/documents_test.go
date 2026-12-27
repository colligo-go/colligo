package archtest

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

var (
	treeEntry    = regexp.MustCompile(`^((?:[│ ]   )*)[├└]── ([a-z0-9_/]+)/(?: |$)`)
	documentFlag = regexp.MustCompile(`(?:^|[^\w-])--([a-z][a-z0-9-]*)`)
	notOfColligo = map[string]string{
		"sorce":      "a flag typed wrong, in the example of a message",
		"map-sample": "a flag of scribo",
	}
)

func document(t *testing.T, path ...string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, filepath.Join(path...)))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestTheTreeOfTheSpecIsTheOneOfTheRepository(t *testing.T) {
	_, section, _ := strings.Cut(document(t, "docs", "SPEC.md"), "## 1. Package structure\n\n```\n")
	tree, _, found := strings.Cut(section, "\n```\n")
	if !found {
		t.Fatal("docs/SPEC.md §1 has no tree")
	}
	var parents []string
	for line := range strings.Lines(tree) {
		entry := treeEntry.FindStringSubmatch(line)
		if entry == nil {
			continue
		}
		parents = append(parents[:utf8.RuneCountInString(entry[1])/4], entry[2])
		folder := strings.Join(parents, "/")
		if info, err := os.Stat(filepath.Join(root, folder)); err != nil || !info.IsDir() {
			t.Errorf("docs/SPEC.md §1 names %s, and there is no such folder", folder)
		}
	}
	for _, path := range goFiles(t) {
		folders := strings.Split(filepath.ToSlash(filepath.Dir(inRepository(t, path))), "/")
		for _, folder := range folders[:min(len(folders), 2)] {
			if !regexp.MustCompile(`\b` + folder + `\b`).MatchString(tree) {
				t.Errorf("docs/SPEC.md §1 does not name %s, of %s", folder, inRepository(t, path))
			}
		}
	}
}

func TestEveryFlagThatTheDocumentsNameExists(t *testing.T) {
	var exists []string
	fset := token.NewFileSet()
	for _, path := range programFiles(t) {
		file, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			if call, ok := n.(*ast.CallExpr); ok {
				exists = append(exists, flagName(call))
			}
			return true
		})
	}
	named := 0
	for _, path := range []string{"README.md", "docs/SPEC.md"} {
		for _, flag := range documentFlag.FindAllStringSubmatch(document(t, path), -1) {
			named++
			if notOfColligo[flag[1]] == "" && !slices.Contains(exists, flag[1]) {
				t.Errorf("%s names --%s, and no command has it", path, flag[1])
			}
		}
	}
	if named == 0 {
		t.Fatal("no flag found in the documents: the test looks at nothing")
	}
}
