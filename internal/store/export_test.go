package store

import (
	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/internal/fsfake"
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

func (s *Store) beforeEachOperation(rule func(fsfake.Op) error) {
	s.fs = fsfake.NewFaulty(s.fs, rule)
}
