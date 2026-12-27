package heavy

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/colligo-go/colligo/internal/custody"
	"github.com/colligo-go/colligo/internal/enafake"
	"github.com/colligo-go/colligo/internal/store"
	"github.com/colligo-go/colligo/internal/verifier"
)

func (c *cli) status(args ...string) (int, string, string) {
	c.t.Helper()
	var stdout, stderr bytes.Buffer
	code := Status(args, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

type statusOutput struct {
	Window      string `json:"window"`
	Complete    bool   `json:"complete"`
	Experiments []struct {
		Experiment string `json:"experiment"`
		Expected   *int   `json:"expected_files"`
		Declared   int    `json:"declared"`
		Downloaded int    `json:"downloaded"`
		Verified   int    `json:"verified"`
		Complete   bool   `json:"complete"`
		Samples    []struct {
			Accession string `json:"accession"`
		} `json:"samples"`
	} `json:"experiments"`
	Custody map[string]int `json:"custody"`
	Files   []struct {
		Path    string `json:"path"`
		Custody string `json:"custody"`
	} `json:"files"`
	Open          map[string]int `json:"open_discrepancies"`
	Discrepancies []struct {
		Field string  `json:"field"`
		Path  *string `json:"path"`
	} `json:"discrepancies"`
	ExitCode int `json:"exit_code"`
}

func TestStatusWithoutAStudyDatabaseCreatesNoneAndSaysWhereItLooked(t *testing.T) {
	c := newCLI(t, publicENA)
	code, stdout, stderr := c.status("--config", c.conf)
	if code != verifier.ExitUsage || stdout != "" || !strings.Contains(stderr, "no study database at "+filepath.Join(c.dir, "study.db")) {
		t.Fatalf("exit %d\n%s\n%s", code, stdout, stderr)
	}
	if _, err := os.Stat(filepath.Join(c.dir, "study.db")); err == nil {
		t.Fatal("status created a database")
	}
}

func TestStatusShowsTheFunnelAndRecordsItsRun(t *testing.T) {
	c := newCLI(t, publicENA)
	c.fetched()
	code, stdout, stderr := c.status("--config", c.conf, "--json")
	var doc statusOutput
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		t.Fatalf("%v\n%s\n%s", err, stdout, stderr)
	}
	if code != verifier.ExitOK || !doc.Complete || doc.Window != "90d" || len(doc.Experiments) != 1 || doc.Custody["verified"] != 2 || doc.ExitCode != 0 {
		t.Fatalf("exit %d %+v", code, doc)
	}
	e := doc.Experiments[0]
	if e.Experiment != "ena:PRJEB0001" || e.Expected == nil || *e.Expected != 2 || e.Declared != 2 || e.Downloaded != 2 || e.Verified != 2 || !e.Complete || len(e.Samples) != 1 {
		t.Fatalf("experiment %+v", e)
	}
	code, stdout, _ = c.status("--config", c.conf)
	if code != verifier.ExitOK || !strings.Contains(stdout, "ena:PRJEB0001  complete: 2 files (2 declared by the source) → 2 downloaded → 2 verified") || !strings.Contains(stdout, "✓ COMPLETE AND VERIFIED") {
		t.Fatalf("exit %d\n%s", code, stdout)
	}
	db, err := sql.Open("sqlite", "file:"+filepath.Join(c.dir, "study.db")+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var runs, exit int
	if err := db.QueryRow(`SELECT count(*), max(exit_code) FROM tool_runs WHERE step = 'status' AND ended_at IS NOT NULL`).Scan(&runs, &exit); err != nil || runs != 2 || exit != 0 {
		t.Fatalf("%d status runs, exit %d (%v)", runs, exit, err)
	}
}

func TestAScriptStopsAtAStudyThatIsNotComplete(t *testing.T) {
	c := newCLI(t, strings.Replace(publicENA, "[study]\n", "[study]\nmode = \"permissive\"\n", 1))
	c.fetched()
	const mate = "ena/PRJEB0001/SRR0000001_1.fastq.gz"
	asked := func(want int, verdict string) {
		t.Helper()
		code, stdout, stderr := c.status("--config", c.conf, "--require-complete")
		if code != want || !strings.HasSuffix(stdout, fmt.Sprintf("\n%s  exit %d\n", verdict, want)) {
			t.Errorf("exit %d, want %d and %q\n%s%s", code, want, verdict, stdout, stderr)
		}
		if step, shape, exit := c.lastRun(); step != "status" || shape != "status --config <value> --require-complete" || exit != want {
			t.Errorf("recorded %s, %q, exit %d", step, shape, exit)
		}
	}
	asked(verifier.ExitOK, "✓ COMPLETE AND VERIFIED  every file was read and passed within the window")

	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(filepath.Join(c.dir, mate), later, later); err != nil {
		t.Fatal(err)
	}
	asked(verifier.ExitIncomplete, "✗ INCOMPLETE  a file may have changed since its last read, and colligo verify reads it")
	if code, stdout, _ := c.verify("--config", c.conf); code != verifier.ExitOK {
		t.Fatalf("verify: exit %d\n%s", code, stdout)
	}
	asked(verifier.ExitOK, "✓ COMPLETE AND VERIFIED  every file was read and passed within the window")

	c.single("PRJEB0001", "SRR0000002")
	c.recheck()
	asked(verifier.ExitIncomplete, "✗ INCOMPLETE  not every declared file is downloaded")
	code, stdout, _ := c.status("--config", c.conf, "--require-complete", "--json")
	if exit, why := fieldOf(t, stdout, "exit_code"), fieldOf(t, stdout, "experiments", "reason"); code != verifier.ExitIncomplete || exit != "3" || why != `"noteverydeclaredfileisdownloaded"` || fieldOf(t, stdout, "complete") != "false" {
		t.Errorf("exit %d, and exit_code %s, reason %s in\n%s", code, exit, why, stdout)
	}
	code, stdout, _ = c.status("--config", c.conf)
	if code != verifier.ExitOK || !strings.HasSuffix(stdout, "\nINCOMPLETE  not every declared file is downloaded  exit 0 (3 with --require-complete)\n") {
		t.Errorf("exit %d without the flag\n%s", code, stdout)
	}
	if code, stdout, _ := c.fetch("--config", c.conf, "ena:PRJEB0001"); code != verifier.ExitOK {
		t.Fatalf("fetch: exit %d\n%s", code, stdout)
	}
	asked(verifier.ExitOK, "✓ COMPLETE AND VERIFIED  every file was read and passed within the window")
	_, stdout, _ = c.status("--config", c.conf, "--json")
	if why := fieldOf(t, stdout, "experiments", "reason"); why != "" {
		t.Errorf("a complete experiment has the reason %s", why)
	}

	if err := os.Remove(filepath.Join(c.dir, mate)); err != nil {
		t.Fatal(err)
	}
	asked(verifier.ExitFatal, "✗ FATAL  a file is gone or no longer matches what was verified")
}

func TestStatusSaysWhatScriboObservedOfAFileAfterThePipeline(t *testing.T) {
	c := newCLI(t, publicENA)
	c.fetched()
	if _, stdout, _ := c.status("--config", c.conf, "--json"); fieldOf(t, stdout, "files", "signals") != "[]" {
		t.Errorf("a file without a signal\n%s", stdout)
	}
	c.edit(store.InputSignalsDDL)
	signal := func(mate, kind, source, detail string) {
		c.edit(`INSERT INTO input_signals (run_id, input_root, signal, source, detail, created_at)
			SELECT 1, blake3_root, ?, ?, ?, '2026-12-25T10:00:00.000Z' FROM files WHERE path LIKE ?`, kind, source, detail, "%"+mate+".fastq.gz")
	}
	signal("_1", store.SignalIdentityConfirmed, "somalier", "{}")
	signal("_2", store.SignalIdentityConfirmed, "somalier", "{}")
	signal("_2", store.SignalIdentityConfirmed, "ngscheckmate", "{}")
	signal("_1", store.SignalSuspect, "outlier:mapped", `{"z":7}`)
	const mate = "ena/PRJEB0001/SRR0000001_1.fastq.gz"
	code, stdout, _ := c.status("--config", c.conf, "--require-complete")
	want := "  ? " + mate + "  verified, and suspect after the pipeline (outlier:mapped): {\"z\":7}\n" +
		"  ✓ the identity of 2 files was confirmed after the pipeline (ngscheckmate, somalier)\n" +
		"open discrepancies: 0 fatal, 0 blocking, 0 advisory\n" +
		"✓ COMPLETE AND VERIFIED  every file was read and passed within the window; 1 file is suspect  exit 0\n"
	if code != verifier.ExitOK || !strings.HasSuffix(stdout, want) {
		t.Errorf("exit %d\n%s", code, stdout)
	}
	_, stdout, _ = c.status("--config", c.conf, "--json")
	if got := fieldOf(t, stdout, "files", "signals"); got != `[{"signal":"identity_confirmed","source":"somalier","detail":"{}","at":"2026-12-25T10:00:00.000Z"},{"signal":"suspect","source":"outlier:mapped","detail":"{\"z\":7}","at":"2026-12-25T10:00:00.000Z"}]` {
		t.Errorf("signals %s", got)
	}

	signal("_1", store.SignalIdentityMismatch, "somalier", `{"relatedness":0.02}`)
	code, stdout, _ = c.status("--config", c.conf, "--require-complete")
	if code != verifier.ExitIncomplete || !strings.HasSuffix(stdout, "✗ INCOMPLETE  a file failed a check  exit 3\n") {
		t.Errorf("exit %d\n%s", code, stdout)
	}
	contains(t, stdout, "  ✗ "+mate+"  invalid: its content is the one verified, but its results are not of the individual that the study declares (identity_mismatch by somalier): {\"relatedness\":0.02}\n",
		"  ? "+mate+"  invalid, and suspect after the pipeline (outlier:mapped): ",
		"  ✓ the identity of 1 file was confirmed after the pipeline (ngscheckmate, somalier)\n")
	if code, stdout, _ := c.lock("--config", c.conf, "--out", filepath.Join(c.dir, "colligo.lock")); code != verifier.ExitIncomplete || !strings.Contains(stdout, "✗ "+mate+"  invalid: its content is the one verified, but its results are not of the individual") {
		t.Errorf("lock: exit %d\n%s", code, stdout)
	}

	signal("_1", store.SignalIdentityConfirmed, "somalier", `{"relatedness":0.99}`)
	if code, stdout, _ := c.status("--config", c.conf, "--require-complete"); code != verifier.ExitOK || !strings.HasSuffix(stdout, want) {
		t.Errorf("a mismatch that was taken back: exit %d\n%s", code, stdout)
	}
}

func TestASetThatTheSourceChangedIsCompleteOnceItWasAskedAgain(t *testing.T) {
	c := newCLI(t, publicENA)
	c.fetched()
	c.single("PRJEB0001", "SRR0000002")
	if code, stdout, _ := c.fetch("--config", c.conf, "ena:PRJEB0001"); code != verifier.ExitIncomplete || !strings.Contains(stdout, "3 of 3 files done") {
		t.Fatalf("fetch: exit %d\n%s", code, stdout)
	}
	code, stdout, _ := c.status("--config", c.conf, "--require-complete")
	if code != verifier.ExitIncomplete {
		t.Errorf("exit %d, and the fetch before it was blocking", code)
	}
	contains(t, stdout, "  blocking  source_set_added  ena:PRJEB0001: SRR0000002/SRR0000002.fastq.gz\n", "✗ INCOMPLETE  the source has changed the set of its files, and colligo recheck --upstream confirms that the study holds them  exit 3\n")
	if code, stdout, _ := c.recheck(); code != verifier.ExitOK {
		t.Fatalf("recheck: exit %d\n%s", code, stdout)
	}
	if code, stdout, _ := c.status("--config", c.conf, "--require-complete"); code != verifier.ExitOK || !strings.Contains(stdout, "✓ COMPLETE AND VERIFIED") {
		t.Errorf("exit %d after the recheck\n%s", code, stdout)
	}
}

func TestStatusIsFatalOnceVerifyFoundAFileDiverging(t *testing.T) {
	c := newCLI(t, publicENA)
	c.fetched()
	rel := "ena/PRJEB0001/SRR0000001_1.fastq.gz"
	c.flipKeepingStat(rel, 33)
	if code, stdout, _ := c.verify("--config", c.conf, "--deep"); code != verifier.ExitFatal {
		t.Fatalf("verify exit %d\n%s", code, stdout)
	}
	code, stdout, _ := c.status("--config", c.conf)
	for _, want := range []string{"incomplete: 2 files (2 declared by the source) → 1 downloaded → 1 verified", "✗ " + rel + "  invalid: a read found that it no longer matches", "open discrepancies: 1 fatal", "fatal  groups_diverged  " + rel + ": group 0 of 1", "✗ FATAL"} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("exit %d, no %q in\n%s", code, want, stdout)
		}
	}
	if code != verifier.ExitFatal {
		t.Fatalf("exit %d", code)
	}
	_, stdout, _ = c.status("--config", c.conf, "--json")
	var doc statusOutput
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Open["fatal"] != 1 || len(doc.Discrepancies) != 1 || doc.Discrepancies[0].Path == nil || *doc.Discrepancies[0].Path != rel || doc.Custody["invalid"] != 1 {
		t.Fatalf("document %+v", doc)
	}
}

