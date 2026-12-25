// Package fsfake is a disk for tests: one in memory that can lose power, and
// one that fails when a rule says so.
package fsfake

import (
	"bytes"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"sync"
	"time"

	"github.com/colligo-go/colligo/internal/fsaccess"
)

// Mem simulates a disk for tests with the two levels of spec/resume.tla, the
// page cache and what survives a power loss: a write becomes durable through
// Sync, a name through SyncDir.
type Mem struct {
	mu      sync.Mutex
	names   map[string]*memNode
	durable map[string]*memNode
	locked  map[string]bool
	space   fsaccess.Space
	inodes  int64
}

type memNode struct {
	cached  []byte
	durable []byte
	dirty   int
	inode   int64
	changes int64
}

func (n *memNode) touch(off int) {
	n.dirty = min(n.dirty, off)
	n.changes++
}

var _ fsaccess.FS = (*Mem)(nil)

func NewMem() *Mem {
	return &Mem{names: map[string]*memNode{}, durable: map[string]*memNode{}, locked: map[string]bool{}, space: fsaccess.Space{Free: 1 << 50, Total: 1 << 50}}
}

// SetSpace sets what Space reports from now on.
func (m *Mem) SetSpace(s fsaccess.Space) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.space = s
}

func (m *Mem) Space(fsaccess.Path) (fsaccess.Space, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.space, nil
}

func (m *Mem) newNode() *memNode {
	m.inodes++
	return &memNode{inode: m.inodes}
}

type memFile struct {
	m        *Mem
	node     *memNode
	readOnly bool
	closed   bool
}

func (m *Mem) Open(p fsaccess.Path) (fsaccess.File, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	node, ok := m.names[filepath.Clean(fsaccess.Reveal(p))]
	if !ok {
		return nil, fmt.Errorf("open: %w", fs.ErrNotExist)
	}
	return &memFile{m: m, node: node, readOnly: true}, nil
}

func (m *Mem) OpenWrite(n fsaccess.Name) (fsaccess.File, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	path := filepath.Clean(fsaccess.Reveal(n.Raw))
	node, ok := m.names[path]
	if !ok {
		node = m.newNode()
		m.names[path] = node
	}
	return &memFile{m: m, node: node}, nil
}

func (m *Mem) Create(n fsaccess.Name) (fsaccess.File, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	node := m.newNode()
	m.names[filepath.Clean(fsaccess.Reveal(n.Raw))] = node
	return &memFile{m: m, node: node}, nil
}

func (m *Mem) Exists(p fsaccess.Path) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.names[filepath.Clean(fsaccess.Reveal(p))]
	return ok, nil
}

func (m *Mem) Rename(from, to fsaccess.Path) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.names[filepath.Clean(fsaccess.Reveal(to))]; ok {
		return fmt.Errorf("rename: %w", fs.ErrExist)
	}
	return m.move(from, to)
}

func (m *Mem) Replace(from, to fsaccess.Path) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.move(from, to)
}

func (m *Mem) move(from, to fsaccess.Path) error {
	src := filepath.Clean(fsaccess.Reveal(from))
	node, ok := m.names[src]
	if !ok {
		return fmt.Errorf("rename: %w", fs.ErrNotExist)
	}
	delete(m.names, src)
	m.names[filepath.Clean(fsaccess.Reveal(to))] = node
	return nil
}

func (m *Mem) SyncDir(p fsaccess.Path) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	dir := filepath.Dir(filepath.Clean(fsaccess.Reveal(p)))
	for path := range m.durable {
		if filepath.Dir(path) == dir {
			delete(m.durable, path)
		}
	}
	for path, node := range m.names {
		if filepath.Dir(path) == dir {
			m.durable[path] = node
		}
	}
	return nil
}

func (m *Mem) Remove(p fsaccess.Path) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	path := filepath.Clean(fsaccess.Reveal(p))
	if _, ok := m.names[path]; !ok {
		return fmt.Errorf("remove: %w", fs.ErrNotExist)
	}
	delete(m.names, path)
	return nil
}

type memLock struct {
	m    *Mem
	path string
}

func (l memLock) Close() error {
	l.m.mu.Lock()
	defer l.m.mu.Unlock()
	delete(l.m.locked, l.path)
	return nil
}

func (m *Mem) Lock(n fsaccess.Name) (io.Closer, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	path := filepath.Clean(fsaccess.Reveal(n.Raw))
	if m.locked[path] {
		return nil, fsaccess.ErrLocked
	}
	m.locked[path] = true
	return memLock{m: m, path: path}, nil
}

// Clone is the same disk in the same state, with no lock held: what the next
// process finds, for a test that tries more than one from there.
func (m *Mem) Clone() *Mem {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := NewMem()
	out.space, out.inodes = m.space, m.inodes
	copies := map[*memNode]*memNode{}
	copyOf := func(node *memNode) *memNode {
		if _, ok := copies[node]; !ok {
			same := *node
			same.cached, same.durable = bytes.Clone(node.cached), bytes.Clone(node.durable)
			copies[node] = &same
		}
		return copies[node]
	}
	for path, node := range m.names {
		out.names[path] = copyOf(node)
	}
	for path, node := range m.durable {
		out.durable[path] = copyOf(node)
	}
	return out
}

