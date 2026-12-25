package fsaccess

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func named(p string) func(FSAccess) string { return func(FSAccess) string { return p } }

type created struct {
	path       string
	restricted bool
}

func (c created) Raw(FSAccess) string { return c.path }
func (c created) Restricted() bool    { return c.restricted }

func TestOpenErrorNeverCarriesThePath(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "patient-123.fastq")
	_, err := Open(named(missing))
	if err == nil {
		t.Fatal("expected an error")
	}
	if strings.Contains(err.Error(), "patient-123") {
		t.Fatalf("the error carries the path: %v", err)
	}
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the cause was lost: %v", err)
	}
}

func TestReadDirIsSortedAndIsDir(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{"b", "a", "c"} {
		os.WriteFile(filepath.Join(dir, n), nil, 0o644)
	}
	os.Mkdir(filepath.Join(dir, "d"), 0o755)
	entries, err := ReadDir(named(dir))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range entries {
		got = append(got, e.Base)
	}
	if strings.Join(got, "") != "abcd" || !entries[3].IsDir {
		t.Fatalf("%v", got)
	}
	if isDir, err := IsDir(named(dir)); err != nil || !isDir {
		t.Fatalf("%v %v", isDir, err)
	}
	if isDir, _ := IsDir(named(filepath.Join(dir, "a"))); isDir {
		t.Fatal("a file is not a directory")
	}
}

func TestStatErrorNeverCarriesThePathAndKeepsTheCause(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "patient-123.fastq")
	_, err := Stat(named(missing))
	if err == nil {
		t.Fatal("expected an error")
	}
	if strings.Contains(err.Error(), "patient-123") {
		t.Fatalf("the error carries the path: %v", err)
	}
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the cause was lost: %v", err)
	}
}

func TestStatDescribesTheFileAtThePath(t *testing.T) {
	p := filepath.Join(t.TempDir(), "x.fastq")
	if err := os.WriteFile(p, []byte("abc"), 0o644); err != nil {
		t.Fatal(err)
	}
	info, err := Stat(named(p))
	if err != nil || info.Size() != 3 {
		t.Fatalf("%v %v", info, err)
	}
}

func TestRealPathFollowsTheLinkToTheFile(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	scratch, home := filepath.Join(root, "scratch"), filepath.Join(root, "home")
	for _, dir := range []string{scratch, home} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(scratch, "study.db"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for link, target := range map[string]string{
		"study.db":  filepath.Join(scratch, "study.db"),
		"new.db":    filepath.Join(scratch, "new.db"),
		"twice.db":  "new.db",
		"data":      scratch,
		"beside.db": "data/../beside.db",
		"loop.db":   "loop.db",
	} {
		if err := os.Symlink(target, filepath.Join(home, link)); err != nil {
			t.Fatal(err)
		}
	}
	for path, want := range map[string]string{
		filepath.Join(scratch, "study.db"):   filepath.Join(scratch, "study.db"),
		filepath.Join(home, "study.db"):      filepath.Join(scratch, "study.db"),
		filepath.Join(home, "new.db"):        filepath.Join(scratch, "new.db"),
		filepath.Join(home, "twice.db"):      filepath.Join(scratch, "new.db"),
		filepath.Join(home, "data/other.db"): filepath.Join(scratch, "other.db"),
		filepath.Join(home, "beside.db"):     filepath.Join(root, "beside.db"),
		filepath.Join(home, "no-link.db"):    filepath.Join(home, "no-link.db"),
	} {
		if got, err := RealPath(named(path)); err != nil || got != want {
			t.Errorf("RealPath(%s) = %s, %v, want %s", path, got, err, want)
		}
	}
	for _, path := range []string{filepath.Join(home, "loop.db"), filepath.Join(home, "no-directory", "study.db")} {
		if _, err := RealPath(named(path)); err == nil || strings.Contains(err.Error(), root) {
			t.Errorf("RealPath(%s) gave %v, want an error without the path", path, err)
		}
	}
}

func TestRenameIfAbsentReportsAStatFailure(t *testing.T) {
	dir := t.TempDir()
	blocker := filepath.Join(dir, "file")
	if err := os.WriteFile(blocker, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	err := renameIfAbsent(filepath.Join(dir, "a"), filepath.Join(blocker, "b"))
	if err == nil || errors.Is(err, fs.ErrExist) {
		t.Fatalf("error %v", err)
	}
	if err := renameIfAbsent(filepath.Join(dir, "missing"), blocker); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("error %v", err)
	}
}
