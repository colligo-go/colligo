package fsaccess

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// Path is how a secret.Name hands its real value to this package: pass
// name.Raw, never the string.
type Path = func(FSAccess) string

// Name is how a secret.Name asks this package for a new file: pass the name
// itself, which says whether its file is for its owner alone.
type Name interface {
	Raw(FSAccess) string
	Restricted() bool
}

func permissions(n Name) (file, folder os.FileMode) {
	if n.Restricted() {
		return 0o600, 0o700
	}
	return 0o644, 0o755
}

// File is an open file of an FS. Every offset is explicit, so the writers
// of several connections never share a cursor.
type File interface {
	io.ReaderAt
	io.WriterAt
	Sync() error
	Truncate(size int64) error
	Size() (int64, error)
	Stamp() (Stamp, error)
	Close() error
}

// Stamp is what a stat tells two versions of a file apart by. Inode is 0
// where the system has none.
type Stamp struct {
	Size    int64
	ModTime time.Time
	Inode   int64
}

// StampOf is the stamp of a stat.
func StampOf(info os.FileInfo) Stamp {
	return Stamp{Size: info.Size(), ModTime: info.ModTime().UTC(), Inode: inodeOf(info)}
}

// FS is the seam of every write the downloader and its journal make: the
// real disk in production, a simulated one or a faulty one in tests.
type FS interface {
	Open(p Path) (File, error)
	// OpenWrite opens for reading and writing, creating the file when it is
	// missing, never truncating it and never following a symbolic link.
	OpenWrite(n Name) (File, error)
	// Create makes a new file at n in the place of what has that name, a
	// link included, and never opens a file that was there.
	Create(n Name) (File, error)
	Exists(p Path) (bool, error)
	// Rename never replaces: when the target exists it fails with an error
	// that matches fs.ErrExist, and both names keep their files.
	Rename(from, to Path) error
	// Replace renames over the target, as rename(2) does.
	Replace(from, to Path) error
	// SyncDir makes durable the directory that holds p: the names created,
	// renamed and removed in it.
	SyncDir(p Path) error
	Remove(p Path) error
	// Lock takes the lock file at n for this process until Close, which
	// removes it. It fails with ErrLocked while another process holds it, and
	// with errors.ErrUnsupported where the filesystem has no locks.
	Lock(n Name) (io.Closer, error)
	// Space reports the free and the total bytes of the filesystem that
	// holds the directory of p, as an unprivileged user may write them. It
	// fails with errors.ErrUnsupported where the system cannot tell.
	Space(p Path) (Space, error)
}

// Space is what a filesystem has left for an unprivileged user and what it
// holds in all.
type Space struct {
	Free  int64
	Total int64
}

// Used is the share of the filesystem in use, from 0 to 1.
func (s Space) Used() float64 {
	if s.Total <= 0 {
		return 0
	}
	return 1 - float64(s.Free)/float64(s.Total)
}

type OS struct{}

var _ FS = OS{}

type osFile struct{ f *os.File }

func (o osFile) ReadAt(p []byte, off int64) (int, error) {
	n, err := o.f.ReadAt(p, off)
	if err == io.EOF {
		return n, err
	}
	return n, sanitize(err)
}

func (o osFile) WriteAt(p []byte, off int64) (int, error) {
	n, err := o.f.WriteAt(p, off)
	return n, sanitize(err)
}

func (o osFile) Sync() error               { return sanitize(o.f.Sync()) }
func (o osFile) Truncate(size int64) error { return sanitize(o.f.Truncate(size)) }
func (o osFile) Close() error              { return sanitize(o.f.Close()) }

func (o osFile) Size() (int64, error) {
	info, err := o.f.Stat()
	if err != nil {
		return 0, sanitize(err)
	}
	return info.Size(), nil
}

func (o osFile) Stamp() (Stamp, error) {
	info, err := o.f.Stat()
	if err != nil {
		return Stamp{}, sanitize(err)
	}
	return StampOf(info), nil
}

func (OS) Open(p Path) (File, error) {
	f, err := os.Open(Reveal(p))
	if err != nil {
		return nil, sanitize(err)
	}
	return osFile{f}, nil
}

func (OS) OpenWrite(n Name) (File, error) {
	perm, _ := permissions(n)
	f, err := os.OpenFile(Reveal(n.Raw), os.O_RDWR|os.O_CREATE|noFollow, perm)
	if err != nil {
		return nil, sanitize(err)
	}
	return osFile{f}, nil
}

func (OS) Create(n Name) (File, error) {
	if err := os.Remove(Reveal(n.Raw)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, sanitize(err)
	}
	perm, _ := permissions(n)
	f, err := os.OpenFile(Reveal(n.Raw), os.O_RDWR|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return nil, sanitize(err)
	}
	return osFile{f}, nil
}

func (OS) Exists(p Path) (bool, error) {
	_, err := os.Lstat(Reveal(p))
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, fs.ErrNotExist):
		return false, nil
	default:
		return false, sanitize(err)
	}
}

func (OS) Rename(from, to Path) error {
	return sanitize(renameNoReplace(Reveal(from), Reveal(to)))
}

func (OS) Replace(from, to Path) error {
	return sanitize(os.Rename(Reveal(from), Reveal(to)))
}

func (OS) SyncDir(p Path) error {
	dir, err := os.Open(filepath.Dir(Reveal(p)))
	if err != nil {
		return sanitize(err)
	}
	syncErr := dir.Sync()
	closeErr := dir.Close()
	return sanitize(errors.Join(syncErr, closeErr))
}

func (OS) Remove(p Path) error {
	return sanitize(os.Remove(Reveal(p)))
}

func (OS) Space(p Path) (Space, error) {
	s, err := spaceOf(filepath.Dir(Reveal(p)))
	return s, sanitize(err)
}

func renameIfAbsent(from, to string) error {
	if _, err := os.Lstat(to); err == nil {
		return &os.LinkError{Op: "rename", Old: from, New: to, Err: fs.ErrExist}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return os.Rename(from, to)
}

type temporary struct{ Name }

func (t temporary) Raw(a FSAccess) string { return t.Name.Raw(a) + ".tmp" }

// WriteAtomically puts data at n through a file beside it, so that a crash
// leaves there what was before or all of data, and it returns once both the
// bytes and the name are on the disk.
func WriteAtomically(fsys FS, n Name, data []byte) (err error) {
	temp := temporary{n}
	f, err := fsys.Create(temp)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := f.Close(); err == nil {
			err = closeErr
		}
	}()
	if written, err := f.WriteAt(data, 0); err != nil || written != len(data) {
		return errors.Join(err, shortWrite(written, len(data)))
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := fsys.Replace(temp.Raw, n.Raw); err != nil {
		return err
	}
	return fsys.SyncDir(n.Raw)
}

func shortWrite(n, want int) error {
	if n == want {
		return nil
	}
	return fmt.Errorf("wrote %d of %d bytes", n, want)
}

// SizeOf is the size of the file at p, 0 when there is none.
func SizeOf(fsys FS, p Path) (int64, error) {
	f, err := fsys.Open(p)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	defer f.Close()
	return f.Size()
}
