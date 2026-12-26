package store

import (
	"context"
	"database/sql"

	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/internal/fsfake"
	"github.com/colligo-go/colligo/secret"
)

func rawPath(n secret.Name) string { return fsaccess.Reveal(n.Raw) }

func saved(_ Redeclaration, err error) error { return err }

func (r *Run) saveDiscrepancy(ctx context.Context, d Discrepancy) error {
	return r.write(ctx, lazy, func(ctx context.Context, tx *sql.Tx, run int64) error {
		return insertDiscrepancy(ctx, tx, run, d, r.s.timestamp())
	})
}

func withPlatform(goos string) Option {
	return func(o *options) error {
		o.platform = goos
		return nil
	}
}

func withDetector(detect func(string) (Filesystem, error)) Option {
	return func(o *options) error {
		o.detect = detect
		return nil
	}
}

func (s *Store) beforeEachOperation(rule func(fsfake.Op) error) {
	s.fs = fsfake.NewFaulty(s.fs, rule)
}
