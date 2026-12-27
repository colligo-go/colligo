package store

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
)

func declareMade(t *testing.T, s *Store, run *Run, rel string, d *Derivation) (FileID, error) {
	t.Helper()
	sample := Sample{Experiment: "EXP1", Accession: "made", Role: "reference"}
	ids, err := run.DeclareAdopted(context.Background(), Experiment{ID: "EXP1", Source: "ega", Type: "unknown"}, []Sample{sample},
		[]AdoptedFile{{Sample: sample.ID(), Name: s.root.Join(secret.NewName(rel)), Derivation: d}})
	if err != nil {
		return "", err
	}
	return ids[0], nil
}

func recordOf(t *testing.T, s *Store, id FileID) FileRecord {
	t.Helper()
	files, err := s.Files(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if f.ID == id {
			return f
		}
	}
	t.Fatalf("the study does not hold %s", id)
	return FileRecord{}
}

func TestHowAFileWasMadeIsKeptWithItAndNeverRewritten(t *testing.T) {
	s, run := adoptRun(t)
	from := declareAdopted(t, s, run, "genome.fa", "annotation.gtf")
	made := Derivation{Parents: []FileID{from[1], from[0]}, Builder: "gffread", Version: "0.12.7", ParamsHash: "5f", BuiltAt: "2026-12-26T10:00:00Z", Classification: Restricted}
	id, err := declareMade(t, s, run, "merged.gtf", &made)
	if err != nil {
		t.Fatal(err)
	}
	later := made
	later.Version, later.Classification, later.Parents = "0.12.8", "public", from[:1]
	for _, d := range []*Derivation{&later, nil} {
		if again, err := declareMade(t, s, run, "merged.gtf", d); err != nil || again != id {
			t.Fatalf("declared again as %s (%v)", again, err)
		}
	}
	if got := recordOf(t, s, id); got.Derivation == nil || !reflect.DeepEqual(*got.Derivation, made) || got.Classification != Restricted {
		t.Fatalf("made by %+v, of a %s file", got.Derivation, got.Classification)
	}
	if got := recordOf(t, s, from[0]); got.Derivation != nil || got.Classification != "public" {
		t.Fatalf("one that came from outside was made by %+v, of a %s file", got.Derivation, got.Classification)
	}
	child, err := declareMade(t, s, run, "index.bin", &Derivation{Parents: []FileID{id, from[0]}, Builder: "STAR", Version: "2.7.11b", BuiltAt: made.BuiltAt, Classification: "public"})
	if err != nil {
		t.Fatal(err)
	}
	var kinds string
	if err := s.db.QueryRow(`SELECT group_concat(parent_kind, ' ') FROM (SELECT parent_kind FROM derived_parents WHERE derived_id = ? ORDER BY rowid)`, string(child)).Scan(&kinds); err != nil || kinds != "derived file" {
		t.Fatalf("its parents are %q (%v)", kinds, err)
	}
}

func TestADerivedFileHasTheContentThatItsAdoptionRead(t *testing.T) {
	s, run := adoptRun(t)
	from := declareAdopted(t, s, run, "genome.fa", "held.gtf")
	made := Derivation{Parents: from[:1], Builder: "gffread", Version: "0.12.7", BuiltAt: "2026-12-26T10:00:00Z", Classification: "public"}
	kept := func(id FileID) string {
		t.Helper()
		var format, root string
		if err := s.db.QueryRow(`SELECT coalesce(format, '-'), coalesce(blake3_root, '-') FROM derived_files WHERE id = ?`, string(id)).Scan(&format, &root); err != nil {
			t.Fatal(err)
		}
		return format + " " + root
	}
	id, err := declareMade(t, s, run, "merged.gtf", &made)
	if err != nil {
		t.Fatal(err)
	}
	if got := kept(id); got != "- -" {
		t.Fatalf("before its read it has %q", got)
	}
	read := readOf(t, "merged")
	want := "gtf " + read.RootHex()
	if err := run.SaveAdoption(context.Background(), id, Adoption{Status: model.StatusAdopted, Format: "gtf", Read: read}); err != nil {
		t.Fatal(err)
	}
	if got := kept(id); got != want {
		t.Fatalf("after its read it has %q, want %q", got, want)
	}
	if err := run.SaveAdoption(context.Background(), from[1], Adoption{Status: model.StatusAdopted, Format: "gtf", Read: read}); err != nil {
		t.Fatal(err)
	}
	held := Sample{Experiment: "EXP1", Accession: "S1", Role: "run"}
	if _, err := run.DeclareAdopted(context.Background(), Experiment{ID: "EXP1", Source: "ega", Type: "unknown"}, nil,
		[]AdoptedFile{{Sample: held.ID(), Name: s.root.Join(secret.NewName("held.gtf")), Derivation: &made}}); err != nil {
		t.Fatal(err)
	}
	if got := kept(from[1]); got != want {
		t.Fatalf("one that the study held before it knew how it was made has %q, want %q", got, want)
	}
}

func TestAFileThatCannotBeKeptWithItsParentsIsNotDeclared(t *testing.T) {
	s, run := adoptRun(t)
	from := declareAdopted(t, s, run, "genome.fa")
	_, err := declareMade(t, s, run, "merged.gtf", &Derivation{Parents: []FileID{from[0], from[0]}, Builder: "gffread", Version: "0.12.7", BuiltAt: "2026-12-26T10:00:00Z", Classification: "public"})
	if err == nil || !strings.Contains(err.Error(), "derived_parents") {
		t.Fatalf("got %v", err)
	}
	var rows int
	if err := s.db.QueryRow(`SELECT (SELECT count(*) FROM files WHERE path = 'merged.gtf') + (SELECT count(*) FROM derived_files)`).Scan(&rows); err != nil || rows != 0 {
		t.Fatalf("%d rows were left of it (%v)", rows, err)
	}
}
