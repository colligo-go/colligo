package heavy

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/internal/verifier"
	"github.com/colligo-go/colligo/source/ensembl"
)

const twoReferences = "[study]\nname = \"ref\"\ndb = \"study.db\"\n\n[sources.gencode]\nclassification = \"public\"\n\n[sources.ensembl]\nclassification = \"public\"\n\n[sources.lab]\nclassification = \"public\"\n"

func withGENCODEAndEnsembl(t *testing.T) *cli {
	t.Helper()
	c, other := referenceCLI(t, ensembl.New(), ensemblRelease(t)), releaseCLI(t, "45", "(GRCh38), version 45 (Ensembl 111)")
	if err := os.WriteFile(c.conf, []byte(twoReferences), 0o644); err != nil {
		t.Fatal(err)
	}
	other.dir, other.conf = c.dir, c.conf
	for release, from := range map[string]*cli{"ensembl:homo_sapiens-116": c, "gencode:45": other} {
		if code, stdout, stderr := from.fetch("--config", c.conf, release); code != verifier.ExitOK {
			t.Fatalf("%s: exit %d\n%s%s", release, code, stdout, stderr)
		}
	}
	return c
}

func (c *cli) made(rel string, parents ...string) []string {
	args := []string{"--source", "lab", "--experiment", "index", "--sample", "star", "--format", "star", "--builder", "STAR", "--builder-version", "2.7.11b", "--params", "--sjdbOverhang 99"}
	for _, p := range parents {
		args = append(args, "--derived-from", filepath.Join(c.dir, filepath.FromSlash(p)))
	}
	return append(args, c.put(rel, []byte("made as "+rel)))
}

const (
	genomeOfGENCODE     = "gencode/GENCODE_45/GRCh38.primary_assembly.genome.fa.gz"
	annotationOfGENCODE = "gencode/GENCODE_45/gencode.v45.annotation.gtf.gz"
	annotationOfEnsembl = "ensembl/homo_sapiens-116/Homo_sapiens.GRCh38.116.gtf.gz"
)

func TestAGenomeOfGENCODEAndAnAnnotationOfEnsemblMakeNoFile(t *testing.T) {
	c := withGENCODEAndEnsembl(t)
	code, stdout, stderr := c.adopt(c.made("made/index", genomeOfGENCODE, annotationOfEnsembl)...)
	if code != verifier.ExitFatal || stdout != "" {
		t.Fatalf("exit %d\n%s%s", code, stdout, stderr)
	}
	contains(t, stderr, "colligo adopt: its parents do not name the chromosomes alike: chr1 in "+filepath.Join(c.dir, filepath.FromSlash(genomeOfGENCODE))+", as UCSC and GENCODE do, and 1 in "+filepath.Join(c.dir, filepath.FromSlash(annotationOfEnsembl))+", as Ensembl does; ", "\nnothing was adopted\n")
	if code, stdout, _ := c.adopt(append([]string{"--permissive"}, c.made("made/index", genomeOfGENCODE, annotationOfEnsembl)...)...); code != verifier.ExitFatal {
		t.Errorf("--permissive: exit %d\n%s", code, stdout)
	}
	if _, stdout, _ := c.status("--config", c.conf); strings.Contains(stdout, "lab:index") {
		t.Errorf("something of it was recorded:\n%s", stdout)
	}
}

func TestAFileMadeHereIsTakenWithWhatItWasMadeFrom(t *testing.T) {
	c := withGENCODEAndEnsembl(t)
	args := c.made("made/index", genomeOfGENCODE, annotationOfGENCODE)
	code, stdout, stderr := c.adopt(args...)
	if code != verifier.ExitOK || stderr != "" {
		t.Fatalf("exit %d\n%s%s", code, stdout, stderr)
	}
	contains(t, stdout, "colligo adopt lab:index: 1 file, 18 bytes read: 1 adopted\n",
		"  · made by STAR 2.7.11b from "+genomeOfGENCODE+", "+annotationOfGENCODE+"\n",
		"  ! 1 file is in a format colligo does not read (star): only the hashes are kept, and the content was not checked\n",
		"✓ UNDER CUSTODY")
	if strings.Contains(stdout, "arrived whole") {
		t.Errorf("a file made here never arrived:\n%s", stdout)
	}
	type derivation struct {
		Builder, Classification string
		Version                 string `json:"builder_version"`
		Params                  string `json:"params_hash"`
		BuiltAt                 string `json:"built_at"`
		Parents                 []struct{ Path, Outdated string }
	}
	var doc struct{ Derivation *derivation }
	_, stdout, _ = c.adopt(append([]string{"--json"}, args...)...)
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil || doc.Derivation == nil {
		t.Fatalf("%v\n%s", err, stdout)
	}
	if d := doc.Derivation; d.Builder != "STAR" || d.Version != "2.7.11b" || d.Classification != "public" || len(d.Params) != 64 || len(d.Parents) != 2 || d.Parents[1].Path != annotationOfGENCODE {
		t.Errorf("%+v", d)
	}

	code, stdout, _ = c.status("--config", c.conf)
	if code != verifier.ExitOK {
		t.Fatalf("status: exit %d\n%s", code, stdout)
	}
	contains(t, stdout, "lab:index  complete: 1 file (no count declared) → 1 adopted → 0 verified\n",
		"  · 1 file was made from others of the study: its content is the one the study took\n",
		"COMPLETE  4 of 5 files verified within the window, 1 made from others; the source publishes only a sum of 16 bits for 2 of them  exit 0\n")
	if strings.Contains(stdout, "no checksum was given") || strings.Contains(stdout, "without a checksum") || strings.Contains(stdout, "out of date") {
		t.Errorf("status says of a file made here what it says of one that came:\n%s", stdout)
	}
	c.put("made/index", []byte("made another way"))
	if _, stdout, _ = c.status("--config", c.conf); strings.Contains(stdout, "made from others") {
		t.Errorf("status still answers for a file made here that changed:\n%s", stdout)
	}
	c.put("made/index", []byte("made as made/index"))
	if code, stdout, stderr := c.adopt(args...); code != verifier.ExitOK {
		t.Fatalf("with its content back: exit %d\n%s%s", code, stdout, stderr)
	}
	c.edit(`UPDATE files SET status = 'superseded' WHERE path = ?`, annotationOfGENCODE)
	_, stdout, _ = c.status("--config", c.conf)
	contains(t, stdout, "  ! made/index  out of date: it was made from "+annotationOfGENCODE+", and its source replaced it; make it again, under another name\n")
	var held struct {
		Files []struct {
			Path, Reason string
			Derivation   *derivation
		}
	}
	_, stdout, _ = c.status("--config", c.conf, "--json")
	if err := json.Unmarshal([]byte(stdout), &held); err != nil {
		t.Fatalf("%v\n%s", err, stdout)
	}
	for _, f := range held.Files {
		if made := f.Path == "made/index"; made != (f.Derivation != nil) || made && (f.Reason != "its content is the one adopted, and it was made from others of the study" || f.Derivation.BuiltAt == "" || f.Derivation.Parents[0].Outdated != "" || f.Derivation.Parents[1].Outdated != "its source replaced it") {
			t.Errorf("%s: %+v", f.Path, f.Derivation)
		}
	}
}

