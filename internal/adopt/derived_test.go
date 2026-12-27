package adopt

import (
	"context"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"lukechampine.com/blake3"

	"github.com/colligo-go/colligo/internal/custody"
	"github.com/colligo-go/colligo/internal/store"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
)

const (
	ucscGenome        = ">chr1\nACGTACGT\n>chr2\nGGCC\n"
	ensemblGenome     = ">1\nACGTACGT\n>2\nGGCC\n"
	ucscAnnotation    = "chr1\tHAVANA\tgene\t1\t8\t.\t+\t.\tgene_id \"G1\";\n"
	ensemblAnnotation = "1\thavana\tgene\t1\t8\t.\t+\t.\tgene_id \"G1\";\n"
)

func (s *study) derive(d Derivation, files ...File) (Result, error) {
	s.t.Helper()
	var res Result
	var err error
	s.during("adopt", func(st *store.Store, run *store.Run) {
		res, err = Adopt(context.Background(), st, run, Request{Source: "ega", Classification: "public", Experiment: "EGAD1", Type: "unknown", Derivation: &d, Files: files}, Options{DB: s.db, Workers: 2})
	})
	return res, err
}

func (s *study) hold(rel, content string) secret.Name {
	s.t.Helper()
	name := s.write(rel, []byte(content))
	if f := s.adopt(File{Name: name, Sample: "genome"}).Files[0]; f.Severity != "" {
		s.t.Fatalf("%s: %s", rel, f.Reason)
	}
	return name
}

func gffread(parents ...secret.Name) Derivation {
	return Derivation{Parents: parents, Builder: "gffread", Version: "0.12.7", Params: "-T --keep-genes"}
}

func hashOf(params string) string {
	sum := blake3.Sum256([]byte(params))
	return hex.EncodeToString(sum[:])
}

func TestADerivedFileIsHeldWithWhatItWasMadeFrom(t *testing.T) {
	s := newStudy(t)
	genome, annotation := s.hold("genome.fa", ucscGenome), s.hold("annotation.gtf", ucscAnnotation)
	made := s.write("made/genes.gtf", []byte(ucscAnnotation+ucscAnnotation))
	written := time.Date(2026, 12, 20, 8, 30, 0, 5e8, time.UTC)
	if err := os.Chtimes(made.String(), written, written); err != nil {
		t.Fatal(err)
	}
	res, err := s.derive(gffread(annotation, genome), File{Name: made, Sample: "genes"})
	if err != nil || res.Files[0].Outcome != Adopted || res.Derivation == nil || len(res.Parents) != 2 || res.Parents[0].Path.String() != "annotation.gtf" {
		t.Fatalf("%+v (%v)", res, err)
	}
	records := s.records()
	got := records["made/genes.gtf"]
	want := store.Derivation{Parents: []store.FileID{records["annotation.gtf"].ID, records["genome.fa"].ID}, Builder: "gffread", Version: "0.12.7",
		ParamsHash: hashOf("-T --keep-genes"), BuiltAt: "2026-12-20T08:30:00.500000000Z", Classification: "public"}
	if d := got.Derivation; d == nil || !slices.Equal(d.Parents, want.Parents) || d.Builder != want.Builder || d.Version != want.Version || d.ParamsHash != want.ParamsHash || d.BuiltAt != want.BuiltAt || d.Classification != want.Classification {
		t.Fatalf("kept %+v, want %+v", d, want)
	}
	if got.Status != model.StatusAdopted || got.Origin != store.OriginAdopted || got.Baseline == nil {
		t.Fatalf("recorded %+v", got)
	}
	if strings.Contains(s.text(`SELECT group_concat(argv_shape || params_hash) FROM tool_runs, derived_files`), "keep-genes") {
		t.Error("the parameters are kept as they were given, and only their hash may be")
	}
	read := func() custody.FileResult {
		t.Helper()
		files := s.verify(custody.Deep).Files
		return files[slices.IndexFunc(files, func(f custody.FileResult) bool { return f.Path.String() == "made/genes.gtf" })]
	}
	if f := read(); f.Outcome != custody.Verified {
		t.Fatalf("as it was made: %+v", f)
	}
	s.damage("made/genes.gtf", 3)
	if f := read(); f.Outcome != custody.Stale || f.Severity != model.Fatal {
		t.Fatalf("after one byte of it changed: %+v", f)
	}
}

