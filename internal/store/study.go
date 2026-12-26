package store

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"lukechampine.com/blake3"

	"github.com/colligo-go/colligo/internal/facts"
	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
)

type (
	SampleID string
	FileID   string
)

func idOf(parts ...string) string {
	h := blake3.New(32, nil)
	for i, p := range parts {
		if i > 0 {
			_, _ = h.Write([]byte{0})
		}
		_, _ = h.Write([]byte(p))
	}
	return hex.EncodeToString(h.Sum(nil))[:32]
}

// SampleIDFor is the id of a sample of an experiment: the first 32 hex
// digits of the BLAKE3 of the experiment and the accession, joined by a NUL
// byte, so the same run in two experiments is two samples.
func SampleIDFor(experiment, accession string) SampleID {
	return SampleID(idOf(experiment, accession))
}

// FileIDFor is the id of a fetched file (SPEC §18): fetching the same file
// again finds the same row, and a file that supersedes another has a row of
// its own.
func FileIDFor(sample SampleID, url secret.Endpoint, supersedes FileID) FileID {
	return FileID(idOf(string(sample), fsaccess.Reveal(url.Address), string(supersedes)))
}

// IdentityFor is the identity of a declared file, its sample and URL: the
// id of the first row that holds it, which supersedes none. Every row of a
// chain of superseding files has the same identity (RELIABILITY.md M6).
func IdentityFor(sample SampleID, url secret.Endpoint) FileID {
	return FileIDFor(sample, url, "")
}

type Source struct {
	ID             string
	Classification string
}

// SaveSource records a source the first time it is used. A source already
// recorded with another classification is a SchemaError: a classification
// never changes (CONFIDENTIALITY.md §2).
func (r *Run) SaveSource(ctx context.Context, src Source) error {
	return r.write(ctx, lazy, func(ctx context.Context, tx *sql.Tx, _ int64) error {
		var stored string
		err := tx.QueryRowContext(ctx, `SELECT classification FROM sources WHERE id = ?`, src.ID).Scan(&stored)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			_, err = tx.ExecContext(ctx, `INSERT INTO sources (id, classification, declared_at) VALUES (?, ?, ?)`, src.ID, src.Classification, r.s.timestamp())
			return err
		case err != nil:
			return err
		case stored != src.Classification:
			return &SchemaError{Reason: fmt.Sprintf("source %s is recorded as %s and the configuration declares it %s", src.ID, stored, src.Classification)}
		}
		return nil
	})
}

type Experiment struct {
	ID                string
	Source            string
	Type              string
	Organism          string
	ExpectedFileCount int
}

const typeDeclared = `type = CASE excluded.type WHEN 'unknown' THEN type ELSE excluded.type END`

// SaveExperiment records the experiment, or updates when it was fetched, how
// many files the source declared and its type, which unknown leaves as it was.
func (r *Run) SaveExperiment(ctx context.Context, e Experiment) error {
	return r.write(ctx, lazy, func(ctx context.Context, tx *sql.Tx, _ int64) error {
		at := r.s.timestamp()
		_, err := tx.ExecContext(ctx, `INSERT INTO experiments (id, source, type, organism, declared_at, fetched_at, expected_file_count)
			VALUES (?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(id) DO UPDATE SET fetched_at = excluded.fetched_at, expected_file_count = excluded.expected_file_count, `+typeDeclared,
			e.ID, e.Source, e.Type, nullable(e.Organism), at, at, e.ExpectedFileCount)
		return err
	})
}

// Sample is one sample of an experiment: a run of the ENA, the release of a
// reference.
type Sample struct {
	Experiment   string
	Accession    string
	Role         string
	Paired       *bool
	SourceStatus string
}

func (s Sample) ID() SampleID { return SampleIDFor(s.Experiment, s.Accession) }