func TestStatusReportsAnInterruptedFetch(t *testing.T) {
	c := newCLI(t, publicENA)
	c.fetched()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(c.dir, "study.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE files SET status = 'downloading' WHERE path LIKE '%_2.fastq.gz'`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE tool_runs SET ended_at = NULL, exit_code = NULL WHERE step = 'fetch'`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	code, stdout, _ := c.status("--config", c.conf)
	if code != verifier.ExitOK || !strings.Contains(stdout, "the fetch started at") || !strings.Contains(stdout, "to resume: colligo fetch --config "+c.conf+" ena:PRJEB0001") || !strings.Contains(stdout, "INCOMPLETE") {
		t.Fatalf("exit %d\n%s", code, stdout)
	}
}

func TestStatusUsageErrors(t *testing.T) {
	c := newCLI(t, publicENA)
	c.fetched()
	for _, args := range [][]string{{"--config", c.conf, "ena:PRJEB0001"}, {"--no-such-flag"}} {
		if code, _, stderr := c.status(args...); code != verifier.ExitUsage || stderr == "" {
			t.Errorf("%v: exit %d, %q", args, code, stderr)
		}
	}
	bad := filepath.Join(c.dir, "bad.toml")
	if err := os.WriteFile(bad, []byte(publicENA+"\n[verify]\nscrub_window = \"0d\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, _, stderr := c.status("--config", bad); code != verifier.ExitUsage || stderr == "" {
		t.Errorf("a window of 0 days: exit %d, %q", code, stderr)
	}
	if code, _, stderr := c.status("-h"); code != verifier.ExitOK || !strings.Contains(stderr, "usage: colligo status") {
		t.Errorf("help: exit %d", code)
	}
}

func TestAChangedSourceSetIsBlockingInFetchAndLeavesTheStudyIncomplete(t *testing.T) {
	c := newCLI(t, publicENA)
	c.ena.AddRun("PRJEB0001", "SRR0000002", "SINGLE",
		enafake.File{Base: "SRR0000002.fastq.gz", Data: enafake.Gzip(t, enafake.FASTQ("SRR0000002", 20, 60, 'G'))})
	c.fetched()
	c.ena.RemoveRun("PRJEB0001", "SRR0000002")
	code, stdout, _ := c.fetch("--config", c.conf, "ena:PRJEB0001")
	if code != verifier.ExitIncomplete || !strings.Contains(stdout, "✗ PRJEB0001: the source set changed since the last fetch or recheck: no longer declared ena/PRJEB0001/SRR0000002.fastq.gz") {
		t.Fatalf("exit %d\n%s", code, stdout)
	}
	code, stdout, _ = c.status("--config", c.conf)
	for _, want := range []string{"ena:PRJEB0001  incomplete: 3 files (2 declared by the source) → 3 downloaded → 3 verified; 1 run the source no longer lists: SRR0000002\n", "blocking  source_set_removed  ena/PRJEB0001/SRR0000002.fastq.gz", "SRR0000002: the source no longer lists it: no archive says that it withdrew it\n", "INCOMPLETE  the source no longer lists part of the study"} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("exit %d, no %q in\n%s", code, want, stdout)
		}
	}
	if code != verifier.ExitOK {
		t.Fatalf("exit %d", code)
	}
}

