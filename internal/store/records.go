package store

import (
	"context"
	"database/sql"
	"encoding/hex"
	"fmt"
	"maps"
	"slices"

	"github.com/klauspost/compress/zstd"
	"lukechampine.com/blake3"

	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/model"
)

// SaveRawResponse keeps a response of a source as it came, compressed with
// zstd, with its endpoint, without query, and the BLAKE3 and the size of the
// body. A restricted study never keeps the body (CONFIDENTIALITY.md §5.1).
func (r *Run) SaveRawResponse(ctx context.Context, accession string, raw model.RawResponse) error {
	body, encoding := []byte(nil), "hash_only"
	if !r.s.restricted {
		encoder, err := zstd.NewWriter(nil)
		if err != nil {
			return err
		}
		body, encoding = encoder.EncodeAll(raw.Body, nil), "zstd"
		if err := encoder.Close(); err != nil {
			return err
		}
	}
	sum := blake3.Sum256(raw.Body)
	return r.write(ctx, lazy, func(ctx context.Context, tx *sql.Tx, run int64) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO raw_responses (run_id, source, endpoint, accession, body, body_encoding, body_hash, body_size, fetched_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			run, raw.Source, fsaccess.Reveal(raw.URL.Address), accession, body, encoding, hex.EncodeToString(sum[:]), len(raw.Body), raw.FetchedAt.UTC().Format(timeLayout))
		return err
	})
}

