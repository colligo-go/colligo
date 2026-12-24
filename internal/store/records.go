package store

import (
	"context"
	"database/sql"
	"encoding/hex"
	"fmt"

	"github.com/klauspost/compress/zstd"
	"lukechampine.com/blake3"

	"github.com/colligo-go/colligo/model"
)

// SaveRawResponse keeps a response of a source as it came, compressed with
// zstd, with the BLAKE3 and the size of the body. The endpoint is stored as
// secret.Endpoint prints it, without query, user or fragment.
func (r *Run) SaveRawResponse(ctx context.Context, accession string, raw model.RawResponse) error {
	encoder, err := zstd.NewWriter(nil)
	if err != nil {
		return err
	}
	body := encoder.EncodeAll(raw.Body, nil)
	if err := encoder.Close(); err != nil {
		return err
	}
	sum := blake3.Sum256(raw.Body)
	return r.write(ctx, lazy, func(ctx context.Context, tx *sql.Tx, run int64) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO raw_responses (run_id, source, endpoint, accession, body, body_encoding, body_hash, body_size, fetched_at)
			VALUES (?, ?, ?, ?, ?, 'zstd', ?, ?, ?)`,
			run, raw.Source, raw.URL.String(), accession, body, hex.EncodeToString(sum[:]), len(raw.Body), raw.FetchedAt.UTC().Format(timeLayout))
		return err
	})
}

// RawResponse returns the body of the last response kept for an accession,
// decompressed, and whether there is one.
func (s *Store) RawResponse(ctx context.Context, source, accession string) ([]byte, bool, error) {
	var body []byte
	var encoding string
	err := s.db.QueryRowContext(ctx, `SELECT body, body_encoding FROM raw_responses WHERE source = ? AND accession = ? ORDER BY id DESC LIMIT 1`, source, accession).Scan(&body, &encoding)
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
// release, what it is and how sure the study is of its release.
type ReferenceAsset struct {
	File       FileID
	Experiment string
	Kind       string
	Assembly   string
	Release    string
	Confidence string
}

// SaveReferenceAsset records the asset of a file, whose id is the asset id,
// or updates its confidence, which is confirmed or inferred.
func (r *Run) SaveReferenceAsset(ctx context.Context, a ReferenceAsset) error {
	if a.Confidence != "confirmed" && a.Confidence != "inferred" {
		return &SchemaError{Reason: fmt.Sprintf("release confidence %q is neither confirmed nor inferred", a.Confidence)}
	}
	return r.write(ctx, lazy, func(ctx context.Context, tx *sql.Tx, _ int64) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO reference_assets (id, experiment_id, asset_kind, assembly, release, release_confidence, file_id)
			VALUES (?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(id) DO UPDATE SET release_confidence = excluded.release_confidence`,
			string(a.File), a.Experiment, a.Kind, a.Assembly, nullable(a.Release), a.Confidence, string(a.File))
		return err
	})
}

// ReferenceAssets returns the asset of each file of a reference release.
func (s *Store) ReferenceAssets(ctx context.Context) (map[FileID]ReferenceAsset, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT file_id, experiment_id, asset_kind, assembly, coalesce(release, ''), release_confidence FROM reference_assets`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[FileID]ReferenceAsset{}
	for rows.Next() {
		var a ReferenceAsset
		if err := rows.Scan(&a.File, &a.Experiment, &a.Kind, &a.Assembly, &a.Release, &a.Confidence); err != nil {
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

func (r *Run) SaveDiscrepancy(ctx context.Context, d Discrepancy) error {
	return r.write(ctx, lazy, func(ctx context.Context, tx *sql.Tx, run int64) error {
		var file sql.NullString
		if d.File != "" {
			file = sql.NullString{String: string(d.File), Valid: true}
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO discrepancies (run_id, experiment_id, file_id, field, declared, observed, severity, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			run, nullable(d.Experiment), file, d.Field, nullable(d.Declared), nullable(d.Observed), string(d.Severity), r.s.timestamp())
		return err
	})
}

// SaveRunsWithoutFiles keeps one open blocking discrepancy for each run
// declared without a file, and resolves the one of each run that now lists one
// (RELIABILITY.md M6). A run no longer declared keeps its row open.
func (r *Run) SaveRunsWithoutFiles(ctx context.Context, experiment string, empty, listed []string) error {
	if len(empty) == 0 && len(listed) == 0 {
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
		for _, accession := range listed {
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
