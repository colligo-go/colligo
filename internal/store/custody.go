package store

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/colligo-go/colligo/internal/facts"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
)

// Declared is what a file was recorded with: the declaration its bytes are
// judged against. A size of 0 and an empty checksum are not declared. BSDSum is
// known from the first read on, since a file is done only with the one declared.
type Declared struct {
	Size   int64
	MD5    string
	SHA256 string
	BSDSum string
	Reads  *int64
	Bases  *int64
}

// The origins of a file: downloaded by fetch, or taken by adopt.
const (
	OriginFetched = "fetched"
	OriginAdopted = "adopted"
)

const leftOut = `(f.origin = '` + OriginFetched + `' AND (f.id IN (SELECT file_id FROM discrepancies WHERE resolved = 0 AND field = '` + FileLeftOut + `' AND file_id IS NOT NULL)
	OR (sm.experiment_id, sm.accession) IN (SELECT experiment_id, declared FROM discrepancies WHERE resolved = 0 AND field = '` + runLeftOut + `')))`

const bsdSumKept = `(SELECT value FROM facts WHERE root = f.blake3_root AND kind = 'bsd_sum' ORDER BY extractor_version DESC LIMIT 1)`

func keptBSDSum(value []byte) (string, error) {
	if value == nil {
		return "", nil
	}
	return facts.BSDSumOf(value)
}

// FileRecord is a file as the store holds it: Name is absolute and Path relative to
// the study root. An adopted file has no URL, and one that no read verified no Baseline.
// The study goes without a LeftOut one, and one with a Derivation was made from others.
type FileRecord struct {
	ID             FileID
	Source         string
	Experiment     string
	Sample         string
	Role           string
	SourceStatus   string
	Origin         string
	Format         string
	Name           secret.Name
	Path           secret.Name
	URL            secret.Endpoint
	Status         model.Status
	Expected       Declared
	Root           string
	Baseline       *Baseline
	LastVerifiedAt string
	Supersedes     FileID
	LeftOut        bool
	Classification string
	Derivation     *Derivation
}

