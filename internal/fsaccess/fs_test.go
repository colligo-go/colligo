package fsaccess

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func at(path string) Path { return func(FSAccess) string { return path } }

func filesystems(t *testing.T) map[string]struct {
	fsys FS
	dir  string
} {
	return map[string]struct {
		fsys FS
		dir  string
	}{
		"os":  {OS{}, t.TempDir()},
		"mem": {NewMem(), "/study"},
	}
}

func readWhole(t *testing.T, fsys FS, p Path) string {
	t.Helper()
	f, err := fsys.Open(p)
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

func write(t *testing.T, fsys FS, p Path, data string) {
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
			p := at(filepath.Join(tc.dir, "reads.fastq.gz.part"))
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
			part, final := at(filepath.Join(tc.dir, "x.part")), at(filepath.Join(tc.dir, "x"))
			write(t, tc.fsys, part, "new")
			write(t, tc.fsys, final, "old")
			err := tc.fsys.Rename(part, final)
			if !errors.Is(err, fs.ErrExist) {
				t.Fatalf("error %v", err)
			}
			if strings.Contains(err.Error(), tc.dir) {
				t.Fatalf("error carries the path: %v", err)
			}
			if readWhole(t, tc.fsys, final) != "old" || readWhole(t, tc.fsys, part) != "new" {
				t.Fatal("a file changed")
			}
			if err := tc.fsys.Remove(final); err != nil {
				t.Fatal(err)
			}
			if err := tc.fsys.Rename(part, final); err != nil {
				t.Fatal(err)
			}
			if ok, _ := tc.fsys.Exists(part); ok {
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
			tmp, state := at(filepath.Join(tc.dir, "s.tmp")), at(filepath.Join(tc.dir, "s"))
			write(t, tc.fsys, state, "old")
			write(t, tc.fsys, tmp, "new")
			if err := tc.fsys.Replace(tmp, state); err != nil {
				t.Fatal(err)
			}
			if err := tc.fsys.SyncDir(state); err != nil {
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
			missing := at(filepath.Join(tc.dir, "SENTINEL-PATH"))
			if ok, err := tc.fsys.Exists(missing); ok || err != nil {
				t.Fatalf("exists %v %v", ok, err)
			}
			_, openErr := tc.fsys.Open(missing)
			for _, err := range []error{openErr, tc.fsys.Remove(missing), tc.fsys.Replace(missing, at(filepath.Join(tc.dir, "y")))} {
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
	inside := at(filepath.Join(dir, "missing", "file"))
	_, err1 := OS{}.OpenWrite(inside)
	err2 := OS{}.SyncDir(inside)
	err3 := OS{}.Rename(inside, at(filepath.Join(dir, "other")))
	for _, err := range []error{err1, err2, err3} {
		if err == nil || strings.Contains(err.Error(), "SENTINEL-PATH") {
			t.Errorf("error %v", err)
		}
	}
	f, err := OS{}.Open(at(dir))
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

func TestPowerLossKeepsOnlyWhatWasSynced(t *testing.T) {
	m := NewMem()
	synced, unsyncedName, unsyncedData := at("/d/synced"), at("/d/unsynced-name"), at("/d/unsynced-data")
	write(t, m, synced, "durable")
	write(t, m, unsyncedData, "first")
	if err := m.SyncDir(synced); err != nil {
		t.Fatal(err)
	}
	f, _ := m.OpenWrite(unsyncedData)
	_, _ = f.WriteAt([]byte("SECOND"), 0)
	_ = f.Close()
	write(t, m, unsyncedName, "lost")

	m.PowerLoss()

	if got, ok := m.Content(synced); !ok || string(got) != "durable" {
		t.Fatalf("synced file %q %v", got, ok)
	}
	if got, _ := m.Content(unsyncedData); string(got) != "first" {
		t.Fatalf("unsynced write survived: %q", got)
	}
	if ok, _ := m.Exists(unsyncedName); ok {
		t.Fatal("a name never synced survived")
	}
}

func TestPowerLossUndoesARenameNotSynced(t *testing.T) {
	m := NewMem()
	part, final := at("/d/x.part"), at("/d/x")
	write(t, m, part, "data")
	_ = m.SyncDir(part)
	if err := m.Rename(part, final); err != nil {
		t.Fatal(err)
	}
	m.PowerLoss()
	if ok, _ := m.Exists(final); ok {
		t.Fatal("the rename survived without a sync of the directory")
	}
	if got, _ := m.Content(part); string(got) != "data" {
		t.Fatalf("part %q", got)
	}
	_ = m.Rename(part, final)
	_ = m.SyncDir(final)
	m.PowerLoss()
	if ok, _ := m.Exists(part); ok {
		t.Fatal("the old name came back")
	}
	if got, _ := m.Content(final); string(got) != "data" {
		t.Fatalf("final %q", got)
	}
}

func TestMemHelpersDamageShortenAndPut(t *testing.T) {
	m := NewMem()
	p := at("/d/x")
	m.Put(p, []byte("abcdef"))
	if !m.Damage(p, 2) || m.Damage(p, 10) || m.Damage(at("/d/none"), 0) {
		t.Fatal("damage result")
	}
	if got, _ := m.Content(p); string(got) == "abcdef" {
		t.Fatal("damage changed nothing")
	}
	if !m.Shorten(p, 3) || m.Shorten(p, 10) || m.Shorten(at("/d/none"), 0) {
		t.Fatal("shorten result")
	}
	m.PowerLoss()
	if got, _ := m.Content(p); len(got) != 3 {
		t.Fatalf("content %q", got)
	}
	if _, ok := m.Content(at("/d/none")); ok {
		t.Fatal("content of a missing file")
	}
}

func TestMemRefusesUseAfterCloseAndWritesToAReadOnlyFile(t *testing.T) {
	m := NewMem()
	p := at("/d/x")
	m.Put(p, []byte("abc"))
	ro, _ := m.Open(p)
	if _, err := ro.WriteAt([]byte("z"), 0); !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("write %v", err)
	}
	if err := ro.Truncate(0); !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("truncate %v", err)
	}
	if n, err := ro.ReadAt(make([]byte, 5), 1); n != 2 || err != io.EOF {
		t.Fatalf("read %d %v", n, err)
	}
	if _, err := ro.ReadAt(make([]byte, 1), 3); err != io.EOF {
		t.Fatalf("read past the end %v", err)
	}
	_ = ro.Close()
	if _, err := ro.ReadAt(make([]byte, 1), 0); !errors.Is(err, fs.ErrClosed) {
		t.Fatalf("read after close %v", err)
	}
	if err := ro.Sync(); !errors.Is(err, fs.ErrClosed) {
		t.Fatalf("sync after close %v", err)
	}
	rw, _ := m.OpenWrite(p)
	if err := rw.Truncate(6); err != nil {
		t.Fatal(err)
	}
	if size, _ := rw.Size(); size != 6 {
		t.Fatalf("size %d", size)
	}
	if err := m.Rename(at("/d/none"), at("/d/y")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("rename %v", err)
	}
}

func TestFaultyNumbersTheChangesAndAppliesTheRule(t *testing.T) {
	m := NewMem()
	f := NewFaulty(m, func(op Op) error {
		switch {
		case op.Kind == OpWrite && op.Offset == 4:
			return syscall.ENOSPC
		case op.Kind == OpWrite && op.Offset == 8:
			return ErrShortWrite
		case op.Kind == OpWrite && op.Offset == 12:
			return ErrHalted
		case op.Kind == OpSync && strings.HasSuffix(op.Base, ".part"):
			return syscall.EIO
		}
		return nil
	})
	part := at("/d/x.part")
	file, err := f.OpenWrite(part)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := file.WriteAt([]byte("abcd"), 0); n != 4 || err != nil {
		t.Fatalf("plain write %d %v", n, err)
	}
	if n, err := file.WriteAt([]byte("efgh"), 4); n != 2 || !errors.Is(err, syscall.ENOSPC) {
		t.Fatalf("enospc write %d %v", n, err)
	}
	if n, err := file.WriteAt([]byte("ijkl"), 8); n != 2 || err != nil {
		t.Fatalf("short write %d %v", n, err)
	}
	if n, err := file.WriteAt([]byte("mnop"), 12); n != 0 || !errors.Is(err, ErrHalted) {
		t.Fatalf("halted write %d %v", n, err)
	}
	if err := file.Sync(); !errors.Is(err, syscall.EIO) {
		t.Fatalf("sync %v", err)
	}
	if got, _ := m.Content(part); string(got) != "abcdef\x00\x00ij" {
		t.Fatalf("content %q", got)
	}
	if _, err := file.ReadAt(make([]byte, 2), 0); err != nil {
		t.Fatal(err)
	}
	ops := f.Ops()
	if len(ops) != 7 || ops[0].Seq != 1 || ops[5].Seq != 6 || ops[6].Kind != OpRead || ops[6].Seq != 0 || ops[0].Base != "x.part" {
		t.Fatalf("ops %+v", ops)
	}
}

func TestFaultyFailsEachDirectoryOperation(t *testing.T) {
	m := NewMem()
	m.Put(at("/d/a"), []byte("a"))
	boom := errors.New("boom")
	f := NewFaulty(m, func(op Op) error {
		if op.Kind == OpRead {
			return nil
		}
		return boom
	})
	if _, err := f.OpenWrite(at("/d/b")); !errors.Is(err, boom) {
		t.Fatal(err)
	}
	for _, err := range []error{f.Rename(at("/d/a"), at("/d/b")), f.Replace(at("/d/a"), at("/d/b")), f.SyncDir(at("/d/a")), f.Remove(at("/d/a"))} {
		if !errors.Is(err, boom) {
			t.Errorf("error %v", err)
		}
	}
	file, err := f.Open(at("/d/a"))
	if err != nil {
		t.Fatal(err)
	}
	if err := file.Truncate(0); !errors.Is(err, boom) {
		t.Fatal(err)
	}
	if size, _ := file.Size(); size != 1 {
		t.Fatalf("size %d", size)
	}
	if ok, _ := f.Exists(at("/d/a")); !ok {
		t.Fatal("exists")
	}
	if _, err := f.Open(at("/d/none")); err == nil {
		t.Fatal("open of a missing file")
	}
	clean := NewFaulty(m, nil)
	if err := clean.Remove(at("/d/a")); err != nil {
		t.Fatal(err)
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
	if f, err := (OS{}).OpenWrite(at(link)); err == nil {
		f.Close()
		t.Fatal("a .part that is a link was opened through it")
	}
}
