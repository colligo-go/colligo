package archtest

import (
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
)

var root = filepath.Join("..", "..")

func isIgnoredByGo(folder string) bool {
	return folder == "testdata" || strings.HasPrefix(folder, ".") || strings.HasPrefix(folder, "_")
}

func goFiles(t *testing.T) []string {
	t.Helper()
	var paths []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case d.IsDir() && path != root && isIgnoredByGo(d.Name()):
			return fs.SkipDir
		case !d.IsDir() && filepath.Ext(path) == ".go":
			paths = append(paths, path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) == 0 {
		t.Fatal("no Go file found: the test looks at nothing")
	}
	return paths
}

func programFiles(t *testing.T) []string {
	t.Helper()
	var paths []string
	for _, path := range goFiles(t) {
		if !strings.HasSuffix(path, "_test.go") {
			paths = append(paths, path)
		}
	}
	return paths
}

func inRepository(t *testing.T, path string) string {
	t.Helper()
	rel, err := filepath.Rel(root, path)
	if err != nil {
		t.Fatal(err)
	}
	return filepath.ToSlash(rel)
}

func TestOnlyTheFoldersThatGoBuildsAreLookedAt(t *testing.T) {
	for folder, ignored := range map[string]bool{
		".git": true, ".claude": true, "_examples": true, "testdata": true, "internal": false, "source": false,
	} {
		if isIgnoredByGo(folder) != ignored {
			t.Errorf("%s: ignored %v, want %v", folder, !ignored, ignored)
		}
	}
}
