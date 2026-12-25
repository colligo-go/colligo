package fsfake

import (
	"errors"
	"io"
	"io/fs"
	"testing"

	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/secret"
)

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

func TestPowerLossKeepsOnlyWhatWasSynced(t *testing.T) {
	m := NewMem()
	synced, unsyncedName, unsyncedData := secret.NewName("/d/synced"), secret.NewName("/d/unsynced-name"), secret.NewName("/d/unsynced-data")
	write(t, m, synced, "durable")
	write(t, m, unsyncedData, "first")
	if err := m.SyncDir(synced.Raw); err != nil {
		t.Fatal(err)
	}
	f, _ := m.OpenWrite(unsyncedData)
	_, _ = f.WriteAt([]byte("SECOND"), 0)
	_ = f.Close()
	write(t, m, unsyncedName, "lost")

	m.PowerLoss()

	if got, ok := m.Content(synced.Raw); !ok || string(got) != "durable" {
		t.Fatalf("synced file %q %v", got, ok)
	}
	if got, _ := m.Content(unsyncedData.Raw); string(got) != "first" {
		t.Fatalf("unsynced write survived: %q", got)
	}
	if ok, _ := m.Exists(unsyncedName.Raw); ok {
		t.Fatal("a name never synced survived")
	}
}

func TestPowerLossUndoesARenameNotSynced(t *testing.T) {
	m := NewMem()
	part, final := secret.NewName("/d/x.part"), secret.NewName("/d/x")
	write(t, m, part, "data")
	_ = m.SyncDir(part.Raw)
	if err := m.Rename(part.Raw, final.Raw); err != nil {
		t.Fatal(err)
	}
	m.PowerLoss()
	if ok, _ := m.Exists(final.Raw); ok {
		t.Fatal("the rename survived without a sync of the directory")
	}
	if got, _ := m.Content(part.Raw); string(got) != "data" {
		t.Fatalf("part %q", got)
	}
	_ = m.Rename(part.Raw, final.Raw)
	_ = m.SyncDir(final.Raw)
	m.PowerLoss()
	if ok, _ := m.Exists(part.Raw); ok {
		t.Fatal("the old name came back")
	}
	if got, _ := m.Content(final.Raw); string(got) != "data" {
		t.Fatalf("final %q", got)
	}
}

func TestMemHelpersDamageShortenAndPut(t *testing.T) {
	m := NewMem()
	p := secret.NewName("/d/x")
	m.Put(p.Raw, []byte("abcdef"))
	if !m.Damage(p.Raw, 2) || m.Damage(p.Raw, 10) || m.Damage(secret.NewName("/d/none").Raw, 0) {
		t.Fatal("damage result")
	}
	if got, _ := m.Content(p.Raw); string(got) == "abcdef" {
		t.Fatal("damage changed nothing")
	}
	if !m.Shorten(p.Raw, 3) || m.Shorten(p.Raw, 10) || m.Shorten(secret.NewName("/d/none").Raw, 0) {
		t.Fatal("shorten result")
	}
	m.PowerLoss()
	if got, _ := m.Content(p.Raw); len(got) != 3 {
		t.Fatalf("content %q", got)
	}
	if _, ok := m.Content(secret.NewName("/d/none").Raw); ok {
		t.Fatal("content of a missing file")
	}
}

func TestMemRefusesUseAfterCloseAndWritesToAReadOnlyFile(t *testing.T) {
	m := NewMem()
	p := secret.NewName("/d/x")
	m.Put(p.Raw, []byte("abc"))
	ro, _ := m.Open(p.Raw)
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
	if err := m.Rename(secret.NewName("/d/none").Raw, secret.NewName("/d/y").Raw); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("rename %v", err)
	}
}
