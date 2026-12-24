package fsfake

import (
	"errors"
	"io"
	"io/fs"
	"testing"

	"github.com/colligo-go/colligo/internal/fsaccess"
)

func at(path string) fsaccess.Path { return func(fsaccess.FSAccess) string { return path } }

func write(t *testing.T, fsys fsaccess.FS, p fsaccess.Path, data string) {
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
