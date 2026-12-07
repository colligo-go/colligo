package store

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/hex"
	"slices"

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
// M6): BLAKE3 of the identities in order, each ended by a newline, in hex.
// An identity is a sample and a URL, so a file that superseded another
// under the same URL is the same member of the set.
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

// SetChange is how the set of files a source declares now differs from the
// one recorded at the last fetch: the labels of the files added and of the
// files the study holds that the source no longer declares. Changed is
// false on the first fetch, when no set was recorded.
type SetChange struct {
	Changed  bool
	Previous string
	Current  string
	Added    []secret.Name
	Removed  []secret.Name
}

// SaveSourceSet records the hash of the set of files the source declares
// now for the experiment and compares it with the one recorded at the last
// fetch. The files the study holds are its rows that are not superseded,
// each by its identity. When they differ, each file added is a blocking row of
// discrepancies, source_set_added, and each file the study holds that the
// source no longer declares a blocking source_set_removed with its file;
// when the files held explain no difference (a file declared again after
// it was dropped), one blocking source_set_changed carries both hashes. It
// must run before the files of this fetch are saved, so that the files
// held are those of the fetches before.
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
		if !previous.Valid || previous.String == out.Current {
			return nil
		}
		out.Changed = true
		held, err := heldFiles(ctx, tx, experiment)
		if err != nil {
			return err
		}
		declared := map[FileID]bool{}
		at := r.s.timestamp()
		insert := func(file sql.NullString, field, declared, observed string) error {
			_, err := tx.ExecContext(ctx, `INSERT INTO discrepancies (run_id, experiment_id, file_id, field, declared, observed, severity, created_at) VALUES (?, ?, ?, ?, ?, ?, 'blocking', ?)`,
				run, experiment, file, field, nullable(declared), nullable(observed), at)
			return err
		}
		for _, m := range members {
			declared[m.Identity] = true
			if _, ok := held[m.Identity]; ok {
				continue
			}
			out.Added = append(out.Added, m.Label)
			if err := insert(sql.NullString{}, "source_set_added", m.Label.String(), ""); err != nil {
				return err
			}
		}
		for _, h := range heldOrder(held) {
			if declared[h.identity] {
				continue
			}
			out.Removed = append(out.Removed, h.path)
			if err := insert(sql.NullString{String: string(h.id), Valid: true}, "source_set_removed", "", h.path.String()); err != nil {
				return err
			}
		}
		if len(out.Added) == 0 && len(out.Removed) == 0 {
			return insert(sql.NullString{}, "source_set_changed", out.Current, out.Previous)
		}
		return nil
	})
	return out, err
}

type heldFile struct {
	id       FileID
	identity FileID
	path     secret.Name
}

func heldFiles(ctx context.Context, tx *sql.Tx, experiment string) (map[FileID]heldFile, error) {
	rows, err := tx.QueryContext(ctx, `SELECT f.id, f.sample_id, coalesce(f.url, ''), coalesce(f.path, '') FROM files f JOIN samples sm ON sm.id = f.sample_id
		WHERE sm.experiment_id = ? AND f.status != 'superseded'`, experiment)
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
		h.identity, h.path = FileID(idOf(sample, url, "")), secret.NewName(path)
		out[h.identity] = h
	}
	return out, rows.Err()
}

func heldOrder(held map[FileID]heldFile) []heldFile {
	out := make([]heldFile, 0, len(held))
	for _, h := range held {
		out = append(out, h)
	}
	slices.SortFunc(out, func(a, b heldFile) int { return cmp.Compare(a.path.String(), b.path.String()) })
	return out
}
