package fsaccess_test

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/internal/fsfake"
	"github.com/colligo-go/colligo/secret"
)

func filesystems(t *testing.T) map[string]struct {
	fsys fsaccess.FS
	dir  string
} {
	return map[string]struct {
		fsys fsaccess.FS
		dir  string
	}{
		"os":  {fsaccess.OS{}, t.TempDir()},
		"mem": {fsfake.NewMem(), "/study"},
	}
}

func readWhole(t *testing.T, fsys fsaccess.FS, p secret.Name) string {
	t.Helper()
	f, err := fsys.Open(p.Raw)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	size, err := f.Size()
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, size)
	if _, err := f.ReadAt(buf, 0); err != nil && err != io.EOF {
		t.Fatal(err)
	}
	return string(buf)
}

func write(t *testing.T, fsys fsaccess.FS, p secret.Name, data string) {
	t.Helper()
	f, err := fsys.OpenWrite(p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt([]byte(data), 0); err != nil {
		t.Fatal(err)
	}
	if err := f.Sync(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestOpenWriteCreatesAndNeverTruncates(t *testing.T) {
	for name, tc := range filesystems(t) {
		t.Run(name, func(t *testing.T) {
			p := secret.NewName(filepath.Join(tc.dir, "reads.fastq.gz.part"))
			write(t, tc.fsys, p, "0123456789")
			f, err := tc.fsys.OpenWrite(p)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := f.WriteAt([]byte("ab"), 4); err != nil {
				t.Fatal(err)
			}
			if size, err := f.Size(); err != nil || size != 10 {
				t.Fatalf("size %d %v", size, err)
			}
			if err := f.Truncate(6); err != nil {
				t.Fatal(err)
			}
			if err := f.Close(); err != nil {
				t.Fatal(err)
			}
			if got := readWhole(t, tc.fsys, p); got != "0123ab" {
				t.Fatalf("content %q", got)
			}
		})
	}
}

func TestRenameNeverReplaces(t *testing.T) {
	for name, tc := range filesystems(t) {
		t.Run(name, func(t *testing.T) {
			part, final := secret.NewName(filepath.Join(tc.dir, "x.part")), secret.NewName(filepath.Join(tc.dir, "x"))
			write(t, tc.fsys, part, "new")
			write(t, tc.fsys, final, "old")
			err := tc.fsys.Rename(part.Raw, final.Raw)
			if !errors.Is(err, fs.ErrExist) {
				t.Fatalf("error %v", err)
			}
			if strings.Contains(err.Error(), tc.dir) {
				t.Fatalf("error carries the path: %v", err)
			}
			if readWhole(t, tc.fsys, final) != "old" || readWhole(t, tc.fsys, part) != "new" {
				t.Fatal("a file changed")
			}
			if err := tc.fsys.Remove(final.Raw); err != nil {
				t.Fatal(err)
			}
			if err := tc.fsys.Rename(part.Raw, final.Raw); err != nil {
				t.Fatal(err)
			}
			if ok, _ := tc.fsys.Exists(part.Raw); ok {
				t.Fatal("the old name remains")
			}
			if readWhole(t, tc.fsys, final) != "new" {
				t.Fatal("rename lost the content")
			}
		})
	}
}

func TestReplaceRenamesOverTheTarget(t *testing.T) {
	for name, tc := range filesystems(t) {
		t.Run(name, func(t *testing.T) {
			tmp, state := secret.NewName(filepath.Join(tc.dir, "s.tmp")), secret.NewName(filepath.Join(tc.dir, "s"))
			write(t, tc.fsys, state, "old")
			write(t, tc.fsys, tmp, "new")
			if err := tc.fsys.Replace(tmp.Raw, state.Raw); err != nil {
				t.Fatal(err)
			}
			if err := tc.fsys.SyncDir(state.Raw); err != nil {
				t.Fatal(err)
			}
			if readWhole(t, tc.fsys, state) != "new" {
				t.Fatal("replace did not replace")
			}
		})
	}
}

func TestMissingFilesAreReportedWithoutThePath(t *testing.T) {
	for name, tc := range filesystems(t) {
		t.Run(name, func(t *testing.T) {
			missing := secret.NewName(filepath.Join(tc.dir, "SENTINEL-PATH"))
			if ok, err := tc.fsys.Exists(missing.Raw); ok || err != nil {
				t.Fatalf("exists %v %v", ok, err)
			}
			_, openErr := tc.fsys.Open(missing.Raw)
			for _, err := range []error{openErr, tc.fsys.Remove(missing.Raw), tc.fsys.Replace(missing.Raw, secret.NewName(filepath.Join(tc.dir, "y")).Raw)} {
				if !errors.Is(err, fs.ErrNotExist) || strings.Contains(err.Error(), "SENTINEL-PATH") {
					t.Errorf("error %v", err)
				}
			}
		})
	}
}

func TestOSErrorsNeverCarryThePath(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "SENTINEL-PATH")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	inside := secret.NewName(filepath.Join(dir, "missing", "file"))
	_, err1 := fsaccess.OS{}.OpenWrite(inside)
	err2 := fsaccess.OS{}.SyncDir(inside.Raw)
	err3 := fsaccess.OS{}.Rename(inside.Raw, secret.NewName(filepath.Join(dir, "other")).Raw)
	_, err4 := fsaccess.OS{}.Create(inside)
	for _, err := range []error{err1, err2, err3, err4} {
		if err == nil || strings.Contains(err.Error(), "SENTINEL-PATH") {
			t.Errorf("error %v", err)
		}
	}
	f, err := fsaccess.OS{}.Open(secret.NewName(dir).Raw)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteAt([]byte("x"), 0); err == nil || strings.Contains(err.Error(), "SENTINEL-PATH") {
		t.Errorf("write error %v", err)
	}
	if _, err := f.ReadAt(make([]byte, 1), 0); err == nil || strings.Contains(err.Error(), "SENTINEL-PATH") {
		t.Errorf("read error %v", err)
	}
	if err := f.Sync(); err != nil && strings.Contains(err.Error(), "SENTINEL-PATH") {
		t.Errorf("sync error %v", err)
	}
	if err := f.Truncate(0); err == nil || strings.Contains(err.Error(), "SENTINEL-PATH") {
		t.Errorf("truncate error %v", err)
	}
}

func TestCreateMakesANewFileInThePlaceOfTheOldOne(t *testing.T) {
	for name, tc := range filesystems(t) {
		t.Run(name, func(t *testing.T) {
			p := secret.NewName(filepath.Join(tc.dir, "colligo.lock.tmp"))
			write(t, tc.fsys, p, "left by a killed run")
			old, err := tc.fsys.Open(p.Raw)
			if err != nil {
				t.Fatal(err)
			}
			defer old.Close()
			f, err := tc.fsys.Create(p)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := f.WriteAt([]byte("new"), 0); err != nil {
				t.Fatal(err)
			}
			if err := f.Close(); err != nil {
				t.Fatal(err)
			}
			if got := readWhole(t, tc.fsys, p); got != "new" {
				t.Errorf("content %q", got)
			}
			if size, err := old.Size(); err != nil || size != int64(len("left by a killed run")) {
				t.Errorf("the old file was written: size %d %v", size, err)
			}
		})
	}
}

func TestOpenWriteNeverFollowsALink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "precious.txt")
	if err := os.WriteFile(target, []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "reads.fastq.gz.part")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("no symbolic links here: %v", err)
	}
	if f, err := (fsaccess.OS{}).OpenWrite(secret.NewName(link)); err == nil {
		f.Close()
		t.Fatal("a .part that is a link was opened through it")
	}
}
