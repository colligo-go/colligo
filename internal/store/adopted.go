package store

import (
	"context"
	"database/sql"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/colligo-go/colligo/internal/facts"
	"github.com/colligo-go/colligo/internal/format"
	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
)

// AdoptedFile is a file already on disk, inside the directory of the study,
// that the study takes for a sample. Derivation is nil for one that came from
// outside.
type AdoptedFile struct {
	Sample     SampleID
	Name       secret.Name
	Derivation *Derivation
}

func adoptedID(sample SampleID, rel string) FileID { return FileID(idOf(string(sample), rel)) }

func pairOf(sample SampleID, rel string) string {
	stem, _, ok := format.PairKey(secret.NewName(rel))
	if !ok || !fsaccess.HasSuffix(stem.Raw, "_#") {
		return ""
	}
	return idOf(string(sample), fsaccess.Reveal(stem.Raw))
}

// DeclareAdopted records in one durable transaction the experiment, with its type
// as SaveExperiment takes it, and the samples, files and derivations not held yet.
// It returns the id of each file, which stays pending until SaveAdoption.
func (r *Run) DeclareAdopted(ctx context.Context, e Experiment, samples []Sample, files []AdoptedFile) ([]FileID, error) {
	ids, paths := make([]FileID, len(files)), make([]string, len(files))
	for i, f := range files {
		rel, err := fsaccess.Rel(r.s.root.Raw, f.Name.Raw)
		if err != nil {
			return nil, fmt.Errorf("file %s: %w", f.Name, err)
		}
		ids[i], paths[i] = adoptedID(f.Sample, rel), rel
	}
	err := r.write(ctx, durable, func(ctx context.Context, tx *sql.Tx, run int64) error {
		at := r.s.timestamp()
		if _, err := tx.ExecContext(ctx, `INSERT INTO experiments (id, source, type, declared_at) VALUES (?, ?, ?, ?) ON CONFLICT(id) DO UPDATE SET `+typeDeclared,
			e.ID, e.Source, e.Type, at); err != nil {
			return err
		}
		for _, s := range samples {
			if _, err := tx.ExecContext(ctx, `INSERT INTO samples (id, experiment_id, accession, role, confidence) VALUES (?, ?, ?, ?, 'declared') ON CONFLICT(id) DO NOTHING`,
				string(s.ID()), s.Experiment, s.Accession, s.Role); err != nil {
				return err
			}
		}
		for i, f := range files {
			if f.Derivation != nil {
				if err := declareDerived(ctx, tx, run, ids[i], paths[i], *f.Derivation); err != nil {
					return err
				}
			}
			res, err := tx.ExecContext(ctx, `INSERT INTO files (id, sample_id, origin, path, pair_id, status, created_at, updated_at)
				VALUES (?, ?, 'adopted', ?, ?, 'pending', ?, ?) ON CONFLICT(id) DO NOTHING`,
				string(ids[i]), string(f.Sample), paths[i], nullable(pairOf(f.Sample, paths[i])), at, at)
			if err != nil {
				return err
			}
			if n, err := res.RowsAffected(); err != nil || n == 0 {
				if err != nil {
					return err
				}
				continue
			}
			if err := addEvent(ctx, tx, run, ids[i], "", model.StatusPending, "declared by colligo adopt", at); err != nil {
				return err
			}
		}
		return nil
	})
	return ids, err
}

