package archtest

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"golang.org/x/tools/go/packages"
)

const module = "github.com/colligo-go/colligo"

func load(t *testing.T) map[string]*packages.Package {
	t.Helper()
	cfg := &packages.Config{Mode: packages.NeedName | packages.NeedImports | packages.NeedDeps, Dir: "../.."}
	roots, err := packages.Load(cfg, "./...")
	if err != nil {
		t.Fatal(err)
	}
	all := map[string]*packages.Package{}
	var walk func(p *packages.Package)
	walk = func(p *packages.Package) {
		if _, seen := all[p.PkgPath]; seen {
			return
		}
		all[p.PkgPath] = p
		for _, imp := range p.Imports {
			walk(imp)
		}
	}
	for _, r := range roots {
		walk(r)
	}
	return all
}

func reaches(all map[string]*packages.Package, from, target string) ([]string, error) {
	start, ok := all[from]
	if !ok {
		return nil, fmt.Errorf("no package %s", from)
	}
	known := false
	for path := range all {
		known = known || strings.HasPrefix(path, target)
	}
	if !known {
		return nil, fmt.Errorf("no package %s", target)
	}
	var hits []string
	seen := map[string]bool{}
	var walk func(p *packages.Package)
	walk = func(p *packages.Package) {
		for path, imp := range p.Imports {
			if seen[path] {
				continue
			}
			seen[path] = true
			if strings.HasPrefix(path, target) {
				hits = append(hits, path)
			}
			walk(imp)
		}
	}
	walk(start)
	return hits, nil
}

func mustNotReach(t *testing.T, all map[string]*packages.Package, from, target string) {
	t.Helper()
	hits, err := reaches(all, module+"/"+from, module+"/"+target)
	if err != nil || len(hits) > 0 {
		t.Errorf("%s must not import %s: %v %v", from, target, hits, err)
	}
}

func TestARuleAboutAPackageThatDoesNotExistIsAnError(t *testing.T) {
	all := load(t)
	for _, rule := range [][2]string{{"internal/nowhere", "internal/store"}, {"internal/facts", "internal/nowhere"}} {
		if hits, err := reaches(all, module+"/"+rule[0], module+"/"+rule[1]); err == nil {
			t.Errorf("%s to %s: %v with no error", rule[0], rule[1], hits)
		}
	}
}

func TestOnlyWhatAnAdapterNeedsIsPublic(t *testing.T) {
	want := []string{"logf", "model", "secret", "source", "source/ena", "source/encode", "source/gencode", "sourcetest", "transport"}
	var public []string
	for path := range load(t) {
		name, ours := strings.CutPrefix(path, module+"/")
		if ours && !strings.HasPrefix(name, "examples/") && !strings.HasPrefix(name, "cmd/") && !strings.HasPrefix(name, "internal/") {
			public = append(public, name)
		}
	}
	slices.Sort(public)
	if !slices.Equal(public, want) {
		t.Errorf("public packages %q, want %q: a package that no adapter needs belongs in internal/", public, want)
	}
}

func TestAnExampleImportsOnlyWhatAnotherModuleCan(t *testing.T) {
	examples := 0
	for path, p := range load(t) {
		if !strings.HasPrefix(path, module+"/examples/") {
			continue
		}
		examples++
		for imported := range p.Imports {
			if strings.HasPrefix(imported, module+"/") && strings.Contains(imported, "/internal/") {
				t.Errorf("%s imports %s, which the compiler closes to another module", path, imported)
			}
		}
	}
	if examples == 0 {
		t.Error("no example was found")
	}
}

func TestCoreDoesNotImportSources(t *testing.T) {
	all := load(t)
	for _, core := range []string{"model", "internal/store", "internal/downloader", "internal/verifier", "internal/facts", "internal/format", "internal/checksum", "internal/identity", "internal/samplesheet", "internal/md5sum", "internal/request", "internal/acquire", "internal/custody", "internal/adopt", "internal/lockfile", "internal/manifest", "internal/compat"} {
		mustNotReach(t, all, core, "source")
	}
}

