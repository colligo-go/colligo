package heavy

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/internal/store"
	"github.com/colligo-go/colligo/internal/verifier"
)

func (c *cli) verify(args ...string) (int, string, string) {
	c.t.Helper()
	var stdout, stderr bytes.Buffer
	code := Verify(args, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func (c *cli) fetched() {
	c.t.Helper()
	if code, stdout, stderr := c.fetch("--config", c.conf, "ena:PRJEB0001"); code != verifier.ExitOK {
		c.t.Fatalf("fetch exit %d\n%s\n%s", code, stdout, stderr)
	}
}

func (c *cli) flipKeepingStat(rel string, offset int64) {
	c.t.Helper()
	path := filepath.Join(c.dir, filepath.FromSlash(rel))
	info, err := os.Stat(path)
	if err != nil {
		c.t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		c.t.Fatal(err)
	}
	data[offset] ^= 0xff
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		c.t.Fatal(err)
	}
	if _, err := f.WriteAt(data[offset:offset+1], offset); err != nil {
		c.t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		c.t.Fatal(err)
	}
	if err := os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
		c.t.Fatal(err)
	}
}

type verifyOutput struct {
	Mode    string         `json:"mode"`
	Counts  map[string]int `json:"counts"`
	NotDone int            `json:"not_done"`
	Files   []struct {
		Path    string `json:"path"`
		Outcome string `json:"outcome"`
		Groups  []int  `json:"diverging_groups"`
		Read    int64  `json:"bytes_read"`
	} `json:"files"`
	ExitCode int `json:"exit_code"`
}

func TestVerifyWithoutAStudyDatabaseSaysWhereItLookedAndPointsAtCheck(t *testing.T) {
	c := newCLI(t, publicENA)
	code, _, stderr := c.verify("--config", c.conf)
	if code != verifier.ExitUsage || !strings.Contains(stderr, filepath.Join(c.dir, "study.db")) || !strings.Contains(stderr, "colligo check --expected") {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if _, err := os.Stat(filepath.Join(c.dir, "study.db")); err == nil {
		t.Fatal("verify created a database")
	}
}

func TestVerifyGatesOnTheStatAndRecordsItsRun(t *testing.T) {
	c := newCLI(t, publicENA)
	c.fetched()
	code, stdout, stderr := c.verify("--config", c.conf, "--json")
	var doc verifyOutput
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		t.Fatalf("%v\n%s\n%s", err, stdout, stderr)
	}
	if code != verifier.ExitOK || doc.Mode != "gated" || doc.Counts["unchanged"] != 2 || doc.Counts["verified"] != 0 || doc.ExitCode != 0 {
		t.Fatalf("exit %d document %+v", code, doc)
	}
	code, stdout, _ = c.verify("--config", c.conf)
	if code != verifier.ExitOK || !strings.Contains(stdout, "2 files were not read") || !strings.Contains(stdout, "a stat is not a verification") || !strings.Contains(stdout, "NOTHING FOUND") {
		t.Fatalf("exit %d\n%s", code, stdout)
	}
	code, stdout, _ = c.verify("--config", c.conf, "--deep")
	if code != verifier.ExitOK || !strings.Contains(stdout, "2 verified") || !strings.Contains(stdout, "✓ VERIFIED") {
		t.Fatalf("exit %d\n%s", code, stdout)
	}
	db, err := sql.Open("sqlite", "file:"+filepath.Join(c.dir, "study.db")+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var shape string
	var exit int
	if err := db.QueryRow(`SELECT argv_shape, exit_code FROM tool_runs WHERE step = 'verify' ORDER BY id DESC LIMIT 1`).Scan(&shape, &exit); err != nil || shape != "verify --config <value> --deep" || exit != 0 {
		t.Fatalf("run %q exit %d (%v)", shape, exit, err)
	}
}

func TestVerifyDeepFindsAByteTheGateCannotSee(t *testing.T) {
	c := newCLI(t, publicENA)
	c.fetched()
	rel := "ena/PRJEB0001/SRR0000001_2.fastq.gz"
	c.flipKeepingStat(rel, 40)
	if code, stdout, _ := c.verify("--config", c.conf); code != verifier.ExitOK {
		t.Fatalf("the gate saw a change that kept the stat: exit %d\n%s", code, stdout)
	}
	code, stdout, _ := c.verify("--config", c.conf, "--deep", "--permissive")
	if code != verifier.ExitFatal || !strings.Contains(stdout, rel+"  stale: group 0 of 1 no longer match") || !strings.Contains(stdout, "✗ FAILED  a file changed, is gone or no longer matches what was verified  exit 2") {
		t.Fatalf("exit %d\n%s", code, stdout)
	}
	code, stdout, _ = c.verify("--config", c.conf, "--json")
	var doc verifyOutput
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		t.Fatal(err)
	}
	if code != verifier.ExitFatal || doc.NotDone != 0 || doc.Counts["stale"] != 1 || len(doc.Files) != 2 || doc.Files[1].Outcome != "stale" || doc.Files[1].Read != 0 {
		t.Fatalf("after the file went stale: exit %d %+v", code, doc)
	}
}

