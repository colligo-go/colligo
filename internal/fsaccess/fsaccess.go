// Package fsaccess performs the filesystem operations that need a real path,
// and issues the capability secret.Name.Raw asks for. Errors never carry the
// path.
package fsaccess

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode"
	"unicode/utf8"
)

const maxNameBytes = 255

type FSAccess struct{}

func newFSAccess() FSAccess { return FSAccess{} }

// Reveal is called as fsaccess.Reveal(name.Raw).
func Reveal(fn func(FSAccess) string) string { return fn(newFSAccess()) }

// Entry is one directory entry. A symbolic link to a directory has IsDirLink
// set and IsDir clear, so a walk never follows it. IsSpecial is a pipe, a
// socket or a device, where opening or reading can wait forever.
type Entry struct {
	Base      string
	IsDir     bool
	IsDirLink bool
	IsSpecial bool
}

// Absolute returns name as an absolute path, for secret.Name.Absolute.
func Absolute(name func(FSAccess) string) (string, error) {
	abs, err := filepath.Abs(Reveal(name))
	return abs, sanitize(err)
}

// RealPath returns the path of the file name leads to once symbolic links are
// followed, for secret.Name.RealPath.
func RealPath(name func(FSAccess) string) (string, error) {
	path := Reveal(name)
	file, err := filepath.EvalSymlinks(path)
	if !errors.Is(err, fs.ErrNotExist) {
		return file, sanitize(err)
	}
	parent, base := filepath.Split(path)
	dir, err := filepath.EvalSymlinks(parent)
	if err != nil {
		return "", sanitize(err)
	}
	target, err := os.Readlink(path)
	if err != nil {
		return filepath.Join(dir, base), nil
	}
	if !filepath.IsAbs(target) {
		target = dir + string(filepath.Separator) + target
	}
	return RealPath(func(FSAccess) string { return target })
}

// Rel returns target relative to the directory dir, ready to be stored; a
// target outside dir is an error.
func Rel(dir, target func(FSAccess) string) (string, error) {
	rel, err := filepath.Rel(Reveal(dir), Reveal(target))
	if err != nil {
		return "", sanitize(err)
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", errors.New("the path is outside the directory")
	}
	return filepath.ToSlash(rel), nil
}

// Key stands for a path in a map without printing it: two names have the
// same Key when they are the same absolute path. Two links to one file have
// two keys.
type Key struct{ path string }

func (Key) String() string   { return "path key" }
func (Key) GoString() string { return "path key" }

func KeyOf(name func(FSAccess) string) Key {
	raw := Reveal(name)
	if abs, err := filepath.Abs(raw); err == nil {
		return Key{abs}
	}
	return Key{filepath.Clean(raw)}
}

// HasBase reports whether the last element of name is base.
func HasBase(name func(FSAccess) string, base string) bool {
	return filepath.Base(Reveal(name)) == base
}

// HasSuffix reports whether name ends in suffix.
func HasSuffix(name func(FSAccess) string, suffix string) bool {
	return strings.HasSuffix(Reveal(name), suffix)
}

// CheckFileName says why name cannot name one file of the folder it is placed
// in, as a name with a separator, which may lead out of it.
func CheckFileName(name func(FSAccess) string) error {
	base := Reveal(name)
	switch {
	case base == "" || base == "." || base == "..":
		return errors.New("is not a file name")
	case strings.ContainsAny(base, "/\\\x00"):
		return errors.New("holds a separator or a NUL byte")
	case len(base) > maxNameBytes:
		return fmt.Errorf("is longer than %d bytes", maxNameBytes)
	case !utf8.ValidString(base):
		return errors.New("is not UTF-8")
	case strings.ContainsFunc(base, unicode.IsControl):
		return errors.New("holds a control character")
	}
	return nil
}

func Open(name func(FSAccess) string) (*os.File, error) {
	f, err := os.Open(Reveal(name))
	return f, sanitize(err)
}

// ReadPrivate returns the content of a file of at most limit bytes that its
// owner alone may use, as a key is kept. Windows has no such mode to check.
func ReadPrivate(name func(FSAccess) string, limit int64) ([]byte, error) {
	f, err := Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, sanitize(err)
	}
	if mode := info.Mode().Perm(); mode&0o077 != 0 && runtime.GOOS != "windows" {
		return nil, fmt.Errorf("mode %04o lets others use it: run chmod 600 on it", mode)
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, sanitize(err)
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("larger than %d bytes", limit)
	}
	return data, nil
}

func Stat(name func(FSAccess) string) (os.FileInfo, error) {
	info, err := os.Stat(Reveal(name))
	return info, sanitize(err)
}

func MkdirAll(n Name) error {
	_, perm := permissions(n)
	return sanitize(os.MkdirAll(Reveal(n.Raw), perm))
}

func IsDir(name func(FSAccess) string) (bool, error) {
	info, err := os.Stat(Reveal(name))
	if err != nil {
		return false, sanitize(err)
	}
	return info.IsDir(), nil
}

func ReadDir(name func(FSAccess) string) ([]Entry, error) {
	root := Reveal(name)
	items, err := os.ReadDir(root)
	if err != nil {
		return nil, sanitize(err)
	}
	out := make([]Entry, 0, len(items))
	for _, it := range items {
		mode := it.Type()
		entry := Entry{Base: it.Name(), IsDir: it.IsDir()}
		if mode&os.ModeSymlink != 0 {
			if target, err := os.Stat(filepath.Join(root, it.Name())); err == nil {
				mode = target.Mode()
				entry.IsDirLink = target.IsDir()
			}
		}
		entry.IsSpecial = mode&(os.ModeNamedPipe|os.ModeSocket|os.ModeDevice|os.ModeIrregular) != 0
		out = append(out, entry)
	}
	return out, nil
}

func sanitize(err error) error {
	var pe *os.PathError
	if errors.As(err, &pe) {
		return fmt.Errorf("%s: %w", pe.Op, pe.Err)
	}
	var le *os.LinkError
	if errors.As(err, &le) {
		return fmt.Errorf("%s: %w", le.Op, le.Err)
	}
	return err
}