func TestLightDoorDoesNotImportStore(t *testing.T) {
	all := load(t)
	for _, light := range []string{"internal/verifier", "internal/facts", "internal/format", "internal/lockfile", "internal/manifest", "internal/diagnoses", "internal/identity", "internal/samplesheet", "internal/md5sum", "internal/request", "source/ena", "source/encode", "source/gencode", "sourcetest", "transport", "internal/acquire", "internal/config", "internal/upstream", "internal/compat"} {
		mustNotReach(t, all, light, "internal/store")
	}
}

func TestTheProgramCarriesNoTestDouble(t *testing.T) {
	all := load(t)
	for _, double := range []string{"internal/fsfake", "internal/enafake", "internal/encodefake", "internal/journaltest", "internal/crashtest", "internal/corpus", "internal/sentineltest"} {
		mustNotReach(t, all, "cmd/colligo", double)
	}
}

func TestTheLightCommandsOfTheCLIDoNotReachTheStore(t *testing.T) {
	all := load(t)
	heavy := module + "/cmd/colligo/internal/heavy"
	dir := filepath.Join("..", "..", "cmd", "colligo")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	dispatch := 0
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), filepath.Join(dir, name), nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range file.Imports {
			path := strings.Trim(imp.Path.Value, `"`)
			if path == heavy {
				dispatch++
				if name != "heavy.go" {
					t.Errorf("cmd/colligo/%s imports the heavy door: only heavy.go dispatches to it", name)
				}
				continue
			}
			if strings.HasPrefix(path, module+"/") {
				hits, err := reaches(all, path, module+"/internal/store")
				if err != nil || len(hits) > 0 || strings.HasPrefix(path, module+"/internal/store") {
					t.Errorf("cmd/colligo/%s imports %s, which reaches the store %v %v", name, path, hits, err)
				}
			}
		}
	}
	if dispatch != 1 {
		t.Errorf("%d files of cmd/colligo import the heavy door, want heavy.go alone", dispatch)
	}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), filepath.Join(dir, name), nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				if id, ok := call.Fun.(*ast.Ident); ok && id.Name == "runHeavy" && (name != "main.go" || fn.Name.Name != "run") {
					t.Errorf("cmd/colligo/%s calls runHeavy from %s: only run in main.go dispatches to the heavy door", name, fn.Name.Name)
				}
				return true
			})
		}
	}
	full, err := parser.ParseFile(token.NewFileSet(), filepath.Join(dir, "heavy.go"), nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, decl := range full.Decls {
		if fn, ok := decl.(*ast.FuncDecl); ok && fn.Name.Name != "runHeavy" {
			t.Errorf("heavy.go declares %s: it holds the dispatch alone, so no light command can call into the heavy door through it", fn.Name.Name)
		}
	}
}

func TestDownloaderKeepsItsJournalOutsideTheStore(t *testing.T) {
	mustNotReach(t, load(t), "internal/downloader", "internal/store")
}

func TestRequestKnowsNothingOfTheChecksTheStoreOrTheNetwork(t *testing.T) {
	all := load(t)
	for _, forbidden := range []string{"internal/verifier", "internal/facts", "internal/store", "transport", "source", "internal/render"} {
		mustNotReach(t, all, "internal/request", forbidden)
	}
}

func TestTransportDoesNotImportStoreOrSources(t *testing.T) {
	all := load(t)
	for _, forbidden := range []string{"internal/store", "source"} {
		mustNotReach(t, all, "transport", forbidden)
	}
}