func TestAFileIsOfAReferenceOnlyWhenAllItWasMadeFromIs(t *testing.T) {
	s := newStudy(t)
	genome, reads := s.hold("genome.fa", ucscGenome), s.hold("reads.fa", ">r1\nACGT\n")
	s.edit(`INSERT INTO samples (id, experiment_id, accession, role, confidence) SELECT 'reference', experiment_id, 'GENCODE 44', 'reference', 'declared' FROM samples LIMIT 1`)
	s.edit(`UPDATE files SET sample_id = 'reference' WHERE path = 'genome.fa'`)
	for rel, c := range map[string]struct {
		parents []secret.Name
		want    string
	}{"index.txt": {[]secret.Name{genome}, "reference"}, "aligned.txt": {[]secret.Name{genome, reads}, "run"}, "counted.txt": {[]secret.Name{reads, genome}, "run"}} {
		if _, err := s.derive(gffread(c.parents...), File{Name: s.write(rel, []byte(rel)), Sample: rel, Format: "txt"}); err != nil {
			t.Fatal(err)
		}
		if got := s.records()[rel].Role; got != c.want {
			t.Errorf("%s is of a %s, want %s", rel, got, c.want)
		}
	}
}

func TestAFileIsMadeOnlyFromWhatTheStudyAnswersFor(t *testing.T) {
	s := newStudy(t)
	for _, rel := range []string{"good.fa", "changed.fa", "touched.fa", "gone.fa", "replaced.fa", "out.fa"} {
		s.hold(rel, ucscGenome+">"+rel+"\nACGT\n")
	}
	s.damage("changed.fa", 7)
	s.verify(custody.Deep)
	later := time.Now().Add(time.Hour)
	if err := errors.Join(os.Chtimes(s.name("touched.fa").String(), later, later), os.Remove(s.name("gone.fa").String())); err != nil {
		t.Fatal(err)
	}
	s.edit(`UPDATE files SET status = 'superseded' WHERE path = 'replaced.fa'`)
	s.edit(`UPDATE files SET origin = 'fetched', url = 'https://example.org/out.fa' WHERE path = 'out.fa'`)
	s.edit(`INSERT INTO discrepancies (run_id, experiment_id, file_id, field, declared, observed, severity, created_at) SELECT 1, 'EGAD1', id, 'file_left_out', path, 'a swap', 'advisory', '2026-12-26T12:00:00.000Z' FROM files WHERE path = 'out.fa'`)
	s.write("stranger.fa", []byte(ucscGenome))
	made := s.write("made.gtf", []byte(ucscAnnotation))
	before := s.text(`SELECT count(*) FROM files`) + " " + s.text(`SELECT count(*) FROM samples`)
	for rel, why := range map[string]string{
		"stranger.fa":    "the study does not hold it; adopt it first",
		"changed.fa":     "invalid: a read found that it no longer matches",
		"touched.fa":     "stale: its stat changed since its last read; colligo verify reads it",
		"gone.fa":        "stale: it is gone from its path",
		"replaced.fa":    "its source replaced it, and the study checks it no more",
		"out.fa":         "the configuration leaves it out of the study",
		"../outside.fa":  "it is outside the folder of the study",
		"never-there.fa": "the study does not hold it; adopt it first",
	} {
		_, err := s.derive(gffread(s.name("good.fa"), s.name(rel)), File{Name: made, Sample: "genes"})
		var unanswered *ParentError
		if !errors.As(err, &unanswered) || unanswered.Severity() != model.Blocking || len(unanswered.Problems) != 1 || !strings.HasPrefix(unanswered.Problems[0].Reason, why) || !strings.HasSuffix(unanswered.Problems[0].Name.String(), filepath.Base(rel)) {
			t.Errorf("%s: got %v, want %q", rel, err, why)
		}
	}
	if after := s.text(`SELECT count(*) FROM files`) + " " + s.text(`SELECT count(*) FROM samples`); after != before {
		t.Errorf("%s files and samples, and %s before: something was recorded", after, before)
	}
}