// Files returns every file of the study, and the ones left out of it, by
// experiment, sample and path.
func (s *Store) Files(ctx context.Context) ([]FileRecord, error) {
	derived, err := s.derivations(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT f.id, e.source, e.id, sm.accession, sm.role, coalesce(sm.source_status, ''), f.origin, coalesce(f.format, ''), coalesce(f.url, ''), f.path, f.status,
		f.size_expected, f.md5_expected, f.sha256_expected, f.reads_expected, f.bases_expected,
		f.blake3_root, f.last_verified_at, f.verified_size, f.verified_mtime, f.verified_inode, f.supersedes, `+bsdSumKept+`, `+leftOut+`, src.classification
		FROM files f JOIN samples sm ON sm.id = f.sample_id JOIN experiments e ON e.id = sm.experiment_id JOIN sources src ON src.id = e.source
		ORDER BY e.id, sm.accession, f.path, f.created_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []FileRecord
	for rows.Next() {
		var (
			f                                FileRecord
			path, md5, sha256, root, at, mt  sql.NullString
			supersedes                       sql.NullString
			size, reads, bases, vsize, inode sql.NullInt64
			status, url                      string
			sum                              []byte
		)
		if err := rows.Scan(&f.ID, &f.Source, &f.Experiment, &f.Sample, &f.Role, &f.SourceStatus, &f.Origin, &f.Format, &url, &path, &status, &size, &md5, &sha256, &reads, &bases,
			&root, &at, &vsize, &mt, &inode, &supersedes, &sum, &f.LeftOut, &f.Classification); err != nil {
			return nil, err
		}
		if f.Derivation = derived[f.ID]; f.Derivation != nil {
			f.Classification = f.Derivation.Classification
		}
		if f.URL, err = s.endpoint(url); err != nil {
			return nil, fmt.Errorf("file %s has a URL that cannot be read", f.ID)
		}
		f.Status = model.Status(status)
		if f.Name, f.Path, err = s.named(path.String); err != nil {
			return nil, fmt.Errorf("file %s: %w", f.ID, err)
		}
		f.Expected = Declared{Size: size.Int64, MD5: md5.String, SHA256: sha256.String}
		if f.Expected.BSDSum, err = keptBSDSum(sum); err != nil {
			return nil, fmt.Errorf("file %s: %w", f.ID, err)
		}
		if reads.Valid {
			f.Expected.Reads = &reads.Int64
		}
		if bases.Valid {
			f.Expected.Bases = &bases.Int64
		}
		f.Root, f.LastVerifiedAt, f.Supersedes = root.String, at.String, FileID(supersedes.String)
		if vsize.Valid && mt.Valid && inode.Valid {
			f.Baseline = &Baseline{Size: vsize.Int64, MTime: mt.String, Inode: inode.Int64}
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

func (s *Store) named(rel string) (name, path secret.Name, err error) {
	name = s.root.Join(s.Conceal(secret.NewName(rel)))
	path, err = name.Rel(s.root)
	return name, path, err
}

// Groups returns the chaining value of each 8 MiB group of a file and the
// size they cover, -1 when the store holds none. A study has millions of
// them, so they are read file by file, and only for a file that is read.
func (s *Store) Groups(ctx context.Context, id FileID) (cvs []string, size int64, err error) {
	rows, err := s.db.QueryContext(ctx, `SELECT idx, byte_offset, size, cv FROM file_groups WHERE file_id = ? ORDER BY idx`, string(id))
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	covered := int64(-1)
	for rows.Next() {
		var idx int
		var offset, length int64
		var cv sql.NullString
		if err := rows.Scan(&idx, &offset, &length, &cv); err != nil {
			return nil, 0, err
		}
		if idx != len(cvs) {
			return nil, 0, fmt.Errorf("group %d of file %s does not follow the groups before it", idx, id)
		}
		cvs, covered = append(cvs, cv.String), offset+length
	}
	return cvs, covered, rows.Err()
}

// VerifiedFractions returns, of each file whose groups the store holds, how many
// of them are as they were verified, from 0 to 1.
func (s *Store) VerifiedFractions(ctx context.Context) (map[FileID]float64, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT file_id, avg(state = 'verified') FROM file_groups GROUP BY file_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[FileID]float64{}
	for rows.Next() {
		var id FileID
		var fraction float64
		if err := rows.Scan(&id, &fraction); err != nil {
			return nil, err
		}
		out[id] = fraction
	}
	return out, rows.Err()
}

// Finding is what a read of a file under custody found against what the
// store holds: the field of its row in discrepancies, what was recorded and
// what the read observed.
type Finding struct {
	Field    string
	Declared string
	Observed string
}

// MarkStale takes a done or adopted file to stale in one transaction, committed
// at once as a fatal event is, and keeps the chaining values verified before. A
// file in another state is refused.
func (r *Run) MarkStale(ctx context.Context, id FileID, diverging []int, f Finding) error {
	return r.write(ctx, fatal, func(ctx context.Context, tx *sql.Tx, run int64) error {
		at := r.s.timestamp()
		var from string
		if err := tx.QueryRowContext(ctx, `SELECT status FROM files WHERE id = ? AND status IN ('done', 'adopted')`, string(id)).Scan(&from); err != nil {
			return fmt.Errorf("file %s is neither done nor adopted, so it cannot become stale: %w", id, err)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE files SET status = 'stale', updated_at = ? WHERE id = ?`, at, string(id)); err != nil {
			return err
		}
		if err := addEvent(ctx, tx, run, id, model.Status(from), model.StatusStale, f.Field+": "+f.Observed, at); err != nil {
			return err
		}
		for _, g := range diverging {
			if _, err := tx.ExecContext(ctx, `UPDATE file_groups SET state = 'diverged' WHERE file_id = ? AND idx = ?`, string(id), g); err != nil {
				return err
			}
		}
		return addDiscrepancy(ctx, tx, run, id, model.Assertion{ID: f.Field, Declared: f.Declared, Observed: f.Observed, Severity: model.Fatal}, at)
	})
}

// SaveFinding records a check that a read by verify failed. It stays open
// until a later read passes, and one already open for the same file and field
// is not repeated.
func (r *Run) SaveFinding(ctx context.Context, id FileID, f Finding, severity model.Severity) error {
	return r.write(ctx, lazy, func(ctx context.Context, tx *sql.Tx, run int64) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO discrepancies (run_id, experiment_id, file_id, field, declared, observed, severity, created_at)
			SELECT ?, (SELECT sm.experiment_id FROM files f JOIN samples sm ON sm.id = f.sample_id WHERE f.id = ?), ?, ?, ?, ?, ?, ?
			WHERE NOT EXISTS (SELECT 1 FROM discrepancies d JOIN tool_runs t ON t.id = d.run_id
				WHERE d.file_id = ? AND d.field = ? AND d.resolved = 0 AND t.step = 'verify')`,
			run, string(id), string(id), f.Field, nullable(f.Declared), nullable(f.Observed), string(severity), r.s.timestamp(), string(id), f.Field)
		return err
	})
}

// SaveChecks records the checks each file given failed when a fetch judged it
// with its pair and its run, in place of every blocking finding of a fetch or a
// recheck open on the file. A file that failed none keeps none open.
func (r *Run) SaveChecks(ctx context.Context, failed map[FileID][]model.Assertion) error {
	return r.replaceFindings(ctx, failed, `severity <> 'advisory' AND run_id IN (SELECT id FROM tool_runs WHERE step IN ('fetch', 'recheck'))`)
}

// ExperimentRecord is an experiment as the store holds it. ExpectedFileCount
// is -1 and ExpectedSetHash empty when no fetch recorded them.
type ExperimentRecord struct {
	ID                string
	Source            string
	Type              string
	FetchedAt         string
	ExpectedFileCount int
	ExpectedSetHash   string
	Samples           []string
	LeftOut           []LeftOut
}

// Experiments returns every experiment of the study, by id, each with the
// accessions of every sample recorded for it, whether or not the source
// declared a file for it, and what is left out of it, both as recorded.
func (s *Store) Experiments(ctx context.Context) ([]ExperimentRecord, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, source, type, coalesce(fetched_at, ''), coalesce(expected_file_count, -1), coalesce(expected_set_hash, '') FROM experiments ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ExperimentRecord
	for rows.Next() {
		var e ExperimentRecord
		if err := rows.Scan(&e.ID, &e.Source, &e.Type, &e.FetchedAt, &e.ExpectedFileCount, &e.ExpectedSetHash); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	index := map[string]int{}
	for i, e := range out {
		index[e.ID] = i
	}
	samples, err := s.db.QueryContext(ctx, `SELECT experiment_id, accession FROM samples ORDER BY rowid`)
	if err != nil {
		return nil, err
	}
	defer samples.Close()
	for samples.Next() {
		var experiment, accession string
		if err := samples.Scan(&experiment, &accession); err != nil {
			return nil, err
		}
		if i, ok := index[experiment]; ok {
			out[i].Samples = append(out[i].Samples, accession)
		}
	}
	if err := samples.Err(); err != nil {
		return nil, err
	}
	left, err := s.db.QueryContext(ctx, `SELECT experiment_id, field, declared, observed FROM discrepancies WHERE resolved = 0 AND field IN (?, ?) ORDER BY id`, runLeftOut, FileLeftOut)
	if err != nil {
		return nil, err
	}
	defer left.Close()
	for left.Next() {
		var experiment, field, name, reason string
		if err := left.Scan(&experiment, &field, &name, &reason); err != nil {
			return nil, err
		}
		l := LeftOut{Run: name, Reason: reason}
		if field == FileLeftOut {
			l = LeftOut{File: s.Conceal(s.root.Join(secret.NewName(name)).Base()), Reason: reason}
		}
		if i, ok := index[experiment]; ok {
			out[i].LeftOut = append(out[i].LeftOut, l)
		}
	}
	return out, left.Err()
}

// OpenDiscrepancy is a row of discrepancies not resolved, with the step of
// the run that wrote it.
type OpenDiscrepancy struct {
	Step       string
	Experiment string
	File       FileID
	Field      string
	Declared   string
	Observed   string
	Severity   model.Severity
	CreatedAt  string
}

// OpenDiscrepancies returns every row of discrepancies not resolved, but for
// what is open on a file left out of the study, the most severe first, then in
// the order they were written.
func (s *Store) OpenDiscrepancies(ctx context.Context) ([]OpenDiscrepancy, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT r.step, coalesce(d.experiment_id, ''), coalesce(d.file_id, ''), d.field, coalesce(d.declared, ''), coalesce(d.observed, ''), d.severity, d.created_at
		FROM discrepancies d JOIN tool_runs r ON r.id = d.run_id
		WHERE d.resolved = 0 AND (d.file_id IS NULL OR d.field = '`+FileLeftOut+`' OR d.file_id NOT IN (SELECT f.id FROM files f JOIN samples sm ON sm.id = f.sample_id WHERE `+leftOut+`))
		ORDER BY CASE d.severity WHEN 'fatal' THEN 0 WHEN 'blocking' THEN 1 ELSE 2 END, d.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []OpenDiscrepancy
	for rows.Next() {
		var d OpenDiscrepancy
		var severity string
		if err := rows.Scan(&d.Step, &d.Experiment, &d.File, &d.Field, &d.Declared, &d.Observed, &severity, &d.CreatedAt); err != nil {
			return nil, err
		}
		d.Severity = model.Severity(severity)
		out = append(out, d)
	}
	return out, rows.Err()
}

func ParseTime(v string) (time.Time, error) { return time.Parse(timeLayout, v) }