// SaveSample records the sample, or updates its status at the source.
func (r *Run) SaveSample(ctx context.Context, s Sample) error {
	return r.write(ctx, lazy, func(ctx context.Context, tx *sql.Tx, _ int64) error {
		var paired sql.NullInt64
		if s.Paired != nil {
			paired = sql.NullInt64{Valid: true}
			if *s.Paired {
				paired.Int64 = 1
			}
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO samples (id, experiment_id, accession, role, paired, confidence, source_status, source_checked_at)
			VALUES (?, ?, ?, ?, ?, 'declared', ?, ?)
			ON CONFLICT(id) DO UPDATE SET source_status = excluded.source_status, source_checked_at = excluded.source_checked_at, paired = excluded.paired`,
			string(s.ID()), s.Experiment, s.Accession, s.Role, paired, nullable(s.SourceStatus), r.s.timestamp())
		return err
	})
}

// File is a file the source declares for a sample. Name is its final path,
// inside the directory of the study. Supersedes is the id of the row it
// replaces, if any.
type File struct {
	Sample     SampleID
	URL        secret.Endpoint
	Name       secret.Name
	Format     string
	Size       int64
	MD5        string
	SHA256     string
	BSDSum     string
	PairID     string
	Supersedes FileID
}

func (f File) ID() FileID { return FileIDFor(f.Sample, f.URL, f.Supersedes) }

// InPlaceOf is f as the row that supersedes old, in a directory of its own
// named after its id, so that nothing of the old file is ever overwritten.
func (f File) InPlaceOf(old FileID) File {
	f.Supersedes = old
	f.Name = f.Name.Dir().Join(secret.NewName(string(f.ID())[:8])).Join(f.Name.Base())
	return f
}

// Redeclaration is how a file already recorded differs from what its source
// declares now (RELIABILITY.md M2). Recorded is the row that stands for its
// sample and URL, as it was before, with its Status and the Root of its content.
type Redeclaration struct {
	Status   model.Status
	Root     string
	Changes  []Change
	Recorded File
}

// Change is one declared value of a file, as recorded and as the source
// declares it now; an empty value is one that was not declared.
type Change struct {
	Field    string
	Recorded string
	Declared string
}

// SaveFile records a declared file the first time it is seen, and later returns
// the row that stands for its sample and URL. A file not done takes the new
// declaration; a done one is never written, for the caller to compare.
func (r *Run) SaveFile(ctx context.Context, f File) (Redeclaration, error) {
	name, path, err := r.s.Locate(f.Name)
	if err != nil {
		return Redeclaration{}, fmt.Errorf("file %s: %w", f.Name, err)
	}
	f.Name = name
	rel := fsaccess.Reveal(path.Raw)
	var adopted int
	if err := r.s.db.QueryRowContext(ctx, `SELECT count(*) FROM files WHERE path = ? AND origin = 'adopted'`, rel).Scan(&adopted); err != nil {
		return Redeclaration{}, err
	}
	if adopted > 0 {
		return Redeclaration{}, &AdoptedPathError{Name: f.Name}
	}
	var out Redeclaration
	err = r.write(ctx, lazy, func(ctx context.Context, tx *sql.Tx, run int64) error {
		out = Redeclaration{Status: model.StatusPending, Recorded: f}
		head, found, err := r.s.currentRow(ctx, tx, f.Sample, f.URL)
		switch {
		case err != nil:
			return err
		case !found:
			return insertFile(ctx, tx, run, f, rel, r.s.timestamp(), "declared by the source")
		case head.status == model.StatusSuperseded:
			f = f.InPlaceOf(head.id)
			if f.Name, path, err = r.s.Locate(f.Name); err != nil {
				return err
			}
			out.Recorded = f
			return insertFile(ctx, tx, run, f, fsaccess.Reveal(path.Raw), r.s.timestamp(), "declared by the source in place of "+string(head.id))
		}
		recorded := f
		recorded.Name = head.name
		recorded.Supersedes = head.supersedes
		recorded.Size, recorded.MD5, recorded.SHA256, recorded.BSDSum = head.size.Int64, head.md5.String, head.sha256.String, head.bsdSum
		if recorded.ID() != head.id {
			return fmt.Errorf("file %s: its id is not the one its sample, URL and supersedes give (%s)", head.id, recorded.ID())
		}
		done := head.status == model.StatusDone
		out = Redeclaration{Status: head.status, Root: head.root.String, Changes: declarationChanges(recorded, f, done), Recorded: recorded}
		if len(out.Changes) == 0 || done {
			return nil
		}
		at := r.s.timestamp()
		if _, err := tx.ExecContext(ctx, `UPDATE files SET size_expected = ?, md5_expected = ?, sha256_expected = ?, updated_at = ? WHERE id = ?`,
			declaredSize(f.Size), nullable(f.MD5), nullable(f.SHA256), at, string(head.id)); err != nil {
			return err
		}
		for _, c := range out.Changes {
			if _, err := tx.ExecContext(ctx, `INSERT INTO discrepancies (run_id, experiment_id, file_id, field, declared, observed, severity, created_at)
				VALUES (?, (SELECT experiment_id FROM samples WHERE id = ?), ?, ?, ?, ?, 'advisory', ?)`,
				run, string(f.Sample), string(head.id), "redeclared_"+c.Field, nullable(c.Declared), nullable(c.Recorded), at); err != nil {
				return err
			}
		}
		return nil
	})
	return out, err
}

type row struct {
	id                FileID
	status            model.Status
	name              secret.Name
	supersedes        FileID
	size              sql.NullInt64
	md5, sha256, root sql.NullString
	bsdSum            string
}

func (s *Store) currentRow(ctx context.Context, tx *sql.Tx, sample SampleID, url secret.Endpoint) (row, bool, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id, status, coalesce(path, ''), coalesce(supersedes, ''), size_expected, md5_expected, sha256_expected, blake3_root, `+bsdSumKept+`
		FROM files AS f WHERE sample_id = ? AND url = ? AND NOT EXISTS (SELECT 1 FROM files WHERE supersedes = f.id)`, string(sample), fsaccess.Reveal(url.Address))
	if err != nil {
		return row{}, false, err
	}
	defer rows.Close()
	var found []row
	for rows.Next() {
		var h row
		var rel string
		var sum []byte
		if err := rows.Scan(&h.id, &h.status, &rel, &h.supersedes, &h.size, &h.md5, &h.sha256, &h.root, &sum); err != nil {
			return row{}, false, err
		}
		if h.bsdSum, err = keptBSDSum(sum); err != nil {
			return row{}, false, fmt.Errorf("file %s: %w", h.id, err)
		}
		if h.name, _, err = s.named(rel); err != nil {
			return row{}, false, fmt.Errorf("file %s: %w", h.id, err)
		}
		found = append(found, h)
	}
	if err := rows.Err(); err != nil {
		return row{}, false, err
	}
	switch len(found) {
	case 0:
		return row{}, false, nil
	case 1:
		return found[0], true, nil
	}
	return row{}, false, fmt.Errorf("%d rows that no row superseded stand for the same sample and URL (%s, %s)", len(found), found[0].id, found[1].id)
}

// Supersede records that the source swapped a done file under the same URL
// (RELIABILITY.md M2), in one transaction committed at once: the old row keeps
// its root, path and bytes, and f is a new file with a path of its own.
func (r *Run) Supersede(ctx context.Context, f File, reason string) error {
	if f.Supersedes == "" {
		return fmt.Errorf("file %s supersedes no file", f.Name)
	}
	if !model.CanTransition(model.StatusDone, model.StatusSuperseded) {
		return fmt.Errorf("the state machine has no transition from done to superseded")
	}
	rel, err := fsaccess.Rel(r.s.root.Raw, f.Name.Raw)
	if err != nil {
		return fmt.Errorf("file %s: %w", f.Name, err)
	}
	var status string
	err = r.s.db.QueryRowContext(ctx, `SELECT status FROM files WHERE id = ? AND sample_id = ? AND url = ?`, string(f.Supersedes), string(f.Sample), fsaccess.Reveal(f.URL.Address)).Scan(&status)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return fmt.Errorf("file %s is not a file of the same sample and URL, so it cannot be superseded", f.Supersedes)
	case err != nil:
		return err
	case status != string(model.StatusDone):
		return fmt.Errorf("file %s is %s, not done, so it cannot be superseded", f.Supersedes, status)
	}
	return r.write(ctx, durable, func(ctx context.Context, tx *sql.Tx, run int64) error {
		at := r.s.timestamp()
		res, err := tx.ExecContext(ctx, `UPDATE files SET status = 'superseded', updated_at = ? WHERE id = ? AND status = 'done' AND sample_id = ? AND url = ?`,
			at, string(f.Supersedes), string(f.Sample), fsaccess.Reveal(f.URL.Address))
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			return fmt.Errorf("file %s is not a done file of the same sample and URL, so it cannot be superseded (%d rows, %v)", f.Supersedes, n, err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO file_events (run_id, file_id, from_status, to_status, reason, occurred_at) VALUES (?, ?, 'done', 'superseded', ?, ?)`,
			run, string(f.Supersedes), reason, at); err != nil {
			return err
		}
		return insertFile(ctx, tx, run, f, rel, at, "declared by the source in place of "+string(f.Supersedes))
	})
}

func insertFile(ctx context.Context, tx *sql.Tx, run int64, f File, rel, at, reason string) error {
	id := string(f.ID())
	query := 0
	if f.URL.HasQuery() {
		query = 1
	}
	var supersedes sql.NullString
	if f.Supersedes != "" {
		supersedes = sql.NullString{String: string(f.Supersedes), Valid: true}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO files (id, sample_id, origin, url, url_query_stripped, path, path_part, format, format_confidence,
		size_expected, md5_expected, sha256_expected, pair_id, supersedes, status, created_at, updated_at)
		VALUES (?, ?, 'fetched', ?, ?, ?, ?, ?, 'declared', ?, ?, ?, ?, ?, 'pending', ?, ?)`,
		id, string(f.Sample), fsaccess.Reveal(f.URL.Address), query, rel, rel+".part", nullable(f.Format), declaredSize(f.Size),
		nullable(f.MD5), nullable(f.SHA256), nullable(f.PairID), supersedes, at, at); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO file_events (run_id, file_id, from_status, to_status, reason, occurred_at) VALUES (?, ?, NULL, 'pending', ?, ?)`, run, id, reason, at)
	return err
}

func declaredSize(size int64) sql.NullInt64 {
	if size <= 0 {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: size, Valid: true}
}

func sizeText(size int64) string {
	if size <= 0 {
		return ""
	}
	return strconv.FormatInt(size, 10)
}

func declarationChanges(recorded, declared File, done bool) []Change {
	values := []Change{
		{Field: "size", Recorded: sizeText(recorded.Size), Declared: sizeText(declared.Size)},
		{Field: "md5", Recorded: strings.ToLower(recorded.MD5), Declared: strings.ToLower(declared.MD5)},
		{Field: "sha256", Recorded: strings.ToLower(recorded.SHA256), Declared: strings.ToLower(declared.SHA256)},
	}
	if recorded.BSDSum != "" {
		values = append(values, Change{Field: "bsd_sum", Recorded: recorded.BSDSum, Declared: declared.BSDSum})
	}
	var out []Change
	for _, c := range values {
		if c.Recorded == c.Declared || (done && c.Declared == "") {
			continue
		}
		out = append(out, c)
	}
	return out
}

// SaveFacts records the facts of one read, indexed by the root of the
// content, kind and extractor version. A fact already recorded for that key
// is kept as it is: a fact is a pure function of the content.
func (r *Run) SaveFacts(ctx context.Context, res facts.Result) error {
	root := res.RootHex()
	return r.write(ctx, lazy, func(ctx context.Context, tx *sql.Tx, run int64) error {
		at := r.s.timestamp()
		for _, f := range res.Facts {
			if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO facts (root, kind, extractor_version, value, extracted_at, run_id) VALUES (?, ?, ?, ?, ?, ?)`,
				root, f.Kind, f.ExtractorVersion, []byte(f.Value), at, run); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Store) Facts(ctx context.Context, root string) ([]model.Fact, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT kind, extractor_version, value FROM facts WHERE root = ? ORDER BY kind, extractor_version`, root)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.Fact
	for rows.Next() {
		var f model.Fact
		var value []byte
		if err := rows.Scan(&f.Kind, &f.ExtractorVersion, &value); err != nil {
			return nil, err
		}
		f.Value = value
		out = append(out, f)
	}
	return out, rows.Err()
}