func TestAFileOfTwoThatNameTheChromosomesApartIsFatal(t *testing.T) {
	s := newStudy(t)
	names := map[string]secret.Name{}
	for rel, content := range map[string]string{"ucsc.fa": ucscGenome, "ensembl.fa": ensemblGenome, "ucsc.gtf": ucscAnnotation, "ensembl.gtf": ensemblAnnotation, "repeats.fa": ">AluY#SINE/Alu\nGGCC\n"} {
		names[rel] = s.hold(rel, content)
	}
	s.edit(`INSERT INTO facts (root, kind, extractor_version, value, extracted_at) SELECT blake3_root, 'seq_names', 'gtf-0', CAST('{"convention":"ucsc"}' AS BLOB), '2026-12-26T12:00:00.000Z' FROM files WHERE path = 'ensembl.gtf'`)
	made := File{Name: s.write("made.txt", []byte("made")), Sample: "made", Format: "txt"}
	for _, pair := range [][2]string{{"ucsc.fa", "ensembl.gtf"}, {"ensembl.fa", "ucsc.gtf"}, {"ensembl.gtf", "ucsc.gtf"}} {
		_, err := s.derive(gffread(names["repeats.fa"], names[pair[0]], names[pair[1]]), made)
		var mixed *NamingError
		if !errors.As(err, &mixed) || mixed.Severity() != model.Fatal || !strings.HasPrefix(filepath.Base(mixed.UCSC.String()), "ucsc.") || !strings.HasPrefix(filepath.Base(mixed.Ensembl.String()), "ensembl.") {
			t.Errorf("%v: got %v", pair, err)
		}
	}
	if _, held := s.records()["made.txt"]; held {
		t.Error("a file refused by its parents was recorded")
	}
	for i, pair := range [][2]string{{"ucsc.fa", "ucsc.gtf"}, {"ensembl.fa", "ensembl.gtf"}, {"ucsc.fa", "repeats.fa"}} {
		rel := "made" + string(rune('a'+i)) + ".txt"
		if _, err := s.derive(gffread(names[pair[0]], names[pair[1]]), File{Name: s.write(rel, []byte(rel)), Sample: "made", Format: "txt"}); err != nil {
			t.Errorf("%v: %v", pair, err)
		}
	}
}

func TestAProvenanceThatDoesNotSayHowAFileWasMadeIsRefused(t *testing.T) {
	s := newStudy(t)
	genome := s.hold("genome.fa", ucscGenome)
	made := s.write("made.gtf", []byte(ucscAnnotation))
	const unnamed = "the program that made a file and its version cannot be empty or hold a control character"
	for why, d := range map[string]Derivation{
		"no parent":      {Builder: "gffread", Version: "0.12.7"},
		"no builder":     {Parents: []secret.Name{genome}, Version: "0.12.7"},
		"a blank one":    {Parents: []secret.Name{genome}, Builder: "  ", Version: "0.12.7"},
		"no version":     {Parents: []secret.Name{genome}, Builder: "gffread"},
		"a line break":   {Parents: []secret.Name{genome}, Builder: "gffread", Version: "0.12.7\n✓ COMPLETE"},
		"one twice":      gffread(genome, genome),
		"from itself":    gffread(genome, made),
		"three problems": {Parents: []secret.Name{made, made}},
	} {
		_, err := s.derive(d, File{Name: made, Sample: "genes"})
		want := map[string][]string{
			"no parent":      {"a file that a program made was made from others: say which"},
			"one twice":      {genome.String() + ": it is given twice"},
			"from itself":    {made.String() + ": a file is not made from itself"},
			"three problems": {unnamed, made.String() + ": a file is not made from itself", made.String() + ": it is given twice"},
		}[why]
		if want == nil {
			want = []string{unnamed}
		}
		if got := reasons(t, err); !slices.Equal(got, want) {
			t.Errorf("%s: got %q, want %q", why, got, want)
		}
	}
	if err := Check(s.db, Request{Experiment: "EGAD1", Derivation: &Derivation{}, Files: []File{{Name: made, Sample: "genes"}}}); err == nil {
		t.Error("a request is not looked at whole before the study is opened")
	}
}

