package heavy

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/internal/enafake"
	"github.com/colligo-go/colligo/internal/sentineltest"
	"github.com/colligo-go/colligo/internal/store"
	"github.com/colligo-go/colligo/internal/verifier"
	"github.com/colligo-go/colligo/secret"
)

func (w *witness) open() *store.Store {
	w.t.Helper()
	st, err := store.Open(context.Background(), secret.NewName(filepath.Join(w.dir, "study.db")), store.WithStudy("trial", store.Restricted))
	if err != nil {
		w.t.Fatal(err)
	}
	return st
}

func (w *witness) configure(more string) {
	w.t.Helper()
	if err := os.WriteFile(w.conf, []byte(restrictedStudy+more), 0o600); err != nil {
		w.t.Fatal(err)
	}
}

func TestEveryTextThatFetchSaysOfARestrictedStudyIsConcealedOrIsOneOfColligo(t *testing.T) {
	w := newRestricted(t)
	st := w.open()
	defer st.Close()
	written := []string{
		"assetDoc.Assembly", "assetDoc.Confidence", "assetDoc.Kind", "assetDoc.Release",
		"experimentDoc.Error", "experimentDoc.Source",
		"failedDoc.ID", "failedDoc.Severity", "fileDoc.Error", "fileDoc.SourceChecksum", "fileDoc.Status",
		"setDoc.Message", "untoldDoc.Chemistry", "untoldDoc.Reason",
	}
	var e experimentDoc
	sentineltest.Fill(&e)
	e.Files[0].Failed = nil
	e.Failed[0].ID = "layout_mismatch"
	e.Failed[0].observation, e.notTaken = sentineltest.Text, sentineltest.Text
	conceal(st, &e, nil)
	for _, field := range sentineltest.Left(e) {
		if !slices.Contains(written, field) {
			t.Errorf("%s is shown as it is: conceal it, or list it here if colligo writes it or it names nothing", field)
		}
	}
}

