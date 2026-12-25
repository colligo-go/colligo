package store

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
)

func replacing(f File, name string) File {
	next := f
	next.Supersedes = f.ID()
	next.MD5 = strings.Repeat("b", 32)
	next.Name = secret.NewName(filepath.Join(filepath.Dir(rawPath(f.Name)), string(next.ID())[:8], name))
	return next
}

func TestASupersededRowKeepsItsPlaceAndTheNewOneStandsForTheURL(t *testing.T) {
	s, run := runOn(t, freshName(t))
	ctx := context.Background()
	f := declaredFile(t, s, run)
	next := replacing(f, "SRR0000001_1.fastq.gz")
	if err := run.Supersede(ctx, next, "swapped"); err == nil {
		t.Fatal("a file that is not done was superseded")
	}
	if _, err := s.db.Exec(`UPDATE files SET status = 'done', blake3_root = 'r1' WHERE id = ?`, string(f.ID())); err != nil {
		t.Fatal(err)
	}
	if err := run.Supersede(ctx, next, "swapped"); err != nil {
		t.Fatal(err)
	}
	var status, path, root, reason string
	if err := s.db.QueryRow(`SELECT status, path, blake3_root, (SELECT reason FROM file_events WHERE file_id = files.id AND to_status = 'superseded') FROM files WHERE id = ?`, string(f.ID())).Scan(&status, &path, &root, &reason); err != nil {
		t.Fatal(err)
	}
	if status != "superseded" || path != "PRJ1/SRR0000001_1.fastq.gz" || root != "r1" || reason != "swapped" {
		t.Fatalf("old row %s %s %s %q: it keeps its path and root", status, path, root, reason)
	}
	var supersedes, newPath, newStatus string
	if err := s.db.QueryRow(`SELECT supersedes, path, status FROM files WHERE id = ?`, string(next.ID())).Scan(&supersedes, &newPath, &newStatus); err != nil {
		t.Fatal(err)
	}
	if supersedes != string(f.ID()) || newPath != "PRJ1/"+string(next.ID())[:8]+"/SRR0000001_1.fastq.gz" || newStatus != string(model.StatusPending) {
		t.Fatalf("new row %s %s %s", supersedes, newPath, newStatus)
	}
	re, err := run.SaveFile(ctx, f)
	if err != nil {
		t.Fatal(err)
	}
	if re.Recorded.ID() != next.ID() || re.Recorded.Name.String() != next.Name.String() || re.Recorded.MD5 != next.MD5 || re.Done {
		t.Fatalf("SaveFile found %+v: the row that stands for the sample and URL is the one no row superseded", re.Recorded)
	}
	if err := run.Supersede(ctx, next, "again"); err == nil {
		t.Fatal("a row was superseded twice")
	}
}

