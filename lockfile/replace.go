package lockfile

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"

	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/secret"
)

// Place is where a lock goes, and the folder its names are relative to.
type Place struct {
	Lock secret.Name
	Root secret.Name
}

// PlaceError is a lock that cannot go where it was asked to, or a file it
// cannot name from there.
type PlaceError struct {
	Name   secret.Name
	Reason string
}

func (e *PlaceError) Error() string { return fmt.Sprintf("%s %s", e.Name, e.Reason) }

// PlaceFor returns the place of a lock, whose root is its own folder when
// root is empty. Another file at lock is an error: it is never replaced.
func PlaceFor(lock, root secret.Name) (Place, error) {
	if _, _, err := previous(lock); err != nil {
		return Place{}, err
	}
	if root.String() == "" {
		root = secret.NewName(fsaccess.Resolve(lock.Raw, "."))
	}
	return Place{Lock: lock, Root: root}, nil
}

// Names returns the name each file has relative to root, as a lock and a
// manifest write it. A file outside root is a PlaceError.
func Names(root secret.Name, files []secret.Name) ([]secret.Name, error) {
	folder, err := fsaccess.Absolute(root.Raw)
	if err != nil {
		return nil, err
	}
	names := make([]secret.Name, len(files))
	for i, file := range files {
		path, err := fsaccess.Absolute(file.Raw)
		if err != nil {
			return nil, err
		}
		name, err := fsaccess.Rel(secret.NewName(folder).Raw, secret.NewName(path).Raw)
		if err != nil {
			return nil, &PlaceError{Name: file, Reason: fmt.Sprintf("is outside %s, and files are named relative to one folder; give --root a folder that holds them all", root)}
		}
		names[i] = secret.NewName(name)
	}
	return names, nil
}

// Changes is what a lock says that the one it replaced did not. New means
// that there was none, or that the one there could not be read.
type Changes struct {
	New     bool
	Added   int
	Removed int
	Changed int
}

// Replace writes the lock at name in place of the one there, whole or not at
// all. A file there that is not a colligo.lock is kept, and is an error.
func Replace(name secret.Name, entries []Entry) (Changes, error) {
	var next bytes.Buffer
	if err := Write(&next, entries); err != nil {
		return Changes{}, err
	}
	held, there, err := previous(name)
	if err != nil {
		return Changes{}, err
	}
	changes := Changes{New: !there}
	before := map[string]string{}
	for _, e := range held {
		if before[e.Name.String()], err = e.line(); err != nil {
			return Changes{}, err
		}
	}
	for _, e := range entries {
		line, err := e.line()
		if err != nil {
			return Changes{}, err
		}
		switch old, pinned := before[e.Name.String()]; {
		case !pinned:
			changes.Added++
		case old != line:
			changes.Changed++
		}
		delete(before, e.Name.String())
	}
	changes.Removed = len(before)
	if changes == (Changes{}) {
		return changes, nil
	}
	if err := fsaccess.WriteAtomically(fsaccess.OS{}, name.Raw, next.Bytes()); err != nil {
		return Changes{}, fmt.Errorf("%s was not written: %w", name, err)
	}
	return changes, nil
}

func previous(name secret.Name) (entries []Entry, there bool, err error) {
	entries, err = Read(name)
	var malformed *FormatError
	switch {
	case err == nil:
		return entries, true, nil
	case errors.Is(err, fs.ErrNotExist):
		return nil, false, nil
	case !errors.As(err, &malformed):
		return nil, false, err
	case malformed.Line == 1:
		return nil, false, &PlaceError{Name: name, Reason: "is there and was not replaced: " + malformed.Reason}
	}
	return nil, false, nil
}
