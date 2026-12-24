package archtest

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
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

func reaches(all map[string]*packages.Package, from, targetPrefix string) []string {
	start, ok := all[from]
	if !ok {
		return nil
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
			if strings.HasPrefix(path, targetPrefix) {
				hits = append(hits, path)
			}
			walk(imp)
		}
	}
	walk(start)
	return hits
}

func TestCoreDoesNotImportSources(t *testing.T) {
	all := load(t)
	for _, core := range []string{"model", "store", "downloader", "verifier", "facts", "format", "checksum", "identity", "samplesheet", "request", "acquire", "custody", "adopt", "lockfile", "manifest"} {
		if hits := reaches(all, module+"/"+core, module+"/source"); len(hits) > 0 {
			t.Errorf("%s imports %v", core, hits)
		}
	}
}

func TestLightDoorDoesNotImportStore(t *testing.T) {
	all := load(t)
	for _, light := range []string{"verifier", "facts", "format", "lockfile", "manifest", "diagnoses", "identity", "samplesheet", "request", "source/ena", "source/gencode", "sourcetest", "transport", "acquire", "config"} {
		if hits := reaches(all, module+"/"+light, module+"/store"); len(hits) > 0 {
			t.Errorf("%s imports %v", light, hits)
		}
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
				if hits := reaches(all, path, module+"/store"); len(hits) > 0 || strings.HasPrefix(path, module+"/store") {
					t.Errorf("cmd/colligo/%s imports %s, which reaches the store %v", name, path, hits)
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
	all := load(t)
	if hits := reaches(all, module+"/downloader", module+"/store"); len(hits) > 0 {
		t.Errorf("downloader imports %v", hits)
	}
}

func TestRequestKnowsNothingOfTheChecksTheStoreOrTheNetwork(t *testing.T) {
	all := load(t)
	for _, forbidden := range []string{"verifier", "facts", "store", "transport", "source", "render"} {
		if hits := reaches(all, module+"/request", module+"/"+forbidden); len(hits) > 0 {
			t.Errorf("request imports %v", hits)
		}
	}
}

func TestTransportDoesNotImportStoreOrSources(t *testing.T) {
	all := load(t)
	for _, forbidden := range []string{module + "/store", module + "/source"} {
		if hits := reaches(all, module+"/transport", forbidden); len(hits) > 0 {
			t.Errorf("transport imports %v", hits)
		}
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

func TestIdentityIsPure(t *testing.T) {
	all := load(t)
	pkg, ok := all[module+"/identity"]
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

func TestENAAdapterStaysPure(t *testing.T) {
	all := load(t)
	ena, ok := all[module+"/source/ena"]
	if !ok {
		t.Fatal("source/ena was not loaded")
	}
	if hits := reaches(all, module+"/source/ena", module+"/store"); len(hits) > 0 {
		t.Errorf("source/ena reaches %v", hits)
	}
	for _, forbidden := range []string{"os", "net/http", module + "/store"} {
		if _, direct := ena.Imports[forbidden]; direct {
			t.Errorf("source/ena imports %s", forbidden)
		}
	}
}
