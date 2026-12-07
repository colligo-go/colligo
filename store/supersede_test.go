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
	if _, err := run.SaveSourceSet(ctx, "PRJ1", member); err != nil {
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
	change, err := run.SaveSourceSet(ctx, "PRJ1", member)
	if err != nil {
		t.Fatal(err)
	}
	if len(change.Added) != 0 || len(change.Removed) != 0 {
		t.Fatalf("change %+v: a superseding row is the same member of the set", change)
	}
}
