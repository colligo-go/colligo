package heavy

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/internal/custody"
	"github.com/colligo-go/colligo/internal/enafake"
	"github.com/colligo-go/colligo/internal/verifier"
)

const goneForGood = "the study is incomplete: the source no longer lists a run or a file above, and running colligo fetch again will not change that; to go on without it, name it in left_out, as colligo fetch -h shows\n"

func (c *cli) single(study, run string) {
	c.ena.AddRun(study, run, "SINGLE", enafake.File{Base: run + ".fastq.gz", Data: enafake.Gzip(c.t, enafake.FASTQ(run, 20, 60, 'G'))})
}

type unlistedOutput struct {
	Complete    bool `json:"complete"`
	Experiments []struct {
		Complete   bool            `json:"complete"`
		Unlisted   json.RawMessage `json:"runs_not_listed"`
		Undeclared []string        `json:"files_not_declared"`
	} `json:"experiments"`
}

func unlistedIn(t *testing.T, stdout string) (unlistedOutput, string) {
	t.Helper()
	var doc unlistedOutput
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		t.Fatalf("%v\n%s", err, stdout)
	}
	return doc, strings.Join(strings.Fields(string(doc.Experiments[0].Unlisted)), " ")
}

func TestARunWithdrawnAfterTheDownloadIsSaidByEveryFetchAndByStatus(t *testing.T) {
	c := newCLI(t, publicENA)
	c.single("PRJEB0001", "SRR0000002")
	c.fetched()
	c.ena.Withdraw("SRR0000002", "suppressed")
	for i := range 3 {
		code, stdout, _ := c.fetch("--config", c.conf, "ena:PRJEB0001")
		if code != verifier.ExitIncomplete || !strings.HasSuffix(stdout, goneForGood) || strings.Contains(stdout, "the source set changed since the last fetch or recheck") != (i == 0) {
			t.Fatalf("fetch %d: exit %d\n%s", i, code, stdout)
		}
		contains(t, stdout, "(PRJEB0001): 2 of 2 files done\n", "  ✗ SRR0000002  the source no longer lists it: the archive withdrew it (suppressed); colligo status lists it\n")
	}
	if code, stdout, _ := c.fetch("--config", c.conf, "--quiet", "--permissive", "ena:PRJEB0001"); code != verifier.ExitOK || !strings.Contains(stdout, "✗ SRR0000002  ") || !strings.HasSuffix(stdout, goneForGood) {
		t.Errorf("--quiet --permissive: exit %d\n%s", code, stdout)
	}
	_, stdout, _ := c.fetch("--config", c.conf, "--json", "ena:PRJEB0001")
	doc, unlisted := unlistedIn(t, stdout)
	if doc.Experiments[0].Complete || unlisted != `[ { "run": "SRR0000002", "source_status": "suppressed", "reason": "the source no longer lists it: the archive withdrew it (suppressed)" } ]` {
		t.Errorf("complete %v, %s", doc.Experiments[0].Complete, unlisted)
	}

	code, stdout, _ := c.status("--config", c.conf)
	if code != verifier.ExitOK {
		t.Errorf("exit %d", code)
	}
	contains(t, stdout,
		"ena:PRJEB0001  incomplete: 3 files (2 declared by the source) → 3 downloaded → 2 verified; 1 run the source no longer lists: SRR0000002\n",
		"  ✗ ena/PRJEB0001/SRR0000002.fastq.gz  invalid: the last fetch found source_status (blocking)\n",
		"open discrepancies: 0 fatal, 3 blocking, 0 advisory\n",
		"  blocking  source_accession_unlisted  ena:PRJEB0001: SRR0000002: the source no longer lists it: the archive withdrew it (suppressed)\n",
		"  blocking  source_status  ena/PRJEB0001/SRR0000002.fastq.gz: suppressed\n",
		"INCOMPLETE  the source no longer lists a run of the study ")
	_, stdout, _ = c.status("--config", c.conf, "--json")
	if doc, unlisted := unlistedIn(t, stdout); doc.Complete || doc.Experiments[0].Complete || unlisted != `[ "SRR0000002" ]` {
		t.Errorf("complete %v, %s", doc.Complete, unlisted)
	}
	if code, stdout, _ := c.lock("--out", filepath.Join(c.dir, "colligo.lock")); code != verifier.ExitIncomplete || !strings.Contains(stdout, "SRR0000002.fastq.gz  invalid: the last fetch found source_status (blocking)") {
		t.Errorf("lock: exit %d\n%s", code, stdout)
	}
}