func TestVerifyFailsEveryNightUntilFetchRepairsTheFile(t *testing.T) {
	c := newCLI(t, publicENA)
	c.fetched()
	rel := "ena/PRJEB0001/SRR0000001_2.fastq.gz"
	c.flipKeepingStat(rel, 40)
	for night := range 3 {
		if code, stdout, _ := c.verify("--config", c.conf, "--scrub"); code != verifier.ExitFatal || !strings.Contains(stdout, "✗ "+rel+"  stale: ") || !strings.Contains(stdout, "group 0 of 1 no longer matches") {
			t.Fatalf("night %d: exit %d\n%s", night, code, stdout)
		}
	}
	if code, stdout, _ := c.verify("--config", c.conf, "--scrub", "--quiet"); code != verifier.ExitFatal || !strings.HasPrefix(stdout, "✗ FAILED") {
		t.Fatalf("--quiet: exit %d\n%s", code, stdout)
	}
	if err := os.Remove(filepath.Join(c.dir, filepath.FromSlash(rel))); err != nil {
		t.Fatal(err)
	}
	c.fetched()
	if code, stdout, _ := c.verify("--config", c.conf, "--scrub"); code != verifier.ExitOK || !strings.Contains(stdout, "✓ VERIFIED") {
		t.Fatalf("after fetch downloaded it again: exit %d\n%s", code, stdout)
	}
}

func TestVerifyTrustMtimeNeverExitsZero(t *testing.T) {
	c := newCLI(t, publicENA)
	c.fetched()
	code, stdout, _ := c.verify("--config", c.conf, "--trust-mtime")
	if code != verifier.ExitQuick || !strings.Contains(stdout, "QUICK") {
		t.Fatalf("exit %d\n%s", code, stdout)
	}
}

func TestVerifyUsageErrors(t *testing.T) {
	c := newCLI(t, publicENA)
	c.fetched()
	for _, args := range [][]string{
		{"--config", c.conf, "--deep", "--trust-mtime"},
		{"--config", c.conf, "reads.fastq.gz"},
		{"--config", c.conf, "--jobs", "0"},
		{"--no-such-flag"},
	} {
		if code, _, stderr := c.verify(args...); code != verifier.ExitUsage || stderr == "" {
			t.Errorf("%v: exit %d, %q", args, code, stderr)
		}
	}
	if code, _, stderr := c.verify("-h"); code != verifier.ExitOK || !strings.Contains(stderr, "usage: colligo verify") {
		t.Errorf("help: exit %d", code)
	}
}

func TestAnInterruptedVerifyIsReportedWithTheCommandThatResumesIt(t *testing.T) {
	in := &store.Interruption{Step: "verify", StartedAt: "2026-12-06T10:00:00Z", NotVerified: 4}
	got := strings.Join(interruption(in, &fetchSettings{configFile: "colligo.toml"}), "\n")
	if !strings.Contains(got, "the verify started at 2026-12-06T10:00:00Z was killed before it ended; 4 files under custody were not verified by it") || !strings.HasSuffix(got, "to resume: colligo verify --config colligo.toml") {
		t.Fatalf("got %s", got)
	}
}

func TestAnInterruptedVerifyTellsWhatToDoWithStaleFilesAndFilesNotDone(t *testing.T) {
	in := &store.Interruption{Step: "verify", StartedAt: "2026-12-06T10:00:00Z", NotVerified: 2, Stale: 1, NotDone: 1, Experiments: []store.ExperimentRef{{Source: "ena", ID: "PRJEB1"}}}
	got := strings.Join(interruption(in, &fetchSettings{configFile: "colligo.toml"}), "\n")
	for _, want := range []string{"1 file is not done (ena:PRJEB1), which colligo fetch downloads", "1 file is stale", "no command repairs it", "removing it lets colligo fetch download it again", "to resume: colligo verify --config colligo.toml"} {
		if !strings.Contains(got, want) {
			t.Fatalf("no %q in %s", want, got)
		}
	}
	only := &store.Interruption{Step: "verify", StartedAt: "2026-12-06T10:00:00Z", Stale: 2}
	if got := strings.Join(interruption(only, &fetchSettings{}), "\n"); strings.Contains(got, "to resume") || !strings.Contains(got, "2 files are stale") {
		t.Fatalf("%s: verify resumes nothing when only stale files are left", got)
	}
}
