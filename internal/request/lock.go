package request

import (
	"context"
	"errors"
	"io/fs"

	"github.com/colligo-go/colligo/internal/lockfile"
	"github.com/colligo-go/colligo/secret"
)

// LockedFiles resolves a colligo.lock into the files it pins, in the folder
// Root or, without one, in the folder of the lock.
type LockedFiles struct {
	Name secret.Name
	Root *secret.Name
}

func (l LockedFiles) Resolve(ctx context.Context) (Found, error) {
	entries, err := lockfile.Read(l.Name)
	var malformed *lockfile.FormatError
	switch {
	case errors.As(err, &malformed):
		return Found{}, usage("%v", err)
	case errors.Is(err, fs.ErrNotExist):
		return Found{}, usage("--lock: %s does not exist", l.Name)
	case err != nil:
		return Found{}, err
	}
	out := Found{Lock: entries}
	for _, e := range entries {
		name := l.Name.Dir().Join(e.Name)
		if l.Root != nil {
			name = l.Root.Join(e.Name)
		}
		out.Files = append(out.Files, File{Name: name, Origins: []Origin{{Kind: FromLock}}})
	}
	return out, nil
}