func TestWhatStopsARestrictedStudyIsSaidWithoutItsNames(t *testing.T) {
	w := newRestricted(t)
	reads := func(base byte) []byte { return enafake.Gzip(t, enafake.FASTQ("S", 20, 50, base)) }
	fetch := func(want int, says string, args ...string) {
		t.Helper()
		contains(t, w.do(want, w.fetched, append([]string{"--config", w.conf}, args...)...), says)
	}
	w.configure("\n[experiments.PRJEB0009]\ntype = \"generic\"\n")
	w.ena.AddRun("PRJEB0009", "SRR0000009", "SINGLE", enafake.File{Base: canary + ".fastq.gz", Data: reads('A')})
	fetch(verifier.ExitOK, "every file is done", "ena:PRJEB0009")
	fetch(verifier.ExitUsage, "argument 2 is no accession", "ena:PRJEB0009", "nowhere:"+canary)

	w.ena.AddRun("PRJEB0009", "SRR0000010", "SINGLE", enafake.File{Base: canary + "_more.fastq.gz", Data: reads('C')})
	fetch(verifier.ExitIncomplete, "the source set changed", "ena:PRJEB0009")
	w.ena.AddRun("PRJEB0009", "SRR0000011", "SINGLE", enafake.File{Base: canary + strings.Repeat("n", 250) + ".fastq.gz", Data: reads('G')})
	fetch(verifier.ExitIncomplete, "", "ena:PRJEB0009")
	w.ena.AddRun("PRJEB0008", "SRR0000008", "SINGLE", enafake.File{Base: canary + "_gone.fastq.gz", Data: reads('T')})
	w.ena.Fail("SRR0000008", canary+"_gone.fastq.gz", 404)
	fetch(verifier.ExitIncomplete, "https://ftp.sra.ebi.ac.uk/[REDACTED]", "ena:PRJEB0008")

	w.configure("\n[experiments.PRJEB0009]\nleft_out = [\"" + canary + ".fastq.gz: " + canary + "\"]\ntype = \"rnaseq\"\n")
	fetch(verifier.ExitUsage, "2 keys that may name an experiment", "ena:PRJEB0009")
	w.configure("\n[experiments.PRJEB0009]\ntype = \"rnaseq\"\n")
	w.ena.Declare("SRR0000011", "library_strategy", "ATAC-seq")
	fetch(verifier.ExitIncomplete, "library_mismatch", "ena:PRJEB0009")
	w.configure("")
	file := w.put("clinic/a.fastq.gz", reads('A'))
	list := w.put("clinic/list.csv", []byte("path,sample\n"+filepath.Join(w.dir, canary+"_absent.fastq.gz")+",S1\n"))
	w.do(verifier.ExitUsage, Adopt, "--config", w.conf, "--source", "clinic", "--experiment", "C1", "--manifest", list)
	contains(t, w.do(verifier.ExitUsage, Adopt, "--config", w.conf, "--source", "clinic", "--experiment", "PRJEB0009", "--sample", "S1", file), "the study holds")
	from := []string{"--config", w.conf, "--source", "clinic", "--experiment", "C1", "--sample", "S1"}
	genome, annotation := w.put("clinic/"+canary+".fa", []byte(">chr1\nACGT\n")), w.put("clinic/"+canary+".gtf", []byte("1\thavana\tgene\t1\t4\t.\t+\t.\tgene_id \"G1\";\n"))
	w.do(verifier.ExitOK, Adopt, append(from, genome, annotation)...)
	made := append(from, "--builder", canary, "--builder-version", canary, "--params", canary, "--derived-from", genome, "--derived-from", annotation, file)
	contains(t, w.do(verifier.ExitFatal, Adopt, made...), "chr1 in parent 1, as UCSC and GENCODE do, and 1 in parent 2, as Ensembl does")

	st := w.open()
	run, err := st.BeginRun(context.Background(), store.RunMeta{Step: "fetch", ArgvShape: "fetch <accession>"})
	if err != nil {
		t.Fatal(err)
	}
	if err := run.End(verifier.ExitInterrupted); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	contains(t, w.do(verifier.ExitIncomplete, Status, "--config", w.conf, "--require-complete"), "to resume, run the same colligo fetch again")
	w.holdsNone("what the commands print", w.said.String(), map[string]string{"the sentinel": canary, "an accession": "PRJEB0", "a run": "SRR0", "the folder": w.dir, "the address": "/vol1/"})
}

func TestTheIdsOfAManifestTellNothingWithoutTheStudy(t *testing.T) {
	w := newRestricted(t)
	w.do(verifier.ExitOK, w.fetched, "--config", w.conf, "ena:PRJEB0001")
	out := filepath.Join(w.dir, "m.json")
	w.do(verifier.ExitOK, Manifest, "export", "--config", w.conf, "--out", out)
	exported, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	st := w.open()
	defer st.Close()
	files, err := st.Files(context.Background())
	if err != nil || len(files) != 2 {
		t.Fatalf("%d files (%v)", len(files), err)
	}
	for _, f := range files {
		if strings.Contains(string(exported), string(f.ID)) || !strings.Contains(string(exported), st.Shown(string(f.ID))) {
			t.Errorf("the manifest has the id that anyone can compute from the names: %s", f.ID)
		}
	}
}

func TestARestrictedReleaseIsTheOneItsFilesSay(t *testing.T) {
	restrictedHere(t)
	c := gencodeCLI(t)
	if err := os.Chmod(c.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	toml := "[study]\nname = \"ref\"\ndb = \"study.db\"\n\n[sources.gencode]\nclassification = \"public\"\n\n[sources.clinic]\nclassification = \"restricted\"\n"
	if err := os.WriteFile(c.conf, []byte(toml), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, said := c.fetch("--config", c.conf, "--json", "gencode:44")
	if code != verifier.ExitIncomplete {
		t.Fatalf("exit %d\n%s%s", code, out, said)
	}
	contains(t, out, `"kind": "gtf"`, `"kind": "fasta"`, `"release": "GENCODE 44"`)
	if strings.Contains(out, "gencode.v44") {
		t.Errorf("a name is shown:\n%s", out)
	}
}
