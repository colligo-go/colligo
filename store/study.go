package store

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"lukechampine.com/blake3"

	"github.com/colligo-go/colligo/facts"
	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
)

// SampleID and FileID are the primary keys of samples and files.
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

// FileIDFor is the id of a fetched file (SPEC §18): the first 32 hex digits
// of the BLAKE3 of the sample id, the URL as stored (without query, user or
// fragment) and the id it supersedes, joined by NUL bytes. Fetching the same
// file again finds the same row.
func FileIDFor(sample SampleID, url secret.Endpoint, supersedes FileID) FileID {
	return FileID(idOf(string(sample), url.String(), string(supersedes)))
}

// IdentityFor is the identity of a declared file, its sample and URL: the
// id of the first row that holds it, which supersedes none. Every row of a
// chain of superseding files has the same identity (RELIABILITY.md M6).
func IdentityFor(sample SampleID, url secret.Endpoint) FileID {
	return FileIDFor(sample, url, "")
}

// Source is a source of the study with its declared classification.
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

// Experiment is what the study records of an accession fetched from a source.
type Experiment struct {
	ID                string
	Source            string
	Type              string
	Organism          string
	ExpectedFileCount int
}

// SaveExperiment records the experiment, or updates when it was fetched and
// how many files the source declared.
func (r *Run) SaveExperiment(ctx context.Context, e Experiment) error {
	return r.write(ctx, lazy, func(ctx context.Context, tx *sql.Tx, _ int64) error {
		at := r.s.timestamp()
		_, err := tx.ExecContext(ctx, `INSERT INTO experiments (id, source, type, organism, declared_at, fetched_at, expected_file_count)
			VALUES (?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(id) DO UPDATE SET fetched_at = excluded.fetched_at, expected_file_count = excluded.expected_file_count`,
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
// which must be inside the directory of the study: it is stored relative to
// it, with the .part next to it. Supersedes is the id of the row it
// replaces, empty for the first file of its sample and URL.
type File struct {
	Sample     SampleID
	URL        secret.Endpoint
	Name       secret.Name
	Format     string
	Size       int64
	MD5        string
	SHA256     string
	PairID     string
	Supersedes FileID
}

func (f File) ID() FileID { return FileIDFor(f.Sample, f.URL, f.Supersedes) }

// InPlaceOf is f as the row that supersedes old, in a directory of its own
// named after its id, so that nothing of the old file is ever overwritten.
func (f File) InPlaceOf(old FileID) File {
	f.Supersedes = old
	f.Name = secret.NewName(fsaccess.Below(f.Name.Raw, string(f.ID())[:8]))
	return f
}

// Redeclaration is how the declaration of a file already recorded under
// the same URL differs from what its source declares now (RELIABILITY.md
// M2). Changes is empty when nothing differs. Recorded is the file as it
// was recorded before this fetch: the row that stands for its sample and
// URL now, the last of its chain of superseding rows, with its path, the id
// it supersedes and its declared Size, MD5 and SHA256.
type Redeclaration struct {
	Done     bool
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

// SaveFile records a declared file the first time it is seen, with a first
// event that takes it from nothing to pending. A file already recorded keeps
// its row and its journal: the row that stands for its sample and URL is
// the one no other row superseded, whatever f names, and Recorded says
// where it is. What it returns says whether the source now declares
// another size, MD5 or SHA-256 for it. A file that is not done takes the
// new declaration, which is what its download will be judged against, and
// each change is an advisory discrepancy. A done file is never written: its
// declaration stays the one its bytes were downloaded against, and only a
// declared value that is new or different counts as a change, for the
// caller to compare with the bytes. When the row that stands for the file
// was superseded before its download ended, f is recorded in its place.
func (r *Run) SaveFile(ctx context.Context, f File) (Redeclaration, error) {
	rel, err := fsaccess.Rel(secret.NewName(r.s.root).Raw, f.Name.Raw)
	if err != nil {
		return Redeclaration{}, fmt.Errorf("file %s: %w", f.Name, err)
	}
	var out Redeclaration
	err = r.write(ctx, lazy, func(ctx context.Context, tx *sql.Tx, run int64) error {
		out = Redeclaration{Recorded: f}
		head, found, err := currentRow(ctx, tx, r.s.name.Raw, f.Sample, f.URL)
		switch {
		case err != nil:
			return err
		case !found:
			return insertFile(ctx, tx, run, f, rel, r.s.timestamp(), "declared by the source")
		case head.status == string(model.StatusSuperseded):
			f = f.InPlaceOf(head.id)
			out.Recorded = f
			rel, err := fsaccess.Rel(secret.NewName(r.s.root).Raw, f.Name.Raw)
			if err != nil {
				return err
			}
			return insertFile(ctx, tx, run, f, rel, r.s.timestamp(), "declared by the source in place of "+string(head.id))
		}
		recorded := f
		recorded.Name = head.name
		recorded.Supersedes = head.supersedes
		recorded.Size, recorded.MD5, recorded.SHA256 = head.size.Int64, head.md5.String, head.sha256.String
		if recorded.ID() != head.id {
			return fmt.Errorf("file %s: its id is not the one its sample, URL and supersedes give (%s)", head.id, recorded.ID())
		}
		out.Done = head.status == string(model.StatusDone)
		out.Recorded = recorded
		out.Changes = declarationChanges(recorded, f, out.Done)
		if len(out.Changes) == 0 || out.Done {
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
	id          FileID
	status      string
	name        secret.Name
	supersedes  FileID
	size        sql.NullInt64
	md5, sha256 sql.NullString
}

func currentRow(ctx context.Context, tx *sql.Tx, root func(fsaccess.FSAccess) string, sample SampleID, url secret.Endpoint) (row, bool, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id, status, coalesce(path, ''), coalesce(supersedes, ''), size_expected, md5_expected, sha256_expected
		FROM files AS f WHERE sample_id = ? AND url = ? AND NOT EXISTS (SELECT 1 FROM files WHERE supersedes = f.id)`, string(sample), url.String())
	if err != nil {
		return row{}, false, err
	}
	defer rows.Close()
	var found []row
	for rows.Next() {
		var h row
		var rel string
		if err := rows.Scan(&h.id, &h.status, &rel, &h.supersedes, &h.size, &h.md5, &h.sha256); err != nil {
			return row{}, false, err
		}
		h.name = secret.NewName(fsaccess.Resolve(root, filepath.FromSlash(rel)))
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
// (RELIABILITY.md M2, SPEC §4 done → superseded), in one transaction
// committed at once: the row f.Supersedes goes from done to superseded with
// the reason, keeping its root, its path and its bytes, and f is recorded
// as a new file, pending, with the declaration of the source now and a
// path of its own. A row that is not done is refused before anything is
// written, and the run goes on; the same check runs again inside the
// transaction, where a failure means another writer changed the row and
// stops the run, as does a new file at the path of a row already recorded.
func (r *Run) Supersede(ctx context.Context, f File, reason string) error {
	if f.Supersedes == "" {
		return fmt.Errorf("file %s supersedes no file", f.Name)
	}
	if !model.CanTransition(model.StatusDone, model.StatusSuperseded) {
		return fmt.Errorf("the state machine has no transition from done to superseded")
	}
	rel, err := fsaccess.Rel(secret.NewName(r.s.root).Raw, f.Name.Raw)
	if err != nil {
		return fmt.Errorf("file %s: %w", f.Name, err)
	}
	var status string
	err = r.s.db.QueryRowContext(ctx, `SELECT status FROM files WHERE id = ? AND sample_id = ? AND url = ?`, string(f.Supersedes), string(f.Sample), f.URL.String()).Scan(&status)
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
			at, string(f.Supersedes), string(f.Sample), f.URL.String())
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
		id, string(f.Sample), f.URL.String(), query, rel, rel+".part", nullable(f.Format), declaredSize(f.Size),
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
	var out []Change
	for _, c := range values {
		if c.Recorded == c.Declared || (done && c.Declared == "") {
			continue
		}
		out = append(out, c)
	}
	return out
}

// Digests is the digests fact of SPEC §3: the hashes and the size the single
// read computed, which facts.Result carries as fields.
const DigestsVersion = "digests-1"

func digestsFact(res facts.Result) (model.Fact, error) {
	raw, err := json.Marshal(struct {
		MD5    string `json:"md5"`
		SHA256 string `json:"sha256"`
		Size   int64  `json:"size"`
	}{res.MD5Hex(), res.SHA256Hex(), res.Size})
	return model.Fact{Kind: "digests", ExtractorVersion: DigestsVersion, Value: raw}, err
}

// SaveFacts records the facts of one read, indexed by the root of the
// content, kind and extractor version. A fact already recorded for that key
// is kept as it is: a fact is a pure function of the content.
func (r *Run) SaveFacts(ctx context.Context, res facts.Result) error {
	digests, err := digestsFact(res)
	if err != nil {
		return err
	}
	all := append([]model.Fact{digests}, res.Facts...)
	root := res.RootHex()
	return r.write(ctx, lazy, func(ctx context.Context, tx *sql.Tx, run int64) error {
		at := r.s.timestamp()
		for _, f := range all {
			if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO facts (root, kind, extractor_version, value, extracted_at, run_id) VALUES (?, ?, ?, ?, ?, ?)`,
				root, f.Kind, f.ExtractorVersion, []byte(f.Value), at, run); err != nil {
				return err
			}
		}
		return nil
	})
}

// Facts returns the facts recorded for a root.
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