func addEvent(ctx context.Context, tx *sql.Tx, run int64, id FileID, from, to model.Status, reason, at string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO file_events (run_id, file_id, from_status, to_status, reason, occurred_at) VALUES (?, ?, ?, ?, ?, ?)`,
		run, string(id), nullable(string(from)), string(to), nullable(reason), at)
	return err
}

// Adoption is what the read of an adopted file found. Status is where the file
// ends, Failed what a check found, and Format what the file is, Inferred when
// no one declared it.
type Adoption struct {
	Status   model.Status
	MD5      string
	Format   string
	Inferred bool
	Read     facts.Result
	Baseline Baseline
	Failed   []model.Assertion
}

var adoptionPaths = map[model.Status][]model.Status{
	model.StatusAdopted: {model.StatusAdopted},
	model.StatusFailed:  {model.StatusAdopted, model.StatusVerifying, model.StatusFailed},
	model.StatusDone:    {model.StatusAdopted, model.StatusVerifying, model.StatusValidating, model.StatusDone},
	model.StatusInvalid: {model.StatusAdopted, model.StatusVerifying, model.StatusValidating, model.StatusInvalid},
}

// SaveAdoption records one read of an adopted file in one transaction: its
// events, its groups and root, the baseline of a read that passed, and one
// discrepancy for each check that failed in place of those of the read before.
func (r *Run) SaveAdoption(ctx context.Context, id FileID, a Adoption) error {
	path, ok := adoptionPaths[a.Status]
	if !ok {
		return fmt.Errorf("file %s: an adoption does not end in %s", id, a.Status)
	}
	if err := r.SaveFacts(ctx, a.Read); err != nil {
		return err
	}
	return r.write(ctx, lazy, func(ctx context.Context, tx *sql.Tx, run int64) error {
		at := r.s.timestamp()
		var before string
		if err := tx.QueryRowContext(ctx, `SELECT status FROM files WHERE id = ? AND origin = 'adopted'`, string(id)).Scan(&before); err != nil {
			return fmt.Errorf("file %s is not an adopted file of the study: %w", id, err)
		}
		from := model.StatusPending
		if model.Status(before) != from {
			if err := addEvent(ctx, tx, run, id, "", from, "a new journal: the file was "+before+" and colligo adopt read it again", at); err != nil {
				return err
			}
		}
		for _, to := range path {
			if err := addEvent(ctx, tx, run, id, from, to, "", at); err != nil {
				return err
			}
			from = to
		}
		if err := saveAdoptedGroups(ctx, tx, id, a); err != nil {
			return err
		}
		confidence := "declared"
		if a.Inferred {
			confidence = "inferred"
		}
		var root, verified, mtime sql.NullString
		var size, inode sql.NullInt64
		if a.Status != model.StatusFailed {
			root = nullable(a.Read.RootHex())
		}
		if len(a.Failed) == 0 {
			verified, mtime = nullable(at), nullable(a.Baseline.MTime)
			size, inode = sql.NullInt64{Int64: a.Baseline.Size, Valid: true}, sql.NullInt64{Int64: a.Baseline.Inode, Valid: true}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE files SET status = ?, md5_expected = ?, format = ?, format_confidence = ?, blake3_root = ?,
			last_verified_at = ?, verified_size = ?, verified_mtime = ?, verified_inode = ?, updated_at = ? WHERE id = ?`,
			string(a.Status), nullable(strings.ToLower(a.MD5)), nullable(a.Format), confidence, root, verified, size, mtime, inode, at, string(id)); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE derived_files SET format = ?, blake3_root = ? WHERE id = ?`, nullable(a.Format), root, string(id)); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE discrepancies SET resolved = 1 WHERE file_id = ? AND resolved = 0 AND field <> 'source_status'`, string(id)); err != nil {
			return err
		}
		for _, f := range a.Failed {
			if err := addDiscrepancy(ctx, tx, run, id, f, at); err != nil {
				return err
			}
		}
		return nil
	})
}

func saveAdoptedGroups(ctx context.Context, tx *sql.Tx, id FileID, a Adoption) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM file_groups WHERE file_id = ?`, string(id)); err != nil {
		return err
	}
	if a.Status == model.StatusFailed {
		return nil
	}
	for g, cv := range a.Read.Groups {
		start := int64(g) * facts.GroupSize
		if _, err := tx.ExecContext(ctx, `INSERT INTO file_groups (file_id, idx, byte_offset, size, cv, state) VALUES (?, ?, ?, ?, ?, 'verified')`,
			string(id), g, start, min(facts.GroupSize, a.Read.Size-start), fmt.Sprintf("%x", cv)); err != nil {
			return err
		}
	}
	return nil
}

func addDiscrepancy(ctx context.Context, tx *sql.Tx, run int64, id FileID, a model.Assertion, at string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO discrepancies (run_id, experiment_id, file_id, field, declared, observed, severity, created_at)
		VALUES (?, (SELECT sm.experiment_id FROM files f JOIN samples sm ON sm.id = f.sample_id WHERE f.id = ?), ?, ?, ?, ?, ?, ?)`,
		run, string(id), string(id), a.ID, nullable(a.Declared), nullable(a.Observed), string(a.Severity), at)
	return err
}

// SavePairs records what comparing the mates of adopted files found: the open
// pair findings of every file given are replaced by the checks that failed.
func (r *Run) SavePairs(ctx context.Context, failed map[FileID][]model.Assertion) error {
	return r.replaceFindings(ctx, failed, `substr(field, 1, 5) = 'pair_'`)
}

func (r *Run) replaceFindings(ctx context.Context, failed map[FileID][]model.Assertion, replaced string) error {
	return r.write(ctx, lazy, func(ctx context.Context, tx *sql.Tx, run int64) error {
		at := r.s.timestamp()
		for _, id := range slices.Sorted(maps.Keys(failed)) {
			if _, err := tx.ExecContext(ctx, `UPDATE discrepancies SET resolved = 1 WHERE file_id = ? AND resolved = 0 AND `+replaced, string(id)); err != nil {
				return err
			}
			for _, a := range failed[id] {
				if err := addDiscrepancy(ctx, tx, run, id, a, at); err != nil {
					return err
				}
			}
		}
		return nil
	})
}