func TestASwapIsSupersededInFetchAndListedApartByStatus(t *testing.T) {
	c := newCLI(t, publicENA)
	c.ena.AddRun("PRJEB0001", "SRR0000002", "SINGLE",
		enafake.File{Base: "SRR0000002.fastq.gz", Data: enafake.Gzip(t, enafake.FASTQ("SRR0000002", 20, 60, 'G'))})
	c.fetched()
	c.ena.Swap("SRR0000002", "SRR0000002.fastq.gz", enafake.Gzip(t, enafake.FASTQ("SRR0000002", 20, 60, 'T')))
	code, stdout, _ := c.fetch("--config", c.conf, "ena:PRJEB0001")
	for _, want := range []string{"(PRJEB0001): 3 of 3 files done", "superseded: ", "the source swapped the file", "must run again"} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("exit %d, no %q in\n%s", code, want, stdout)
		}
	}
	if code != verifier.ExitIncomplete {
		t.Fatalf("exit %d: the run that finds a swap is blocking", code)
	}
	code, stdout, _ = c.status("--config", c.conf)
	if code != verifier.ExitOK || !strings.Contains(stdout, "~ ena/PRJEB0001/SRR0000002.fastq.gz  superseded by ena/PRJEB0001/") || !strings.Contains(stdout, "custody: 3 verified") || !strings.Contains(stdout, "COMPLETE AND VERIFIED") {
		t.Fatalf("exit %d\n%s", code, stdout)
	}
	_, stdout, _ = c.status("--config", c.conf, "--json")
	var doc struct {
		Superseded []struct {
			Path string  `json:"path"`
			By   *string `json:"superseded_by"`
		} `json:"superseded"`
		Files []struct{} `json:"files"`
	}
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Superseded) != 1 || doc.Superseded[0].Path != "ena/PRJEB0001/SRR0000002.fastq.gz" || doc.Superseded[0].By == nil || !strings.HasSuffix(*doc.Superseded[0].By, "/SRR0000002.fastq.gz") || len(doc.Files) != 3 {
		t.Fatalf("json %+v", doc)
	}
	if code, stdout, _ := c.fetch("--config", c.conf, "ena:PRJEB0001"); code != verifier.ExitOK {
		t.Fatalf("the fetch after the swap: exit %d\n%s", code, stdout)
	}
}

