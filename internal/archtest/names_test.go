package archtest

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

var (
	programFile = regexp.MustCompile(`^[a-z0-9]+(_(linux|darwin|windows|unix|other))?\.go$`)
	testFile    = regexp.MustCompile(`^[a-z0-9_]+_test\.go$`)
	snakeCase   = regexp.MustCompile(`^[a-z][a-z0-9]*(_[a-z0-9]+)*$`)
	kebabCase   = regexp.MustCompile(`^[a-z][a-z0-9]*(-[a-z0-9]+)*$`)
	flagKind    = regexp.MustCompile(`^(Bool|String|Int|Duration|Func)$`)
	twoMeanings = map[string]string{
		"se":  "single-end or standard error",
		"df":  "data frame or degrees of freedom",
		"cov": "coverage or covariance",
		"mut": "mutant or mutable",
		"gb":  "gigabases or gigabytes",
	}
)

func jsonKey(field *ast.Field) string {
	if field.Tag == nil {
		return ""
	}
	tag, err := strconv.Unquote(field.Tag.Value)
	if err != nil {
		return field.Tag.Value
	}
	key, _, _ := strings.Cut(reflect.StructTag(tag).Get("json"), ",")
	if key == "-" {
		return ""
	}
	return key
}

func flagName(call *ast.CallExpr) string {
	fn, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || len(call.Args) < 3 {
		return ""
	}
	named := call.Args[0]
	if strings.HasSuffix(fn.Sel.Name, "Var") {
		named = call.Args[1]
	} else if !flagKind.MatchString(fn.Sel.Name) {
		return ""
	}
	name, ok := named.(*ast.BasicLit)
	if !ok || name.Kind != token.STRING {
		return ""
	}
	return strings.Trim(name.Value, `"`)
}

func TestNamesFollowTheConventions(t *testing.T) {
	fset := token.NewFileSet()
	keys, flags := 0, 0
	for _, path := range goFiles(t) {
		if base := filepath.Base(path); !programFile.MatchString(base) && !testFile.MatchString(base) {
			t.Errorf("%s: a file is one lowercase word, with _ only before the system it is built for or between the words of a test", path)
		}
		file, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		readsASource := strings.HasPrefix(inRepository(t, path), "source/")
		ast.Inspect(file, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.Ident:
				if both, found := twoMeanings[n.Name]; found {
					t.Errorf("%s: %s is %s: write the word", fset.Position(n.Pos()), n.Name, both)
				}
			case *ast.Field:
				if key := jsonKey(n); key != "" && !readsASource {
					keys++
					if !snakeCase.MatchString(key) {
						t.Errorf("%s: the JSON key %s is not in snake_case", fset.Position(n.Pos()), key)
					}
				}
			case *ast.CallExpr:
				if name := flagName(n); name != "" {
					flags++
					if !kebabCase.MatchString(name) {
						t.Errorf("%s: the flag --%s is not in kebab-case", fset.Position(n.Pos()), name)
					}
				}
			}
			return true
		})
	}
	if keys == 0 || flags == 0 {
		t.Fatalf("%d JSON keys and %d flags found: the test looks at nothing", keys, flags)
	}
}
