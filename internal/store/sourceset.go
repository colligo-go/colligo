package store

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/hex"
	"fmt"
	"slices"

	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
	"lukechampine.com/blake3"
)

// SetMember is a file a source declares for an experiment: its identity
// (IdentityFor: its sample and URL), and a label that names it in a
// message, such as the run and the file name.
type SetMember struct {
	Identity FileID
	Label    secret.Name
}

// SetHash is the hash of the sorted set of file identities (RELIABILITY.md
// M6). A file that superseded another under the same URL is the same member of
// the set.
func SetHash(ids []FileID) string {
	sorted := slices.Clone(ids)
	slices.Sort(sorted)
	sorted = slices.Compact(sorted)
	h := blake3.New(32, nil)
	for _, id := range sorted {
		_, _ = h.Write([]byte(string(id) + "\n"))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// SetChange is how the files a source declares differ from the ones the study
// holds: Added and Removed since the last fetch, Undeclared whenever it began.
// Changed is false on the first fetch, when no set was recorded.
type SetChange struct {
	Changed    bool
	Previous   string
	Current    string
	Added      []secret.Name
	Removed    []secret.Name
	Undeclared []HeldFile
}

// HeldFile is a fetched file of the study that no other supersedes.
type HeldFile struct {
	Sample SampleID
	Path   secret.Name
}

// SaveSourceSet compares the files the source declares now with the ones the
// study holds, and keeps a blocking discrepancy open for each difference while
// it lasts (RELIABILITY.md M6). It must run before this fetch saves its files.
func (r *Run) SaveSourceSet(ctx context.Context, experiment string, members []SetMember) (SetChange, error) {
	ids := make([]FileID, len(members))
	for i, m := range members {
		ids[i] = m.Identity
	}
	out := SetChange{Current: SetHash(ids)}
	err := r.write(ctx, lazy, func(ctx context.Context, tx *sql.Tx, run int64) error {
		out = SetChange{Current: out.Current}
		var previous sql.NullString
		if err := tx.QueryRowContext(ctx, `SELECT expected_set_hash FROM experiments WHERE id = ?`, experiment).Scan(&previous); err != nil {
			return err
		}
		out.Previous = previous.String
		if _, err := tx.ExecContext(ctx, `UPDATE experiments SET expected_set_hash = ? WHERE id = ?`, out.Current, experiment); err != nil {
			return err
		}
		held, err := r.s.heldFiles(ctx, tx, experiment)
		if err != nil {
			return err
		}
		open, err := openRows(ctx, tx, experiment, "source_set_added", "source_set_removed", "source_set_changed")
		if err != nil {
			return err
		}
		out.Changed = previous.Valid && previous.String != out.Current
		difference := func(field string, file FileID, declared, observed string) Discrepancy {
			return Discrepancy{Experiment: experiment, File: file, Field: field, Declared: declared, Observed: observed, Severity: model.Blocking}
		}
		var differences []Discrepancy
		declared := map[FileID]bool{}
		for _, m := range members {
			declared[m.Identity] = true
			added := difference("source_set_added", "", m.Label.String(), "")
			if _, ok := held[m.Identity]; !ok && (out.Changed || len(open[added]) > 0) {
				out.Added = append(out.Added, m.Label)
				differences = append(differences, added)
			}
		}
		for _, h := range heldOrder(held) {
			if declared[h.identity] {
				continue
			}
			removed := difference("source_set_removed", h.id, "", h.path.String())
			if len(open[removed]) == 0 {
				out.Removed = append(out.Removed, h.path)
			}
			out.Undeclared = append(out.Undeclared, HeldFile{Sample: h.sample, Path: h.path})
			differences = append(differences, removed)
		}
		if out.Changed && len(out.Added) == 0 && len(out.Removed) == 0 {
			differences = append(differences, difference("source_set_changed", "", out.Current, out.Previous))
		}
		out.Changed = out.Changed || len(out.Added) > 0
		return r.keepOpen(ctx, tx, run, open, differences)
	})
	return out, err
}

type heldFile struct {
	id       FileID
	identity FileID
	sample   SampleID
	path     secret.Name
}

func (s *Store) heldFiles(ctx context.Context, tx *sql.Tx, experiment string) (map[FileID]heldFile, error) {
	rows, err := tx.QueryContext(ctx, `SELECT f.id, f.sample_id, coalesce(f.url, ''), coalesce(f.path, '') FROM files f JOIN samples sm ON sm.id = f.sample_id
		WHERE sm.experiment_id = ? AND f.origin = 'fetched' AND f.status != 'superseded'`, experiment)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[FileID]heldFile{}
	for rows.Next() {
		var h heldFile
		var sample, url, path string
		if err := rows.Scan(&h.id, &sample, &url, &path); err != nil {
			return nil, err
		}
		if _, h.path, err = s.named(path); err != nil {
			return nil, fmt.Errorf("file %s: %w", h.id, err)
		}
		h.identity, h.sample = FileID(idOf(sample, url, "")), SampleID(sample)
		out[h.identity] = h
	}
	return out, rows.Err()
}

func heldOrder(held map[FileID]heldFile) []heldFile {
	out := make([]heldFile, 0, len(held))
	for _, h := range held {
		out = append(out, h)
	}
	slices.SortFunc(out, func(a, b heldFile) int { return cmp.Compare(fsaccess.Reveal(a.path.Raw), fsaccess.Reveal(b.path.Raw)) })
	return out
}
