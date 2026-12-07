package store

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
)

// Declared is what a file was recorded with: the declaration its bytes are
// judged against. A size of 0 and an empty checksum are not declared.
type Declared struct {
	Size   int64
	MD5    string
	SHA256 string
	Reads  *int64
	Bases  *int64
}

// FileRecord is a file of the study as the store holds it: where it is,
// its status, its declaration, the root and the chaining values of its
// verified groups, and what its last read that passed recorded. Name is
// the absolute path, Path the one relative to the study root. Size is -1
// while no group is known. Baseline is nil and LastVerifiedAt empty for a
// file no read has verified.
type FileRecord struct {
	ID             FileID
	Source         string
	Experiment     string
	Sample         string
	Name           secret.Name
	Path           secret.Name
	Status         model.Status
	Expected       Declared
	Root           string
	Groups         []string
	Size           int64
	Baseline       *Baseline
	LastVerifiedAt string
	Supersedes     FileID
}

// Files returns every file of the study, by experiment, sample and path.
func (s *Store) Files(ctx context.Context) ([]FileRecord, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT f.id, e.source, e.id, sm.accession, f.path, f.status,
		f.size_expected, f.md5_expected, f.sha256_expected, f.reads_expected, f.bases_expected,
		f.blake3_root, f.last_verified_at, f.verified_size, f.verified_mtime, f.verified_inode, f.supersedes
		FROM files f JOIN samples sm ON sm.id = f.sample_id JOIN experiments e ON e.id = sm.experiment_id
		ORDER BY e.id, sm.accession, f.path, f.created_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []FileRecord
	index := map[FileID]int{}
	for rows.Next() {
		var (
			f                                FileRecord
			path, md5, sha256, root, at, mt  sql.NullString
			supersedes                       sql.NullString
			size, reads, bases, vsize, inode sql.NullInt64
			status                           string
		)
		if err := rows.Scan(&f.ID, &f.Source, &f.Experiment, &f.Sample, &path, &status, &size, &md5, &sha256, &reads, &bases,
			&root, &at, &vsize, &mt, &inode, &supersedes); err != nil {
			return nil, err
		}
		f.Status = model.Status(status)
		f.Path = secret.NewName(path.String)
		f.Name = secret.NewName(fsaccess.Resolve(s.name.Raw, filepath.FromSlash(path.String)))
		f.Expected = Declared{Size: size.Int64, MD5: md5.String, SHA256: sha256.String}
		if reads.Valid {
			f.Expected.Reads = &reads.Int64
		}
		if bases.Valid {
			f.Expected.Bases = &bases.Int64
		}
		f.Root, f.LastVerifiedAt, f.Supersedes, f.Size = root.String, at.String, FileID(supersedes.String), -1
		if vsize.Valid && mt.Valid && inode.Valid {
			f.Baseline = &Baseline{Size: vsize.Int64, MTime: mt.String, Inode: inode.Int64}
		}
		index[f.ID] = len(out)
		out = append(out, f)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	groups, err := s.db.QueryContext(ctx, `SELECT file_id, idx, byte_offset, size, cv FROM file_groups ORDER BY file_id, idx`)
	if err != nil {
		return nil, err
	}
	defer groups.Close()
	for groups.Next() {
		var id FileID
		var idx int
		var offset, size int64
		var cv sql.NullString
		if err := groups.Scan(&id, &idx, &offset, &size, &cv); err != nil {
			return nil, err
		}
		i, ok := index[id]
		if !ok || idx != len(out[i].Groups) {
			return nil, fmt.Errorf("group %d of file %s does not follow the groups before it", idx, id)
		}
		out[i].Groups = append(out[i].Groups, cv.String)
		out[i].Size = offset + size
	}
	return out, groups.Err()
}

// Finding is what a read of a done file found against what the store
// holds: the field of its row in discrepancies, what was recorded and what
// the read observed.
type Finding struct {
	Field    string
	Declared string
	Observed string
}

// MarkStale takes a done file to stale (SPEC §4: reverification detected a
// change), in one transaction and committed at once, as a fatal event is:
// the event with its reason, the groups that diverge marked diverged in
// file_groups with the chaining value verified when the file was
// downloaded kept beside them, and a fatal row of discrepancies. A file
// that is not done is refused.
func (r *Run) MarkStale(ctx context.Context, id FileID, diverging []int, f Finding) error {
	return r.write(ctx, fatal, func(ctx context.Context, tx *sql.Tx, run int64) error {
		at := r.s.timestamp()
		res, err := tx.ExecContext(ctx, `UPDATE files SET status = 'stale', updated_at = ? WHERE id = ? AND status = 'done'`, at, string(id))
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			return fmt.Errorf("file %s is not done, so it cannot become stale (%d rows, %v)", id, n, err)
		}
		reason := f.Field + ": " + f.Observed
		if _, err := tx.ExecContext(ctx, `INSERT INTO file_events (run_id, file_id, from_status, to_status, reason, occurred_at) VALUES (?, ?, 'done', 'stale', ?, ?)`,
			run, string(id), reason, at); err != nil {
			return err
		}
		for _, g := range diverging {
			if _, err := tx.ExecContext(ctx, `UPDATE file_groups SET state = 'diverged' WHERE file_id = ? AND idx = ?`, string(id), g); err != nil {
				return err
			}
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO discrepancies (run_id, experiment_id, file_id, field, declared, observed, severity, created_at)
			VALUES (?, (SELECT sm.experiment_id FROM files f JOIN samples sm ON sm.id = f.sample_id WHERE f.id = ?), ?, ?, ?, ?, 'fatal', ?)`,
			run, string(id), string(id), f.Field, nullable(f.Declared), nullable(f.Observed), at)
		return err
	})
}

// GroupList names group indices as a person reads them: "groups 2, 5 and
// 7 of 9", counting from 0 as file_groups does.
func GroupList(groups []int, total int) string {
	parts := make([]string, len(groups))
	for i, g := range groups {
		parts[i] = strconv.Itoa(g)
	}
	word := "groups "
	if len(groups) == 1 {
		word = "group "
	}
	list := strings.Join(parts, ", ")
	if n := len(parts); n > 1 {
		list = strings.Join(parts[:n-1], ", ") + " and " + parts[n-1]
	}
	return fmt.Sprintf("%s%s of %d", word, list, total)
}

// SaveFinding records a check that a read of a done file failed, with the
// severity of the assertion; it stays open until a later read of the file
// passes (MarkVerified). A finding a verify already holds open for the same
// file and field is not recorded again: a second read of the same content
// fails the same check.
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

// ExperimentRecord is an experiment of the study as the store holds it:
// the number of files the source declared at the last fetch (-1 when none
// recorded it) and the hash of the set of their identities (empty when
// none recorded it).
type ExperimentRecord struct {
	ID                string
	Source            string
	Type              string
	FetchedAt         string
	ExpectedFileCount int
	ExpectedSetHash   string
	Samples           []string
}

// Experiments returns every experiment of the study, by id, each with the
// accessions of every sample recorded for it, in the order they were
// recorded, whether or not the source declared a file for it.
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
	return out, samples.Err()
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

// OpenDiscrepancies returns every row of discrepancies not resolved, the
// most severe first, then in the order they were written.
func (s *Store) OpenDiscrepancies(ctx context.Context) ([]OpenDiscrepancy, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT r.step, coalesce(d.experiment_id, ''), coalesce(d.file_id, ''), d.field, coalesce(d.declared, ''), coalesce(d.observed, ''), d.severity, d.created_at
		FROM discrepancies d JOIN tool_runs r ON r.id = d.run_id
		WHERE d.resolved = 0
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

// ParseTime reads a timestamp the store wrote, such as last_verified_at.
func ParseTime(v string) (time.Time, error) { return time.Parse(timeLayout, v) }