func TestTheOnlyRunOfAnAccessionThatVanishedLeavesTheStudyIncomplete(t *testing.T) {
	c := newCLI(t, publicENA)
	c.single("SRR0000003", "SRR0000003")
	if code, stdout, stderr := c.fetch("--config", c.conf, "ena:SRR0000003"); code != verifier.ExitOK {
		t.Fatalf("exit %d\n%s%s", code, stdout, stderr)
	}
	c.ena.Withdraw("SRR0000003", "suppressed")
	for range 2 {
		code, stdout, _ := c.fetch("--config", c.conf, "ena:SRR0000003")
		if code != verifier.ExitIncomplete || !strings.HasSuffix(stdout, goneForGood) {
			t.Fatalf("exit %d\n%s", code, stdout)
		}
		contains(t, stdout, "  ✗ SRR0000003  the source no longer lists it: the archive withdrew it (suppressed); colligo status lists it\n")
	}
	_, stdout, _ := c.status("--config", c.conf)
	contains(t, stdout, "ena:SRR0000003  incomplete: 1 file (0 declared by the source) → 1 downloaded → 0 verified; 1 run the source no longer lists: SRR0000003\n", "INCOMPLETE  the source no longer lists a run of the study ")
	c.single("SRR0000003", "SRR0000003")
	c.fetch("--config", c.conf, "ena:SRR0000003")
	if code, stdout, _ := c.fetch("--config", c.conf, "ena:SRR0000003"); code != verifier.ExitOK {
		t.Errorf("the run is listed again: exit %d\n%s", code, stdout)
	}
	_, stdout, _ = c.status("--config", c.conf)
	contains(t, stdout, "open discrepancies: 0 fatal, 0 blocking, 0 advisory\n", "✓ COMPLETE AND VERIFIED")
}

func TestWhatIsNotKnownOfARunThatVanishedIsSaid(t *testing.T) {
	c := newCLI(t, publicENA)
	c.single("PRJEB0001", "SRR0000002")
	c.fetched()
	c.ena.Withdraw("SRR0000002", "suppressed")
	c.ena.ServeRunMembers(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) })
	code, stdout, _ := c.fetch("--config", c.conf, "ena:PRJEB0001")
	if code != verifier.ExitIncomplete || !strings.HasSuffix(stdout, goneForGood) {
		t.Fatalf("exit %d\n%s", code, stdout)
	}
	contains(t, stdout, "  ✗ SRR0000002  the source no longer lists it: the archive may have withdrawn it, and could not be asked: source ena: ")
	_, stdout, _ = c.status("--config", c.conf)
	contains(t, stdout, "→ 3 downloaded → 3 verified; 1 run the source no longer lists: SRR0000002\n", "SRR0000002: the source no longer lists it: the archive may have withdrawn it, and could not be asked: ", "INCOMPLETE  the source no longer lists a run of the study ")
}

func TestAnAccessionThatWasWithdrawnBeforeAnyFetchSaysSo(t *testing.T) {
	c := newCLI(t, publicENA)
	c.ena.Withdraw("SRR0000001", "suppressed")
	code, stdout, _ := c.fetch("--config", c.conf, "ena:SRR0000001")
	if code != verifier.ExitFatal {
		t.Errorf("exit %d", code)
	}
	contains(t, stdout, "colligo fetch ena:SRR0000001: ena SRR0000001: source ena: accession SRR0000001 not found: the archive withdrew it (suppressed)\n")
	_, stdout, _ = c.status("--config", c.conf)
	contains(t, stdout, "no experiment: colligo fetch or colligo adopt records one\n")
}

