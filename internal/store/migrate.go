package store

import (
	"cmp"
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"sort"
	"strconv"
	"strings"
)

//go:embed migrations/*.sql
var migrationFiles embed.FS

type migration struct {
	version int
	sql     string
}

func embeddedMigrations() ([]migration, error) {
	entries, err := fs.ReadDir(migrationFiles, "migrations")
	if err != nil {
		return nil, err
	}
	var out []migration
	for _, e := range entries {
		number, _, ok := strings.Cut(e.Name(), "_")
		version, err := strconv.Atoi(number)
		if !ok || err != nil || version <= 0 {
			return nil, fmt.Errorf("migration %s does not start with its version", e.Name())
		}
		raw, err := migrationFiles.ReadFile("migrations/" + e.Name())
		if err != nil {
			return nil, err
		}
		out = append(out, migration{version: version, sql: string(raw)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].version < out[j].version })
	for i, m := range out {
		if m.version != i+1 {
			return nil, fmt.Errorf("migration %d is missing", i+1)
		}
	}
	return out, nil
}

func LatestSchemaVersion() int {
	ms, err := embeddedMigrations()
	if err != nil || len(ms) == 0 {
		return 0
	}
	return ms[len(ms)-1].version
}

func (s *Store) migrate(ctx context.Context) error {
	ms, err := embeddedMigrations()
	if err != nil {
		return &SchemaError{Reason: err.Error()}
	}
	for _, m := range ms {
		if err := s.apply(ctx, m, len(ms)); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) apply(ctx context.Context, m migration, latest int) (err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return &OpenError{Name: s.name, Reason: "cannot begin a migration", Err: err}
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, tx.Rollback())
		}
	}()
	current, err := schemaVersion(ctx, tx)
	if err != nil {
		return &OpenError{Name: s.name, Reason: "cannot read the schema version", Err: err}
	}
	if current > latest {
		return &SchemaError{Reason: fmt.Sprintf("its schema is at version %d, newer than the %d this colligo knows; use a newer colligo", current, latest)}
	}
	if current >= m.version {
		return tx.Rollback()
	}
	if current != m.version-1 {
		return &SchemaError{Reason: fmt.Sprintf("its schema is at version %d and migration %d cannot follow it", current, m.version)}
	}
	if _, err := tx.ExecContext(ctx, m.sql); err != nil {
		return &OpenError{Name: s.name, Reason: fmt.Sprintf("migration %d failed", m.version), Err: err}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO schema_migrations (version, applied_at) VALUES (?, ?)`, m.version, s.timestamp()); err != nil {
		return &OpenError{Name: s.name, Reason: fmt.Sprintf("migration %d could not be recorded", m.version), Err: err}
	}
	if err := tx.Commit(); err != nil {
		return &OpenError{Name: s.name, Reason: fmt.Sprintf("migration %d could not be committed", m.version), Err: err}
	}
	return nil
}

func schemaVersion(ctx context.Context, q querier) (int, error) {
	exists, err := tableExists(ctx, q, "schema_migrations")
	if err != nil || !exists {
		return 0, err
	}
	var v sql.NullInt64
	err = q.QueryRowContext(ctx, `SELECT max(version) FROM schema_migrations`).Scan(&v)
	return int(v.Int64), err
}

func (s *Store) recordStudy(ctx context.Context, study, classification string) error {
	var stored []byte
	err := s.db.QueryRowContext(ctx, `SELECT value FROM study_meta WHERE key = 'classification'`).Scan(&stored)
	if classification == "" && string(stored) != Restricted {
		return nil
	}
	switch {
	case errors.Is(err, sql.ErrNoRows):
		at := s.timestamp()
		insert, values := `INSERT INTO study_meta (key, value, updated_at) VALUES ('study_id', ?, ?), ('classification', ?, ?), ('created_at', ?, ?)`,
			[]any{[]byte(study), at, []byte(classification), at, []byte(at), at}
		if s.restricted {
			insert, values = insert+`, ('salt', ?, ?)`, append(values, newSalt(), at)
		}
		if _, err = s.db.ExecContext(ctx, insert, values...); err != nil {
			return &WriteError{Err: err}
		}
	case err != nil:
		return &OpenError{Name: s.name, Reason: "cannot read the study classification", Err: err}
	case string(stored) != classification:
		return &SchemaError{Reason: fmt.Sprintf("the study is %s and it was opened as %s; a classification never changes, so a new study is needed (CONFIDENTIALITY.md §2)", stored, cmp.Or(classification, "one without a class"))}
	}
	if s.restricted {
		return s.readSalt(ctx)
	}
	return nil
}