func TestAFileReplacedDuringItsDownloadLeavesNoAccessionStuck(t *testing.T) {
	c := newCLI(t, publicENA)
	c.ena.AddRun("PRJEB0002", "SRR0000003", "SINGLE",
		enafake.File{Base: "SRR0000003.fastq.gz", Data: enafake.Gzip(t, enafake.FASTQ("SRR0000003", 20, 60, 'G'))})
	c.fetched()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(c.dir, "study.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE files SET status = 'superseded' WHERE path LIKE '%_2.fastq.gz'`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	code, stdout, _ := c.status("--config", c.conf)
	if code != verifier.ExitOK || !strings.Contains(stdout, "~ ena/PRJEB0001/SRR0000001_2.fastq.gz  superseded: the source replaced it before its download ended; colligo fetch downloads the new one beside it") || !strings.Contains(stdout, "INCOMPLETE") {
		t.Errorf("status before the next fetch: exit %d\n%s", code, stdout)
	}
	code, stdout, stderr := c.fetch("--config", c.conf, "ena:PRJEB0001", "ena:PRJEB0002")
	if code != verifier.ExitOK || !strings.Contains(stdout, "(PRJEB0001): 2 of 2 files done") || !strings.Contains(stdout, "(PRJEB0002): 1 of 1 files done") {
		t.Fatalf("the next fetch, with another accession: exit %d\n%s%s", code, stdout, stderr)
	}
}

func TestTheJSONOfAnInterruptionCountsStaleFilesApart(t *testing.T) {
	r := custody.Report{Interrupted: &store.Interruption{Step: "verify", StartedAt: "2026-12-06T10:00:00Z", NotDone: 1, NotVerified: 2, Stale: 3}}
	out, err := json.Marshal(statusDocument(r, 0))
	if err != nil {
		t.Fatal(err)
	}
	if want := `"interrupted":{"step":"verify","started_at":"2026-12-06T10:00:00Z","cancelled":false,"running":false,"not_done":1,"not_adopted":0,"not_verified":2,"stale":3}`; !strings.Contains(string(out), want) {
		t.Fatalf("%s: want %s", out, want)
	}
}

func TestAStudyWithASampleWithoutFilesIsIncompleteInStatusAndSaysWhy(t *testing.T) {
	c := newCLI(t, publicENA)
	c.ena.AddRun("PRJEB0001", "ERR0000009", "SINGLE")
	c.fetch("--config", c.conf, "ena:PRJEB0001")
	code, stdout, _ := c.status("--config", c.conf)
	for _, want := range []string{
		"ena:PRJEB0001  incomplete: 2 files (2 declared by the source) → 2 downloaded → 2 verified; 1 sample without any file the source lists to download: ERR0000009",
		"  ERR0000009  0 → 0 → 0",
		"  blocking  run_without_files  ena:PRJEB0001: ERR0000009: the source lists no file to download",
		"INCOMPLETE  a sample has no file the source lists to download",
	} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("exit %d, no %q in\n%s", code, want, stdout)
		}
	}
	if strings.Contains(stdout, "COMPLETE AND VERIFIED") || code != verifier.ExitOK {
		t.Fatalf("exit %d\n%s", code, stdout)
	}
	_, stdout, _ = c.status("--config", c.conf, "--json")
	var doc struct {
		Complete    bool `json:"complete"`
		Experiments []struct {
			Complete bool `json:"complete"`
			Samples  []struct {
				Accession string `json:"accession"`
				Declared  int    `json:"declared"`
			} `json:"samples"`
			Empty []string `json:"samples_without_files"`
		} `json:"experiments"`
	}
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		t.Fatalf("%v\n%s", err, stdout)
	}
	e := doc.Experiments[0]
	if doc.Complete || e.Complete || len(e.Samples) != 2 || e.Samples[1].Accession != "ERR0000009" || e.Samples[1].Declared != 0 || len(e.Empty) != 1 || e.Empty[0] != "ERR0000009" {
		t.Fatalf("%+v", doc)
	}
}
