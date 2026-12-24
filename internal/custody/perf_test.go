package custody

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/colligo-go/colligo/internal/facts"
	"github.com/colligo-go/colligo/internal/store"
	"github.com/colligo-go/colligo/secret"
)

func largeStudy(t *testing.T, files, groups int) *study {
	t.Helper()
	s := &study{t: t, root: t.TempDir()}
	s.db = secret.NewName(filepath.Join(s.root, "study.db"))
	st, err := store.Open(context.Background(), s.db, store.WithStudy("test", "public"))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", "file:"+filepath.Join(s.root, "study.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := tx.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	at := time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
	size := int64(groups) * facts.GroupSize
	exec(`INSERT INTO sources (id, classification, declared_at) VALUES ('ena', 'public', ?)`, at)
	exec(`INSERT INTO experiments (id, source, type, declared_at, fetched_at, expected_file_count, status) VALUES ('PRJEB1', 'ena', 'rnaseq', ?, ?, ?, 'pending')`, at, at, files)
	for i := range files {
		run := fmt.Sprintf("SRR%07d", i)
		if err := os.WriteFile(s.path(run), nil, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Truncate(s.path(run), size); err != nil {
			t.Fatal(err)
		}
		b, err := store.StatBaseline(secret.NewName(s.path(run)))
		if err != nil {
			t.Fatal(err)
		}
		exec(`INSERT INTO samples (id, experiment_id, accession, role, confidence) VALUES (?, 'PRJEB1', ?, 'signal', 'observed')`, run, run)
		exec(`INSERT INTO files (id, sample_id, origin, url, path, path_part, format, size_expected, blake3_root, status, attempts, last_verified_at, verified_size, verified_mtime, verified_inode, created_at, updated_at)
			VALUES (?, ?, 'fetched', ?, ?, ?, 'fastq.gz', ?, ?, 'done', 1, ?, ?, ?, ?, ?, ?)`, run, run, "https://x/"+run, run, run+".part", size, run, at, b.Size, b.MTime, b.Inode, at, at)
	}
	exec(`WITH RECURSIVE n(idx) AS (SELECT 0 UNION ALL SELECT idx + 1 FROM n WHERE idx + 1 < ?)
		INSERT INTO file_groups (file_id, idx, byte_offset, size, cv, state) SELECT f.id, idx, idx * ?, ?, hex(randomblob(32)), 'verified' FROM files f, n`, groups, facts.GroupSize, facts.GroupSize)
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestPerformanceSecondRunOfTenThousandFiles(t *testing.T) {
	if os.Getenv("COLLIGO_PERF") == "" {
		t.Skip("set COLLIGO_PERF=1 to run the performance benchmark")
	}
	const files, groups, goal = 10_000, 100, 5 * time.Second
	s := largeStudy(t, files, groups)
	start := time.Now()
	res := s.verify(Options{Workers: 2})
	took := time.Since(start)
	t.Logf("verify of %d unchanged files of %d groups: %v", files, groups, took)
	if res.Counts()[Unchanged] != files || took > goal {
		t.Errorf("counts %v in %v, want every file unchanged within %v", res.Counts(), took, goal)
	}
	st, _ := s.open("status")
	start = time.Now()
	report, err := Status(context.Background(), st, StatusOptions{Window: 90 * 24 * time.Hour})
	took = time.Since(start)
	t.Logf("status of the same study: %v", took)
	if err != nil || len(report.Files) != files || took > goal {
		t.Errorf("%d files in %v (%v), want %d within %v", len(report.Files), took, err, files, goal)
	}
}