func TestTheSourceSetIsOfIdentitiesSoASupersedingRowChangesNothing(t *testing.T) {
	s, run := runOn(t, freshName(t))
	ctx := context.Background()
	f := declaredFile(t, s, run)
	member := []SetMember{{Identity: IdentityFor(f.Sample, f.URL), Label: secret.NewName("SRR0000001/SRR0000001_1.fastq.gz")}}
	if IdentityFor(f.Sample, f.URL) != FileIDFor(f.Sample, f.URL, "") {
		t.Fatal("the identity is not the id of the first row: the hash of every study fetched before would change")
	}
	if _, err := run.SaveSourceSet(ctx, "PRJ1", member, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE files SET status = 'done' WHERE id = ?`, string(f.ID())); err != nil {
		t.Fatal(err)
	}
	if err := run.Supersede(ctx, replacing(f, "SRR0000001_1.fastq.gz"), "swapped"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE experiments SET expected_set_hash = 'other'`); err != nil {
		t.Fatal(err)
	}
	change, err := run.SaveSourceSet(ctx, "PRJ1", member, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(change.Added) != 0 || len(change.Removed) != 0 {
		t.Fatalf("change %+v: a superseding row is the same member of the set", change)
	}
}

func fileRows(t *testing.T, s *Store) (int, string) {
	t.Helper()
	var n int
	var statuses string
	if err := s.db.QueryRow(`SELECT count(*), group_concat(status, ',') FROM files`).Scan(&n, &statuses); err != nil {
		t.Fatal(err)
	}
	return n, statuses
}

func TestSupersedeRefusesWhatIsNotASwapOfTheSameDoneFile(t *testing.T) {
	s, run := runOn(t, freshName(t))
	ctx := context.Background()
	f := declaredFile(t, s, run)
	if _, err := s.db.Exec(`UPDATE files SET status = 'done', blake3_root = 'r1' WHERE id = ?`, string(f.ID())); err != nil {
		t.Fatal(err)
	}
	otherURL, err := secret.NewEndpoint("https://ftp.sra.ebi.ac.uk/vol1/fastq/SRR000/SRR0000001/SRR0000001_2.fastq.gz")
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name   string
		change func(File) File
		want   string
	}{
		{"supersedes nothing", func(n File) File { n.Supersedes = ""; return n }, "supersedes no file"},
		{"another URL", func(n File) File { n.URL = otherURL; return n }, "not a file of the same sample and URL"},
		{"another sample", func(n File) File {
			n.Sample = Sample{Experiment: "PRJ1", Accession: "SRR0000002", Role: "run"}.ID()
			return n
		}, "not a file of the same sample and URL"},
		{"a path outside the study", func(n File) File { n.Name = secret.NewName(filepath.Join(t.TempDir(), "x.fastq.gz")); return n }, "outside"},
	}
	for _, c := range cases {
		next := c.change(replacing(f, "SRR0000001_1.fastq.gz"))
		err := run.Supersede(ctx, next, "swapped")
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Fatalf("%s: got %v, want an error with %q", c.name, err, c.want)
		}
		if n, statuses := fileRows(t, s); n != 1 || statuses != "done" {
			t.Fatalf("%s: %d rows (%s) after a refused supersede", c.name, n, statuses)
		}
	}
	if err := run.Supersede(ctx, replacing(f, "SRR0000001_1.fastq.gz"), "swapped"); err != nil {
		t.Fatalf("a refusal before the writer stopped the run: %v", err)
	}
}

func TestASupersedeTheRowNoLongerAllowsInsideTheTransactionStopsTheRun(t *testing.T) {
	s, run := runOn(t, freshName(t))
	ctx := context.Background()
	f := declaredFile(t, s, run)
	if _, err := s.db.Exec(`UPDATE files SET status = 'done', blake3_root = 'r1' WHERE id = ?`, string(f.ID())); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`CREATE TRIGGER another_writer BEFORE UPDATE OF status ON files WHEN NEW.status = 'superseded' BEGIN SELECT RAISE(IGNORE); END`); err != nil {
		t.Fatal(err)
	}
	err := run.Supersede(ctx, replacing(f, "SRR0000001_1.fastq.gz"), "swapped")
	if err == nil || !strings.Contains(err.Error(), "not a done file of the same sample and URL") {
		t.Fatalf("got %v: the write must assert the row again inside its transaction", err)
	}
	if n, statuses := fileRows(t, s); n != 1 || statuses != "done" {
		t.Fatalf("%d rows (%s): the transaction must leave no new row", n, statuses)
	}
	if err := run.SaveSample(ctx, Sample{Experiment: "PRJ1", Accession: "SRR0000002", Role: "run"}); err == nil {
		t.Fatal("the run went on after a failed write inside the writer")
	}
}

func TestASupersedingFileAtTheOldPathStopsTheRunAndKeepsTheOldRow(t *testing.T) {
	s, run := runOn(t, freshName(t))
	ctx := context.Background()
	f := declaredFile(t, s, run)
	if _, err := s.db.Exec(`UPDATE files SET status = 'done', blake3_root = 'r1' WHERE id = ?`, string(f.ID())); err != nil {
		t.Fatal(err)
	}
	next := replacing(f, "SRR0000001_1.fastq.gz")
	next.Name = f.Name
	if err := run.Supersede(ctx, next, "swapped"); err == nil {
		t.Fatal("a new file was recorded at the path of the file it supersedes")
	}
	if n, statuses := fileRows(t, s); n != 1 || statuses != "done" {
		t.Fatalf("%d rows (%s): the old row must stay done when the new one cannot be recorded", n, statuses)
	}
}