func TestHowAFileWasMadeIsNeverRewritten(t *testing.T) {
	s := newStudy(t)
	genome, annotation, other := s.hold("genome.fa", ucscGenome), s.hold("annotation.gtf", ucscAnnotation), s.hold("other.gtf", ucscAnnotation+ucscAnnotation)
	made := File{Name: s.write("made.gtf", []byte(ucscAnnotation)), Sample: "genes"}
	as := func(change func(*Derivation)) Derivation {
		d := gffread(genome, annotation)
		if change != nil {
			change(&d)
		}
		return d
	}
	if _, err := s.derive(as(nil), made); err != nil {
		t.Fatal(err)
	}
	first := *s.records()["made.gtf"].Derivation
	for why, change := range map[string]func(*Derivation){
		"another program":    func(d *Derivation) { d.Builder = "agat" },
		"another version":    func(d *Derivation) { d.Version = "0.12.8" },
		"other parameters":   func(d *Derivation) { d.Params = "" },
		"another parent":     func(d *Derivation) { d.Parents[1] = other },
		"one parent more":    func(d *Derivation) { d.Parents = append(d.Parents, other) },
		"one parent of less": func(d *Derivation) { d.Parents = d.Parents[:1] },
	} {
		_, err := s.derive(as(change), made)
		if got := reasons(t, err); len(got) != 1 || !strings.HasSuffix(got[0], "adopt a file that was made again under another name") {
			t.Errorf("%s: got %q", why, got)
		}
	}
	same := as(func(d *Derivation) { slices.Reverse(d.Parents) })
	if res, err := s.derive(same, made); err != nil || res.Files[0].Outcome != Unchanged {
		t.Fatalf("the same again, in another order: %+v (%v)", res, err)
	}
	if res := s.adopt(made); res.Files[0].Outcome != Unchanged || res.Derivation != nil {
		t.Fatalf("without saying how it was made: %+v", res)
	}
	if got := *s.records()["made.gtf"].Derivation; !slices.Equal(got.Parents, first.Parents) || got.ParamsHash != first.ParamsHash {
		t.Fatalf("kept %+v, and %+v at first", got, first)
	}
}

func TestAFileIsNotMadeFromOneThatWasMadeFromIt(t *testing.T) {
	s := newStudy(t)
	first := s.hold("first.gtf", ucscAnnotation)
	from := func(rel string, parents ...secret.Name) secret.Name {
		t.Helper()
		name := s.write(rel, []byte(rel))
		if _, err := s.derive(gffread(parents...), File{Name: name, Sample: "made", Format: "txt"}); err != nil {
			t.Fatal(err)
		}
		return name
	}
	second := from("second.txt", first)
	third := from("third.txt", second, first)
	for _, parent := range []secret.Name{second, third} {
		_, err := s.derive(gffread(parent), File{Name: first, Sample: "genome"})
		if got := reasons(t, err); len(got) != 1 || got[0] != first.String()+": what it would be made from was made from it" {
			t.Errorf("from %s: got %q", parent.Base(), got)
		}
	}
	genome := s.hold("genome.fa", ucscGenome)
	if res, err := s.derive(gffread(genome), File{Name: first, Sample: "genome"}); err != nil || res.Files[0].Outcome != Unchanged {
		t.Fatalf("one that the study held before it knew how it was made: %+v (%v)", res, err)
	}
	if d := s.records()["first.gtf"].Derivation; d == nil || len(d.Parents) != 1 {
		t.Fatalf("made by %+v", d)
	}
}
