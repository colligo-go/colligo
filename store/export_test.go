package store

import (
	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/secret"
)

func rawPath(n secret.Name) string { return fsaccess.Reveal(n.Raw) }

func saved(_ Redeclaration, err error) error { return err }

func withDetector(detect func(string) (Filesystem, error)) Option {
	return func(o *options) error {
		o.detect = detect
		return nil
	}
}

func withDirSync(sync func(secret.Name) error) Option {
	return func(o *options) error {
		o.syncDir = sync
		return nil
	}
}