func TestAFileOfAParentThatTheStudyDoesNotAnswerForIsBlocking(t *testing.T) {
	c := withGENCODEAndEnsembl(t)
	stranger := c.put("stranger.fa", []byte(">chr1\nACGT\n"))
	for _, more := range [][]string{nil, {"--permissive"}} {
		code, stdout, stderr := c.adopt(append(more, c.made("made/index", genomeOfGENCODE, "stranger.fa")...)...)
		if code != verifier.ExitIncomplete || stdout != "" {
			t.Fatalf("%v: exit %d\n%s%s", more, code, stdout, stderr)
		}
		contains(t, stderr, "colligo adopt: what a file was made from has to be under the custody of the study\n"+stranger+": the study does not hold it; adopt it first\nnothing was adopted\n")
	}
	if code, stdout, stderr := c.adopt("--source", "lab", "--experiment", "genome", "--sample", "own", stranger); code != verifier.ExitOK {
		t.Fatalf("exit %d\n%s%s", code, stdout, stderr)
	}
	if code, stdout, stderr := c.adopt(c.made("made/index", genomeOfGENCODE, "stranger.fa")...); code != verifier.ExitOK {
		t.Fatalf("with every parent held: exit %d\n%s%s", code, stdout, stderr)
	}
	args := c.made("made/index", genomeOfGENCODE)
	if code, stdout, stderr := c.adopt(args...); code != verifier.ExitUsage || stdout != "" || !strings.Contains(stderr, "the study holds it as made in another way, which is never rewritten") {
		t.Errorf("made in another way: exit %d\n%s%s", code, stdout, stderr)
	}
}

func TestHowAFileWasMadeIsSaidWhole(t *testing.T) {
	c := newCLI(t, twoReferences)
	name := c.put("made/index", []byte("x"))
	all := map[string]string{"derived-from": name, "builder": "STAR", "builder-version": "2.7.11b", "params": ""}
	for left := range all {
		args := []string{"--source", "lab", "--experiment", "index", "--sample", "star", "--format", "star"}
		for flag, value := range all {
			if flag != left {
				args = append(args, "--"+flag, value)
			}
		}
		if code, stdout, stderr := c.adopt(append(args, name)...); code != verifier.ExitUsage || stdout != "" || !strings.Contains(stderr, "say together how a file was made, and --"+left+" was not given\nnothing was adopted\n") {
			t.Errorf("without --%s: exit %d\n%s%s", left, code, stdout, stderr)
		}
	}
	if code, _, stderr := c.adopt("--source", "lab", "--experiment", "index", "--sample", "star", "--builder", "STAR", name); code != verifier.ExitUsage || !strings.Contains(stderr, "--derived-from and --builder-version and --params was not given") {
		t.Errorf("with one of them: exit %d\n%s", code, stderr)
	}
}

func TestAFileIsAsRestrictedAsTheStrictestThatItWasMadeFrom(t *testing.T) {
	w := newRestricted(t)
	w.configure("\n[sources.lab]\nclassification = \"public\"\n")
	take := func(from, rel string, more ...string) string {
		t.Helper()
		name := w.put(rel, []byte(rel))
		w.do(verifier.ExitOK, Adopt, append([]string{"--config", w.conf, "--source", from, "--experiment", from + "-1", "--sample", "S1", "--format", "txt", name}, more...)...)
		return name
	}
	made := func(from, rel string, parents ...string) string {
		t.Helper()
		more := []string{"--builder", "cat", "--builder-version", "9.5", "--params", ""}
		for _, p := range parents {
			more = append(more, "--derived-from", p)
		}
		return take(from, rel, more...)
	}
	ward, open := take("clinic", "ward"), take("lab", "open")
	mixed := made("lab", "mixed", open, ward)
	made("lab", "again", mixed)
	made("lab", "only-open", open)
	made("clinic", "of-the-clinic", open)
	for rel, want := range map[string]string{"mixed": "restricted", "again": "restricted", "only-open": "public", "of-the-clinic": "restricted"} {
		var got string
		if w.query("SELECT classification FROM derived_files WHERE path = '"+rel+"'", &got); got != want {
			t.Errorf("%s is %s, want %s", rel, got, want)
		}
	}
}