// RawResponse returns the body of the last response kept for an accession,
// decompressed, and whether there is one. A restricted study has none.
func (s *Store) RawResponse(ctx context.Context, source, accession string) ([]byte, bool, error) {
	var body []byte
	var encoding string
	err := s.db.QueryRowContext(ctx, `SELECT body, body_encoding FROM raw_responses WHERE source = ? AND accession = ? AND body_encoding <> 'hash_only' ORDER BY id DESC LIMIT 1`, source, accession).Scan(&body, &encoding)
	if err == sql.ErrNoRows {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if encoding != "zstd" {
		return body, true, nil
	}
	decoder, err := zstd.NewReader(nil)
	if err != nil {
		return nil, false, err
	}
	defer decoder.Close()
	plain, err := decoder.DecodeAll(body, nil)
	return plain, err == nil, err
}

// ReferenceAsset is a row of reference_assets: a file of a reference
// release, what it is and how sure the study is of its release. Convention and
// the digests come from its content, and are empty when it does not have them.
type ReferenceAsset struct {
	File        FileID
	Experiment  string
	Kind        string
	Assembly    string
	Release     string
	Confidence  string
	Convention  string
	Seqcol      string
	Coordinates string
}

// SaveReferenceAsset records the asset of a file, whose id is the asset id,
// or updates its confidence, confirmed or inferred, and what its content says.
func (r *Run) SaveReferenceAsset(ctx context.Context, a ReferenceAsset) error {
	if a.Confidence != "confirmed" && a.Confidence != "inferred" {
		return &SchemaError{Reason: fmt.Sprintf("release confidence %q is neither confirmed nor inferred", a.Confidence)}
	}
	return r.write(ctx, lazy, func(ctx context.Context, tx *sql.Tx, _ int64) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO reference_assets (id, experiment_id, asset_kind, assembly, release, release_confidence, chromosome_naming, seqcol_digest, coord_digest, file_id)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(id) DO UPDATE SET release_confidence = excluded.release_confidence, chromosome_naming = excluded.chromosome_naming,
				seqcol_digest = excluded.seqcol_digest, coord_digest = excluded.coord_digest`,
			string(a.File), a.Experiment, a.Kind, a.Assembly, nullable(a.Release), a.Confidence, nullable(a.Convention), nullable(a.Seqcol), nullable(a.Coordinates), string(a.File))
		return err
	})
}

// ReferenceAssets returns the asset of each file of a reference release.
func (s *Store) ReferenceAssets(ctx context.Context) (map[FileID]ReferenceAsset, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT file_id, experiment_id, asset_kind, assembly, coalesce(release, ''), release_confidence,
		coalesce(chromosome_naming, ''), coalesce(seqcol_digest, ''), coalesce(coord_digest, '') FROM reference_assets`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[FileID]ReferenceAsset{}
	for rows.Next() {
		var a ReferenceAsset
		if err := rows.Scan(&a.File, &a.Experiment, &a.Kind, &a.Assembly, &a.Release, &a.Confidence, &a.Convention, &a.Seqcol, &a.Coordinates); err != nil {
			return nil, err
		}
		out[a.File] = a
	}
	return out, rows.Err()
}

// Discrepancy is a row of discrepancies: what the source declared against
// what was observed, with its severity.
type Discrepancy struct {
	Experiment string
	File       FileID
	Field      string
	Declared   string
	Observed   string
	Severity   model.Severity
}

// SaveSwaps keeps one open blocking discrepancy for each value that the source
// declares now and a done file does not have (RELIABILITY.md M2), and resolves
// every other one of the files judged. A file not judged keeps its own.
func (r *Run) SaveSwaps(ctx context.Context, experiment string, judged []FileID, swapped []Discrepancy) error {
	return r.write(ctx, lazy, func(ctx context.Context, tx *sql.Tx, run int64) error {
		open, err := openRows(ctx, tx, experiment, "swapped_size", "swapped_md5", "swapped_sha256")
		if err != nil {
			return err
		}
		maps.DeleteFunc(open, func(d Discrepancy, _ []int64) bool { return !slices.Contains(judged, d.File) })
		return r.keepOpen(ctx, tx, run, open, swapped)
	})
}

// SaveMisdeclaredRuns keeps one open blocking discrepancy for each run that is not
// what the study declares (RELIABILITY.md M17) or that it has beside the one put in
// its place (M19), and resolves every other one of the experiment.
func (r *Run) SaveMisdeclaredRuns(ctx context.Context, experiment string, found []Discrepancy) error {
	return r.write(ctx, lazy, func(ctx context.Context, tx *sql.Tx, run int64) error {
		open, err := openRows(ctx, tx, experiment, "library_mismatch", "barcode_read_missing", "chemistry_mismatch", "source_run_replaced")
		if err != nil {
			return err
		}
		return r.keepOpen(ctx, tx, run, open, found)
	})
}

func insertDiscrepancy(ctx context.Context, tx *sql.Tx, run int64, d Discrepancy, at string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO discrepancies (run_id, experiment_id, file_id, field, declared, observed, severity, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		run, nullable(d.Experiment), nullable(string(d.File)), d.Field, nullable(d.Declared), nullable(d.Observed), string(d.Severity), at)
	return err
}

func openRows(ctx context.Context, tx *sql.Tx, experiment string, fields ...string) (map[Discrepancy][]int64, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id, coalesce(file_id, ''), field, coalesce(declared, ''), coalesce(observed, ''), severity
		FROM discrepancies WHERE resolved = 0 AND experiment_id = ? ORDER BY id`, experiment)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[Discrepancy][]int64{}
	for rows.Next() {
		var id int64
		d := Discrepancy{Experiment: experiment}
		if err := rows.Scan(&id, &d.File, &d.Field, &d.Declared, &d.Observed, &d.Severity); err != nil {
			return nil, err
		}
		if slices.Contains(fields, d.Field) {
			out[d] = append(out[d], id)
		}
	}
	return out, rows.Err()
}

func (r *Run) keepOpen(ctx context.Context, tx *sql.Tx, run int64, open map[Discrepancy][]int64, wanted []Discrepancy) error {
	at := r.s.timestamp()
	kept := map[int64]bool{}
	for _, d := range wanted {
		if ids := open[d]; len(ids) > 0 {
			kept[ids[0]] = true
			continue
		}
		if err := insertDiscrepancy(ctx, tx, run, d, at); err != nil {
			return err
		}
	}
	for _, ids := range open {
		for _, id := range ids {
			if kept[id] {
				continue
			}
			if _, err := tx.ExecContext(ctx, `UPDATE discrepancies SET resolved = 1 WHERE id = ?`, id); err != nil {
				return err
			}
		}
	}
	return nil
}

// SaveRunsWithoutFiles keeps one open blocking discrepancy for each run
// declared without a file, and resolves the one of each run settled, which now
// lists one or is left out (RELIABILITY.md M6). Any other run keeps its row.
func (r *Run) SaveRunsWithoutFiles(ctx context.Context, experiment string, empty, settled []string) error {
	if len(empty) == 0 && len(settled) == 0 {
		return nil
	}
	return r.write(ctx, lazy, func(ctx context.Context, tx *sql.Tx, run int64) error {
		for _, accession := range empty {
			if _, err := tx.ExecContext(ctx, `INSERT INTO discrepancies (run_id, experiment_id, file_id, field, declared, observed, severity, created_at)
				SELECT ?, ?, NULL, 'run_without_files', ?, ?, 'blocking', ?
				WHERE NOT EXISTS (SELECT 1 FROM discrepancies WHERE resolved = 0 AND field = 'run_without_files' AND experiment_id = ? AND declared = ?)`,
				run, experiment, accession, accession+": the source lists no file to download", r.s.timestamp(), experiment, accession); err != nil {
				return err
			}
		}
		for _, accession := range settled {
			if _, err := tx.ExecContext(ctx, `UPDATE discrepancies SET resolved = 1 WHERE resolved = 0 AND field = 'run_without_files' AND experiment_id = ? AND declared = ?`, experiment, accession); err != nil {
				return err
			}
		}
		return nil
	})
}

// SaveRejectedRecords keeps one open blocking discrepancy for each record of
// the source that could not be used, in place of the ones an earlier fetch
// left: what such a record declares is not in the study (RELIABILITY.md M6).
func (r *Run) SaveRejectedRecords(ctx context.Context, experiment string, rejected []model.ValidationIssue) error {
	return r.write(ctx, lazy, func(ctx context.Context, tx *sql.Tx, run int64) error {
		if _, err := tx.ExecContext(ctx, `UPDATE discrepancies SET resolved = 1 WHERE resolved = 0 AND field = 'source_row_rejected' AND experiment_id = ?`, experiment); err != nil {
			return err
		}
		for _, issue := range rejected {
			if _, err := tx.ExecContext(ctx, `INSERT INTO discrepancies (run_id, experiment_id, file_id, field, declared, observed, severity, created_at)
				VALUES (?, ?, NULL, 'source_row_rejected', ?, ?, 'blocking', ?)`, run, experiment, issue.Subject, issue.Message, r.s.timestamp()); err != nil {
				return err
			}
		}
		return nil
	})
}

// RunsHeld returns what a fetch recorded for an experiment, its runs or the
// release of a reference, in the order they were recorded, each with its last
// known status at the source.
func (r *Run) RunsHeld(ctx context.Context, experiment string) ([]Sample, error) {
	rows, err := r.s.db.QueryContext(ctx, `SELECT accession, role, coalesce(source_status, '') FROM samples
		WHERE experiment_id = ? AND source_checked_at IS NOT NULL ORDER BY rowid`, experiment)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Sample
	for rows.Next() {
		s := Sample{Experiment: experiment}
		if err := rows.Scan(&s.Accession, &s.Role, &s.SourceStatus); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// Study is the study that the run writes to.
func (r *Run) Study() *Store { return r.s }

// Facts returns every fact that the study kept for a root, as Store.Facts does.
func (r *Run) Facts(ctx context.Context, root string) ([]model.Fact, error) {
	return r.s.Facts(ctx, root)
}

// UnlistedRun is a run of the study that its source lists no more. Status is
// the word of the archive that withdrew it, empty when none did. Unconfirmed
// says that it could not be asked: what an earlier fetch learned then stands.
type UnlistedRun struct {
	Accession   string
	Status      string
	Reason      string
	Unconfirmed bool
}

// SaveUnlistedRuns keeps one open blocking discrepancy for each run that the
// source lists no more, and one for each file of a run that is not public there
// (RELIABILITY.md M16). It must run after the samples of this fetch are saved.
func (r *Run) SaveUnlistedRuns(ctx context.Context, experiment string, runs []UnlistedRun) error {
	return r.write(ctx, lazy, func(ctx context.Context, tx *sql.Tx, run int64) error {
		open, err := openRows(ctx, tx, experiment, "source_accession_unlisted", "source_status")
		if err != nil {
			return err
		}
		known := map[string]Discrepancy{}
		for d := range open {
			if d.Field == "source_accession_unlisted" {
				known[d.Declared] = d
			}
		}
		var found []Discrepancy
		for _, u := range runs {
			d := Discrepancy{Experiment: experiment, Field: "source_accession_unlisted", Declared: u.Accession, Observed: u.Accession + ": " + u.Reason, Severity: model.Blocking}
			if before, ok := known[u.Accession]; ok && u.Unconfirmed {
				d = before
			}
			found = append(found, d)
			if u.Unconfirmed {
				continue
			}
			if _, err := tx.ExecContext(ctx, `UPDATE samples SET source_status = ?, source_checked_at = ? WHERE id = ?`,
				nullable(u.Status), r.s.timestamp(), string(SampleIDFor(experiment, u.Accession))); err != nil {
				return err
			}
		}
		condemned, err := filesNotPublic(ctx, tx, experiment)
		if err != nil {
			return err
		}
		return r.keepOpen(ctx, tx, run, open, append(found, condemned...))
	})
}

func filesNotPublic(ctx context.Context, tx *sql.Tx, experiment string) ([]Discrepancy, error) {
	rows, err := tx.QueryContext(ctx, `SELECT f.id, sm.source_status FROM files f JOIN samples sm ON sm.id = f.sample_id
		WHERE sm.experiment_id = ? AND lower(sm.source_status) <> 'public' AND f.status IN ('done', 'adopted')
		AND sm.accession NOT IN (SELECT declared FROM discrepancies WHERE resolved = 0 AND field = ? AND experiment_id = sm.experiment_id) ORDER BY sm.accession, f.path`, experiment, runLeftOut)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Discrepancy
	for rows.Next() {
		d := Discrepancy{Experiment: experiment, Field: "source_status", Declared: "public", Severity: model.Blocking}
		if err := rows.Scan(&d.File, &d.Observed); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}
