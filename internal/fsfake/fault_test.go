package fsfake

import (
	"errors"
	"strings"
	"syscall"
	"testing"
)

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