// PowerLoss keeps only what reached the durable level: every name that a
// SyncDir did not cover disappears, and every file goes back to its last
// Sync. Files opened before it must not be used after it.
func (m *Mem) PowerLoss() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.names, m.locked = map[string]*memNode{}, map[string]bool{}
	for path, node := range m.durable {
		node.cached = append([]byte(nil), node.durable...)
		node.dirty = len(node.cached)
		m.names[path] = node
	}
}

// Content returns what a reader sees at p now, page cache included.
func (m *Mem) Content(p fsaccess.Path) ([]byte, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	node, ok := m.names[filepath.Clean(fsaccess.Reveal(p))]
	if !ok {
		return nil, false
	}
	return append([]byte(nil), node.cached...), true
}

// View returns what a reader sees at p now, without a copy. The slice must
// not be changed, and is valid only until the next write.
func (m *Mem) View(p fsaccess.Path) ([]byte, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	node, ok := m.names[filepath.Clean(fsaccess.Reveal(p))]
	if !ok {
		return nil, false
	}
	return node.cached, true
}

// Put creates a durable file at p, as if it had been there before the test.
func (m *Mem) Put(p fsaccess.Path, data []byte) {
	m.mu.Lock()
	defer m.mu.Unlock()
	path := filepath.Clean(fsaccess.Reveal(p))
	node := m.newNode()
	node.cached, node.durable, node.dirty = append([]byte(nil), data...), append([]byte(nil), data...), len(data)
	m.names[path] = node
	m.durable[path] = node
}

// Damage flips one byte of the file at p on both levels, as a disk fault or
// another process would between two runs.
func (m *Mem) Damage(p fsaccess.Path, offset int64) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	node, ok := m.names[filepath.Clean(fsaccess.Reveal(p))]
	if !ok || offset >= int64(len(node.cached)) {
		return false
	}
	node.cached[offset] ^= 0xff
	node.touch(int(offset))
	if offset < int64(len(node.durable)) {
		node.durable[offset] ^= 0xff
	}
	return true
}

// Shorten truncates the file at p on both levels.
func (m *Mem) Shorten(p fsaccess.Path, size int64) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	node, ok := m.names[filepath.Clean(fsaccess.Reveal(p))]
	if !ok || size > int64(len(node.cached)) {
		return false
	}
	node.cached = node.cached[:size]
	node.durable = node.durable[:min(size, int64(len(node.durable)))]
	node.touch(int(size))
	return true
}

func (f *memFile) ReadAt(p []byte, off int64) (int, error) {
	f.m.mu.Lock()
	defer f.m.mu.Unlock()
	if f.closed {
		return 0, fmt.Errorf("read: %w", fs.ErrClosed)
	}
	if off >= int64(len(f.node.cached)) {
		return 0, io.EOF
	}
	n := copy(p, f.node.cached[off:])
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

func (f *memFile) WriteAt(p []byte, off int64) (int, error) {
	f.m.mu.Lock()
	defer f.m.mu.Unlock()
	if f.closed || f.readOnly {
		return 0, fmt.Errorf("write: %w", fs.ErrPermission)
	}
	f.node.touch(int(off))
	if off == int64(len(f.node.cached)) {
		f.node.cached = append(f.node.cached, p...)
		return len(p), nil
	}
	if end := off + int64(len(p)); end > int64(len(f.node.cached)) {
		f.node.cached = append(f.node.cached, make([]byte, end-int64(len(f.node.cached)))...)
	}
	return copy(f.node.cached[off:], p), nil
}

func (f *memFile) Sync() error {
	f.m.mu.Lock()
	defer f.m.mu.Unlock()
	if f.closed {
		return fmt.Errorf("sync: %w", fs.ErrClosed)
	}
	from := min(f.node.dirty, len(f.node.cached), len(f.node.durable))
	f.node.durable = append(f.node.durable[:from], f.node.cached[from:]...)
	f.node.dirty = len(f.node.cached)
	return nil
}

func (f *memFile) Truncate(size int64) error {
	f.m.mu.Lock()
	defer f.m.mu.Unlock()
	if f.closed || f.readOnly {
		return fmt.Errorf("truncate: %w", fs.ErrPermission)
	}
	f.node.touch(int(size))
	if size <= int64(len(f.node.cached)) {
		f.node.cached = f.node.cached[:size]
		return nil
	}
	f.node.cached = append(f.node.cached, make([]byte, size-int64(len(f.node.cached)))...)
	return nil
}

func (f *memFile) Size() (int64, error) {
	f.m.mu.Lock()
	defer f.m.mu.Unlock()
	return int64(len(f.node.cached)), nil
}

func (f *memFile) Stamp() (fsaccess.Stamp, error) {
	f.m.mu.Lock()
	defer f.m.mu.Unlock()
	return fsaccess.Stamp{Size: int64(len(f.node.cached)), ModTime: time.Unix(0, f.node.changes).UTC(), Inode: f.node.inode}, nil
}

func (f *memFile) Close() error {
	f.m.mu.Lock()
	defer f.m.mu.Unlock()
	f.closed = true
	return nil
}