func TestAFileThatARunNoLongerDeclaresIsSaidByEveryFetchAndByStatus(t *testing.T) {
	c := newCLI(t, publicENA)
	c.fetched()
	c.ena.Publish("SRR0000001", enafake.File{Base: "SRR0000001_1.fastq.gz", Data: enafake.Gzip(t, enafake.FASTQ("SRR0000001", 20, 50, 'A'))})
	const file = "ena/PRJEB0001/SRR0000001_2.fastq.gz"
	for range 2 {
		code, stdout, _ := c.fetch("--config", c.conf, "ena:PRJEB0001")
		if code != verifier.ExitIncomplete || !strings.HasSuffix(stdout, goneForGood) {
			t.Fatalf("exit %d\n%s", code, stdout)
		}
		contains(t, stdout, "  ✗ "+file+"  the source lists its run and no longer declares this file; colligo status lists it\n")
	}
	_, stdout, _ := c.fetch("--config", c.conf, "--json", "ena:PRJEB0001")
	if doc, _ := unlistedIn(t, stdout); !reflect.DeepEqual(doc.Experiments[0].Undeclared, []string{file}) {
		t.Errorf("%+v", doc)
	}
	_, stdout, _ = c.status("--config", c.conf)
	contains(t, stdout, "ena:PRJEB0001  incomplete: 2 files (1 declared by the source) → 2 downloaded → 2 verified\n", "  blocking  source_set_removed  "+file+": ", "INCOMPLETE  the study holds a file that the source does not declare ")
	c.ena.Publish("SRR0000001")
	_, stdout, _ = c.fetch("--config", c.conf, "ena:PRJEB0001")
	contains(t, stdout, "  ✗ SRR0000001  the source lists no FASTQ file to download; colligo status lists it\n", "  ✗ "+file+"  the source lists its run and no longer declares this file; colligo status lists it\n")
}

func TestTheReasonOfAnIncompleteStudyIsTheOneThatIsLeft(t *testing.T) {
	gone := []string{"SRR0000002"}
	for reason, experiments := range map[string][]custody.ExperimentSummary{
		"the source no longer lists a run of the study":            {{ExpectedFileCount: 1, Declared: 2, Downloaded: 2, Unlisted: gone}},
		"the study holds a file that the source does not declare":  {{ExpectedFileCount: 1, Declared: 2, Downloaded: 2}, {ExpectedFileCount: 0, Adopted: 1, Declared: 2, Downloaded: 2}},
		"no source has declared how many files the experiment has": {{ExpectedFileCount: -1, Adopted: 2, Declared: 2, Downloaded: 2}},
		"not every declared file is downloaded":                    {{ExpectedFileCount: 1, Declared: 2, Downloaded: 1, Unlisted: gone}, {ExpectedFileCount: 1, Declared: 2, Downloaded: 1}, {ExpectedFileCount: 2, Declared: 1, Downloaded: 1}, {ExpectedFileCount: 2, Adopted: 2, Declared: 3, Downloaded: 3}},
		"not every adopted file is under custody":                  {{ExpectedFileCount: -1, Adopted: 2, Declared: 2, Downloaded: 1}},
		"the source returned a record that could not be used":      {{ExpectedFileCount: 1, Declared: 1, Downloaded: 1, Rejected: gone}},
		"a sample has no file the source lists to download":        {{ExpectedFileCount: 1, Declared: 1, Downloaded: 1, Empty: gone}},
	} {
		for _, e := range experiments {
			if got := incompleteWhy(custody.Report{Experiments: []custody.ExperimentSummary{e}}); got != reason {
				t.Errorf("%+v: %q, want %q", e, got, reason)
			}
		}
	}
}