func TestNoInitFunctions(t *testing.T) {
	root := filepath.Join("..", "..")
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && (d.Name() == "testdata" || d.Name() == ".git" || d.Name() == "docs") {
			return fs.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, src, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		for _, decl := range file.Decls {
			if fn, ok := decl.(*ast.FuncDecl); ok && fn.Recv == nil && fn.Name.Name == "init" {
				t.Errorf("%s declares init()", path)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestNoWorkerEndsTheProgramWithThePanicOfAFile(t *testing.T) {
	root := filepath.Join("..", "..")
	own := []string{"internal/guard/guard.go", "internal/store/writer.go"}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && (d.Name() == "testdata" || d.Name() == ".git") {
			return fs.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		ast.Inspect(file, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.GoStmt:
				t.Errorf("%s starts a goroutine of its own: use guard.Go in an errgroup", rel)
			case *ast.SelectorExpr:
				if on, ok := n.X.(*ast.Ident); n.Sel.Name == "Go" && !(ok && on.Name == "guard") && !slices.Contains(own, filepath.ToSlash(rel)) {
					t.Errorf("%s starts a worker that a panic leaves with its message: use guard.Go", rel)
				}
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestWorkflowsRunBuiltPrograms(t *testing.T) {
	workflows, err := filepath.Glob(filepath.Join("..", "..", ".github", "workflows", "*.yml"))
	if err != nil || len(workflows) == 0 {
		t.Fatalf("no workflow found (%v)", err)
	}
	for _, path := range workflows {
		src, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(src), "go run ") {
			t.Errorf("%s uses go run, which turns every failure of the program into exit 1: build it, then run it", filepath.Base(path))
		}
	}
}

func TestEveryFuzzTargetRunsAndKeepsTheInputThatMakesItFail(t *testing.T) {
	root := filepath.Join("..", "..")
	declared := regexp.MustCompile(`(?m)^func (Fuzz\w+)\(`)
	var targets []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !strings.HasSuffix(path, "_test.go") {
			return err
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		dir, err := filepath.Rel(root, filepath.Dir(path))
		for _, found := range declared.FindAllStringSubmatch(string(src), -1) {
			targets = append(targets, fmt.Sprintf("{ target: %s, package: ./%s }", found[1], filepath.ToSlash(dir)))
		}
		return err
	})
	if err != nil || len(targets) == 0 {
		t.Fatalf("no fuzz target found (%v)", err)
	}
	for _, workflow := range []string{"ci.yml", "weekly.yml"} {
		src, err := os.ReadFile(filepath.Join(root, ".github", "workflows", workflow))
		if err != nil {
			t.Fatal(err)
		}
		for _, target := range targets {
			if !strings.Contains(string(src), target) {
				t.Errorf("%s does not run %s", workflow, target)
			}
		}
		if !strings.Contains(string(src), `path: "**/testdata/fuzz/${{ matrix.target }}"`) {
			t.Errorf("%s loses the input that makes a target fail: a package is more than one folder deep", workflow)
		}
	}
}

func TestIdentityIsPure(t *testing.T) {
	all := load(t)
	pkg, ok := all[module+"/internal/identity"]
	if !ok {
		t.Fatal("identity package not found")
	}
	forbidden := []string{"os", "io/fs", "net", "net/http", "database/sql", "path/filepath"}
	for path := range pkg.Imports {
		for _, bad := range forbidden {
			if path == bad {
				t.Errorf("identity imports %s", path)
			}
		}
		if strings.HasPrefix(path, module+"/") && path != module+"/model" {
			t.Errorf("identity imports %s: only model is allowed", path)
		}
	}
}

func TestTheAdaptersStayPure(t *testing.T) {
	all := load(t)
	for _, name := range []string{"source/ena", "source/encode", "source/gencode"} {
		adapter, ok := all[module+"/"+name]
		if !ok {
			t.Fatalf("%s was not loaded", name)
		}
		mustNotReach(t, all, name, "internal/store")
		for _, forbidden := range []string{"os", "net/http"} {
			if _, direct := adapter.Imports[forbidden]; direct {
				t.Errorf("%s imports %s", name, forbidden)
			}
		}
	}
}
