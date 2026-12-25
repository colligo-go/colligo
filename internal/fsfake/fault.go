package fsfake

import (
	"errors"
	"io"
	"path/filepath"
	"sync"

	"github.com/colligo-go/colligo/internal/fsaccess"
)

type OpKind string

const (
	OpOpenWrite OpKind = "open-write"
	OpCreate    OpKind = "create"
	OpWrite     OpKind = "write"
	OpSync      OpKind = "sync"
	OpTruncate  OpKind = "truncate"
	OpRename    OpKind = "rename"
	OpReplace   OpKind = "replace"
	OpSyncDir   OpKind = "sync-dir"
	OpRemove    OpKind = "remove"
	OpRead      OpKind = "read"
)

// Op is one operation a Faulty filesystem is about to perform. Seq numbers
// the operations that change the disk, from 1; a read has Seq 0. Base is the
// last element of the path the operation touches.
type Op struct {
	Seq    int
	Kind   OpKind
	Base   string
	Offset int64
	Len    int
}

// ErrShortWrite, returned by a rule for a write, makes the write store half
// of its bytes and report that count with no error, as a filesystem that
// breaks the io.WriterAt contract would.
var ErrShortWrite = errors.New("fault: short write without an error")

// ErrHalted, returned by a rule, stands for a process that is gone: the
// operation does nothing at all, a write included.
var ErrHalted = errors.New("fault: the process is gone")

// Faulty wraps an FS for tests: before each operation it asks the rule, whose
// error the operation returns. A write that fails stores half of its bytes
// first, as a disk that fills up does.
type Faulty struct {
	inner fsaccess.FS
	rule  func(Op) error
	mu    sync.Mutex
	seq   int
	ops   []Op
}

var _ fsaccess.FS = (*Faulty)(nil)

func NewFaulty(inner fsaccess.FS, rule func(Op) error) *Faulty {
	if rule == nil {
		rule = func(Op) error { return nil }
	}
	return &Faulty{inner: inner, rule: rule}
}

func (f *Faulty) Ops() []Op {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Op(nil), f.ops...)
}

func (f *Faulty) check(kind OpKind, base string, offset int64, n int) error {
	f.mu.Lock()
	op := Op{Kind: kind, Base: base, Offset: offset, Len: n}
	if kind != OpRead {
		f.seq++
		op.Seq = f.seq
	}
	f.ops = append(f.ops, op)
	f.mu.Unlock()
	return f.rule(op)
}

func baseOf(p fsaccess.Path) string { return filepath.Base(fsaccess.Reveal(p)) }

func (f *Faulty) Open(p fsaccess.Path) (fsaccess.File, error) {
	file, err := f.inner.Open(p)
	if err != nil {
		return nil, err
	}
	return &faultyFile{fs: f, inner: file, base: baseOf(p)}, nil
}

func (f *Faulty) OpenWrite(n fsaccess.Name) (fsaccess.File, error) {
	if err := f.check(OpOpenWrite, baseOf(n.Raw), 0, 0); err != nil {
		return nil, err
	}
	file, err := f.inner.OpenWrite(n)
	if err != nil {
		return nil, err
	}
	return &faultyFile{fs: f, inner: file, base: baseOf(n.Raw)}, nil
}

func (f *Faulty) Create(n fsaccess.Name) (fsaccess.File, error) {
	if err := f.check(OpCreate, baseOf(n.Raw), 0, 0); err != nil {
		return nil, err
	}
	file, err := f.inner.Create(n)
	if err != nil {
		return nil, err
	}
	return &faultyFile{fs: f, inner: file, base: baseOf(n.Raw)}, nil
}

func (f *Faulty) Exists(p fsaccess.Path) (bool, error) { return f.inner.Exists(p) }

func (f *Faulty) Space(p fsaccess.Path) (fsaccess.Space, error) { return f.inner.Space(p) }

func (f *Faulty) Lock(n fsaccess.Name) (io.Closer, error) { return f.inner.Lock(n) }

func (f *Faulty) Rename(from, to fsaccess.Path) error {
	if err := f.check(OpRename, baseOf(to), 0, 0); err != nil {
		return err
	}
	return f.inner.Rename(from, to)
}

func (f *Faulty) Replace(from, to fsaccess.Path) error {
	if err := f.check(OpReplace, baseOf(to), 0, 0); err != nil {
		return err
	}
	return f.inner.Replace(from, to)
}

func (f *Faulty) SyncDir(p fsaccess.Path) error {
	if err := f.check(OpSyncDir, baseOf(p), 0, 0); err != nil {
		return err
	}
	return f.inner.SyncDir(p)
}

func (f *Faulty) Remove(p fsaccess.Path) error {
	if err := f.check(OpRemove, baseOf(p), 0, 0); err != nil {
		return err
	}
	return f.inner.Remove(p)
}

type faultyFile struct {
	fs    *Faulty
	inner fsaccess.File
	base  string
}

func (f *faultyFile) ReadAt(p []byte, off int64) (int, error) {
	if err := f.fs.check(OpRead, f.base, off, len(p)); err != nil {
		return 0, err
	}
	return f.inner.ReadAt(p, off)
}

func (f *faultyFile) WriteAt(p []byte, off int64) (int, error) {
	err := f.fs.check(OpWrite, f.base, off, len(p))
	if err == nil {
		return f.inner.WriteAt(p, off)
	}
	if errors.Is(err, ErrHalted) {
		return 0, err
	}
	n, werr := f.inner.WriteAt(p[:len(p)/2], off)
	if werr != nil {
		return n, werr
	}
	if errors.Is(err, ErrShortWrite) {
		return n, nil
	}
	return n, err
}

func (f *faultyFile) Sync() error {
	if err := f.fs.check(OpSync, f.base, 0, 0); err != nil {
		return err
	}
	return f.inner.Sync()
}

func (f *faultyFile) Truncate(size int64) error {
	if err := f.fs.check(OpTruncate, f.base, size, 0); err != nil {
		return err
	}
	return f.inner.Truncate(size)
}

func (f *faultyFile) Size() (int64, error)           { return f.inner.Size() }
func (f *faultyFile) Stamp() (fsaccess.Stamp, error) { return f.inner.Stamp() }
func (f *faultyFile) Close() error                   { return f.inner.Close() }
