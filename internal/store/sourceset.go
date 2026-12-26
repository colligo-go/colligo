package store

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/hex"
	"fmt"
	"maps"
	"slices"

	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
	"lukechampine.com/blake3"
)

// SetMember is a file a source declares for an experiment: its identity
// (IdentityFor: its sample and URL), its sample, and a label that names it in
// a message, such as the run and the file name.
type SetMember struct {
	Identity FileID
	Sample   SampleID
	Label    secret.Name
}

// LeftOut is what the configuration takes out of an experiment, and why: a
// whole Run, or a File that the source no longer declares. One of them is set.
type LeftOut struct {
	Run    string
	File   secret.Name
	Reason string
}

// FileLeftOut is the field of the discrepancy that says that the configuration
// leaves out a file, which Declared names.
const FileLeftOut = "file_left_out"

const runLeftOut = "run_left_out"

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
// holds: Added and Removed since the last fetch or recheck, Undeclared whenever
// it began. Changed is false on the first fetch, when no set was recorded.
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

// SaveSourceSet compares the files the source declares now, but for the ones left
// out, with the ones the study holds, and keeps a blocking discrepancy open for
// each difference while it lasts (RELIABILITY.md M6). SaveFile comes after it.
func (r *Run) SaveSourceSet(ctx context.Context, experiment string, members []SetMember, left []LeftOut) (SetChange, error) {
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
		open, err := openRows(ctx, tx, experiment, "source_set_added", "source_set_removed", "source_set_changed", runLeftOut, FileLeftOut)
		if err != nil {
			return err
		}
		differences := leftRows(experiment, left, held)
		before, now := withoutOf(slices.Collect(maps.Keys(open))), withoutOf(differences)
		chosen := !maps.Equal(before.runs, now.runs)
		out.Changed = previous.Valid && previous.String != out.Current && !chosen
		difference := func(field string, file FileID, declared, observed string) Discrepancy {
			return Discrepancy{Experiment: experiment, File: file, Field: field, Declared: declared, Observed: observed, Severity: model.Blocking}
		}
		declared := map[FileID]bool{}
		for _, m := range members {
			declared[m.Identity] = true
			added := difference("source_set_added", "", m.Label.String(), "")
			isNew := out.Changed || previous.Valid && chosen && !before.runs[m.Sample]
			if _, ok := held[m.Identity]; !ok && (isNew || len(open[added]) > 0) {
				out.Added = append(out.Added, m.Label)
				differences = append(differences, added)
			}
		}
		for _, h := range heldOrder(held) {
			if declared[h.identity] || now.has(h) {
				continue
			}
			removed := difference("source_set_removed", h.id, "", h.path.String())
			if len(open[removed]) == 0 && !before.has(h) {
				out.Removed = append(out.Removed, h.path)
			}
			out.Undeclared = append(out.Undeclared, HeldFile{Sample: h.sample, Path: h.path})
			differences = append(differences, removed)
		}
		if out.Changed && len(out.Added) == 0 && len(out.Removed) == 0 {
			differences = append(differences, difference("source_set_changed", "", out.Current, out.Previous))
		}
		out.Changed = out.Changed || len(out.Added)+len(out.Removed) > 0
		return r.keepOpen(ctx, tx, run, open, differences)
	})
	return out, err
}

func leftRows(experiment string, left []LeftOut, held map[FileID]heldFile) []Discrepancy {
	named := map[fsaccess.Key]FileID{}
	for _, h := range held {
		named[fsaccess.KeyOf(h.path.Base().Raw)] = h.id
	}
	rows := make([]Discrepancy, len(left))
	for i, l := range left {
		rows[i] = Discrepancy{Experiment: experiment, Field: runLeftOut, Declared: l.Run, Observed: l.Reason, Severity: model.Advisory}
		if l.Run == "" {
			rows[i].Field, rows[i].Declared, rows[i].File = FileLeftOut, l.File.String(), named[fsaccess.KeyOf(l.File.Raw)]
		}
	}
	return rows
}

type without struct {
	runs  map[SampleID]bool
	files map[FileID]bool
}

func withoutOf(rows []Discrepancy) without {
	out := without{runs: map[SampleID]bool{}, files: map[FileID]bool{}}
	for _, d := range rows {
		switch d.Field {
		case runLeftOut:
			out.runs[SampleIDFor(d.Experiment, d.Declared)] = true
		case FileLeftOut:
			out.files[d.File] = true
		}
	}
	return out
}

func (w without) has(h heldFile) bool { return w.runs[h.sample] || w.files[h.id] }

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
