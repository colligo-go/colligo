package heavy

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/internal/enafake"
	"github.com/colligo-go/colligo/internal/verifier"
)

const (
	willNotChange = "the study is incomplete: every file is downloaded and intact, but a check above failed, and running colligo fetch again will not change that\n"
	mayMove       = "the study is incomplete: see above; run colligo fetch again to resume what can move\n"
)

type failedOutput struct {
	Experiments []struct {
		Complete bool `json:"complete"`
		Files    []struct {
			Name   string `json:"name"`
			Status string `json:"status"`
			Failed []struct {
				ID       string `json:"id"`
				Severity string `json:"severity"`
				Declared string `json:"declared"`
				Observed string `json:"observed"`
			} `json:"failed"`
		} `json:"files"`
		Failed []struct {
			Run      string `json:"run"`
			ID       string `json:"id"`
			Severity string `json:"severity"`
			Declared string `json:"declared"`
			Observed string `json:"observed"`
		} `json:"failed"`
		Rejected []struct {
			Subject string `json:"subject"`
			Reason  string `json:"reason"`
		} `json:"records_rejected"`
	} `json:"experiments"`
}

func (c *cli) relative(out string) string {
	return strings.ReplaceAll(out, c.dir+string(filepath.Separator), "")
}

func (c *cli) unevenMates() {
	c.ena.Publish("SRR0000001",
		enafake.File{Base: "SRR0000001_1.fastq.gz", Data: enafake.Gzip(c.t, enafake.FASTQ("SRR0000001", 20, 50, 'A'))},
		enafake.File{Base: "SRR0000001_2.fastq.gz", Data: enafake.Gzip(c.t, enafake.FASTQ("SRR0000001", 19, 50, 'C'))})
}

func (c *cli) brokenAtTheSource() {
	c.ena.AddRun("PRJEB0001", "SRR0000002", "SINGLE",
		enafake.File{Base: "SRR0000002.fastq.gz", Data: enafake.Gzip(c.t, []byte("@SRR0000002.1\nACGT\n+\nFFF\n"))})
}

func (c *cli) recordThatCannotBeUsed() {
	c.ena.AddRun("PRJEB0001", "SRR0000002", "SINGLE",
		enafake.File{Base: "SRR0000002.fastq.gz", Data: enafake.Gzip(c.t, enafake.FASTQ("SRR0000002", 30, 50, 'G'))})
	c.ena.Declare("SRR0000002", "base_count", "many")
}

func TestFetchNamesWhatKeepsTheStudyIncomplete(t *testing.T) {
	for name, tc := range map[string]struct {
		spoil func(c *cli)
		lines []string
		last  string
		json  string
	}{
		"the bases of a run": {
			spoil: func(c *cli) { c.ena.Declare("SRR0000001", "base_count", "2400") },
			lines: []string{"  ✗ SRR0000001  count_mismatch: The content has 2000 bases over the 2 file(s) of run SRR0000001, but 2400 were expected.\n"},
			last:  willNotChange,
			json:  "run SRR0000001 count_mismatch blocking 2400 2000",
		},
		"a run the source condemned": {
			spoil: func(c *cli) { c.ena.Declare("SRR0000001", "status", "suppressed") },
			lines: []string{"  ✗ SRR0000001  source_status: The source marks run SRR0000001 as suppressed, not public.\n"},
			last:  willNotChange,
			json:  "run SRR0000001 source_status blocking public suppressed",
		},
		"the mates of a pair": {
			spoil: (*cli).unevenMates,
			lines: []string{
				"  ✗ ena/PRJEB0001/SRR0000001_1.fastq.gz  pair_count: The mates have a different number of reads: 20 against 19.\n",
				"  ✗ ena/PRJEB0001/SRR0000001_2.fastq.gz  pair_count: The mates have a different number of reads: 20 against 19.\n",
			},
			last: willNotChange,
			json: "file ena/PRJEB0001/SRR0000001_1.fastq.gz pair_count blocking 20 19\nfile ena/PRJEB0001/SRR0000001_2.fastq.gz pair_count blocking 20 19",
		},
		"a file broken at the source": {
			spoil: (*cli).brokenAtTheSource,
			lines: []string{"  ✗ ena/PRJEB0001/SRR0000002.fastq.gz  invalid: structure_invalid: The fastq structure is broken: quality length 3 differs from sequence length 4 (at byte 21).\n"},
			last:  mayMove,
			json:  "file ena/PRJEB0001/SRR0000002.fastq.gz structure_invalid blocking valid quality length 3 differs from sequence length 4 (at byte 21)",
		},
		"a record that cannot be used": {
			spoil: (*cli).recordThatCannotBeUsed,
			lines: []string{"  ✗ SRR0000002  the source returned a record that could not be used: base_count is not a non-negative integer; colligo status lists it\n"},
			last:  mayMove,
			json:  "record SRR0000002 base_count is not a non-negative integer",
		},
	} {
		t.Run(name, func(t *testing.T) {
			c := newCLI(t, publicENA)
			tc.spoil(c)
			code, stdout, stderr := c.fetch("--config", c.conf, "ena:PRJEB0001")
			if code != verifier.ExitIncomplete || !strings.HasSuffix(stdout, tc.last) {
				t.Errorf("exit %d\n%s%s", code, stdout, stderr)
			}
			contains(t, c.relative(stdout), tc.lines...)
			code, stdout, stderr = c.fetch("--config", c.conf, "--json", "ena:PRJEB0001")
			var doc failedOutput
			if err := json.Unmarshal([]byte(c.relative(stdout)), &doc); err != nil {
				t.Fatalf("exit %d: %v\n%s%s", code, err, stdout, stderr)
			}
			e := doc.Experiments[0]
			var got []string
			for _, f := range e.Failed {
				got = append(got, strings.Join([]string{"run", f.Run, f.ID, f.Severity, f.Declared, f.Observed}, " "))
			}
			for _, r := range e.Rejected {
				got = append(got, "record "+r.Subject+" "+r.Reason)
			}
			for _, file := range e.Files {
				for _, f := range file.Failed {
					got = append(got, strings.Join([]string{"file", file.Name, f.ID, f.Severity, f.Declared, f.Observed}, " "))
				}
			}
			if e.Complete || strings.Join(got, "\n") != tc.json {
				t.Errorf("complete %v, failed\n%s\nwant\n%s", e.Complete, strings.Join(got, "\n"), tc.json)
			}
			if code, stdout, _ := c.fetch("--config", c.conf, "--permissive", "ena:PRJEB0001"); code != verifier.ExitOK || !strings.HasSuffix(stdout, tc.last) {
				t.Errorf("--permissive changes the exit code and not what is said: exit %d\n%s", code, stdout)
			}
		})
	}
}

func TestARecordThatCannotBeUsedIsNamedWhenNoRunHasAFile(t *testing.T) {
	c := newCLI(t, publicENA)
	c.ena.AddRun("PRJEB0002", "ERR0000009", "SINGLE")
	c.ena.AddRun("PRJEB0002", "ERR0000010", "SINGLE")
	c.ena.Declare("ERR0000010", "base_count", "many")
	code, stdout, _ := c.fetch("--config", c.conf, "ena:PRJEB0002")
	if code != verifier.ExitIncomplete {
		t.Errorf("exit %d", code)
	}
	contains(t, stdout, "  ✗ ERR0000009  the source lists no FASTQ file to download", "  ✗ ERR0000010  the source returned a record that could not be used: ")
}

func TestAFileThatDidNotArriveIsNamedOnce(t *testing.T) {
	c := newCLI(t, publicENA)
	c.ena.Fail("SRR0000001", "SRR0000001_2.fastq.gz", 404)
	if code, stdout, _ := c.fetch("--config", c.conf, "ena:PRJEB0001"); code != verifier.ExitIncomplete || strings.Count(stdout, "✗") != 1 {
		t.Errorf("exit %d\n%s", code, stdout)
	}
}

func TestWhatIsOnlyAdvisoryIsNoFailureOfAFetch(t *testing.T) {
	c := newCLI(t, publicENA)
	c.ena.Declare("SRR0000001", "base_count", "")
	c.ena.AddRun("PRJEB0001", "SRR0000003", "SINGLE",
		enafake.File{Base: "SRR0000003_1.fastq.gz", Data: enafake.Gzip(t, enafake.FASTQ("SRR0000003", 20, 50, 'A'))},
		enafake.File{Base: "SRR0000003_2.fastq.gz", Data: enafake.Gzip(t, enafake.FASTQ("SRR0000003", 20, 50, 'C'))})
	if code, stdout, _ := c.fetch("--config", c.conf, "ena:PRJEB0001"); code != verifier.ExitOK || strings.Contains(stdout, "✗") {
		t.Errorf("exit %d for a count the source left empty and a wrong layout label\n%s", code, stdout)
	}
	_, stdout, _ := c.status("--config", c.conf)
	contains(t, stdout, "open discrepancies: 0 fatal, 0 blocking, 0 advisory\n", "✓ COMPLETE AND VERIFIED")
}

func TestQuietKeepsTheCheckThatFailedWithEveryFileDone(t *testing.T) {
	c := newCLI(t, publicENA)
	c.unevenMates()
	code, stdout, _ := c.fetch("--config", c.conf, "--quiet", "ena:PRJEB0001")
	if code != verifier.ExitIncomplete {
		t.Fatalf("exit %d\n%s", code, stdout)
	}
	contains(t, stdout, "2 of 2 files done\n", "SRR0000001_1.fastq.gz  pair_count: ", willNotChange)
}

func TestWhatFetchFoundInARunStaysInTheStudyUntilAFetchPasses(t *testing.T) {
	c := newCLI(t, publicENA)
	c.ena.Declare("SRR0000001", "base_count", "2400")
	for range 2 {
		c.fetch("--config", c.conf, "ena:PRJEB0001")
	}
	code, stdout, _ := c.status("--config", c.conf)
	if code != verifier.ExitOK {
		t.Errorf("exit %d: only something fatal changes the exit of status", code)
	}
	contains(t, stdout,
		"  ✗ ena/PRJEB0001/SRR0000001_1.fastq.gz  invalid: the last fetch found count_mismatch (blocking)\n",
		"open discrepancies: 0 fatal, 2 blocking, 0 advisory\n",
		"  blocking  count_mismatch  ena/PRJEB0001/SRR0000001_2.fastq.gz: 2000\n",
		"INCOMPLETE  a file failed a check  exit 0 (3 with --require-complete)\n")
	for _, mode := range []string{"--scrub", "--deep"} {
		if code, stdout, _ := c.verify("--config", c.conf, mode); code != verifier.ExitOK {
			t.Errorf("verify %s: exit %d\n%s: the bytes are the ones downloaded, and verify judges no run", mode, code, stdout)
		}
	}
	if _, stdout, _ := c.status("--config", c.conf); !strings.Contains(stdout, "INCOMPLETE  a file failed a check") {
		t.Errorf("a read closed what only a fetch can judge again\n%s", stdout)
	}
	lock := filepath.Join(c.dir, "colligo.lock")
	if code, stdout, _ := c.lock("--out", lock); code != verifier.ExitIncomplete || !strings.Contains(stdout, "SRR0000001_1.fastq.gz  invalid: the last fetch found count_mismatch (blocking)") {
		t.Errorf("lock: exit %d\n%s", code, stdout)
	}
	c.ena.Declare("SRR0000001", "base_count", "2000")
	if code, stdout, _ := c.fetch("--config", c.conf, "ena:PRJEB0001"); code != verifier.ExitOK {
		t.Fatalf("exit %d once the source is right\n%s", code, stdout)
	}
	_, stdout, _ = c.status("--config", c.conf)
	contains(t, stdout, "open discrepancies: 0 fatal, 0 blocking, 0 advisory\n", "✓ COMPLETE AND VERIFIED")
}

func TestAShortMateIsForgottenOnceTheSourceReplacesIt(t *testing.T) {
	c := newCLI(t, publicENA)
	c.ena.Publish("SRR0000001",
		enafake.File{Base: "SRR0000001_1.fastq.gz", Data: enafake.Gzip(t, enafake.FASTQ("SRR0000001", 20, 50, 'A'))},
		enafake.File{Base: "SRR0000001_2.fastq.gz", Data: enafake.Gzip(t, enafake.FASTQ("SRR0000001", 20, 1, 'C'))})
	c.ena.Declare("SRR0000001", "base_count", "2000")
	_, stdout, _ := c.fetch("--config", c.conf, "ena:PRJEB0001")
	contains(t, stdout, "count_mismatch: The content has 1020 bases over the 2 file(s) of run SRR0000001, but 2000 were expected.")
	c.ena.Swap("SRR0000001", "SRR0000001_2.fastq.gz", enafake.Gzip(t, enafake.FASTQ("SRR0000001", 20, 50, 'C')))
	c.fetch("--config", c.conf, "ena:PRJEB0001")
	if code, stdout, _ := c.fetch("--config", c.conf, "ena:PRJEB0001"); code != verifier.ExitOK {
		t.Errorf("exit %d after the source replaced the short mate\n%s", code, stdout)
	}
	_, stdout, _ = c.status("--config", c.conf)
	contains(t, stdout, "open discrepancies: 0 fatal, 0 blocking, 0 advisory\n", "✓ COMPLETE AND VERIFIED")
}

func TestADamageThatAFetchSeesIsInTheStudyUntilTheFileIsDownloadedAgain(t *testing.T) {
	c := newCLI(t, publicENA)
	c.fetched()
	rel := "ena/PRJEB0001/SRR0000001_2.fastq.gz"
	c.flipKeepingStat(rel, 40)
	code, stdout, _ := c.fetch("--config", c.conf, "ena:PRJEB0001")
	if code != verifier.ExitFatal {
		t.Errorf("exit %d", code)
	}
	contains(t, c.relative(stdout), "1 of 2 files done\n", "  ✗ "+rel+"  stale: recorded as done, but its content no longer matches the groups verified when it was downloaded (group 0 of 1); ", "removing it lets fetch download it again\n")
	for _, tc := range []struct {
		run  func(...string) (int, string, string)
		args []string
		want string
	}{
		{c.status, nil, "  ✗ " + rel + "  invalid: "},
		{c.status, nil, "  fatal  groups_diverged  " + rel + ": its content no longer matches the groups verified when it was downloaded (group 0 of 1)\n"},
		{c.verify, nil, "  ✗ " + rel + "  stale: found by an earlier run and not read again: its content no longer matches the groups verified when it was downloaded (group 0 of 1); "},
		{c.fetch, []string{"ena:PRJEB0001"}, "  ✗ " + rel + "  stale: an earlier read found "},
		{c.status, nil, "open discrepancies: 1 fatal, 0 blocking, 0 advisory\n"},
	} {
		if code, stdout, _ := tc.run(append([]string{"--config", c.conf}, tc.args...)...); code != verifier.ExitFatal || !strings.Contains(c.relative(stdout), tc.want) {
			t.Errorf("exit %d, no %q in\n%s", code, tc.want, c.relative(stdout))
		}
	}
	if code, stdout, _ := c.lock("--out", filepath.Join(c.dir, "colligo.lock")); code != verifier.ExitFatal || !strings.Contains(stdout, "  ✗ "+rel+"  invalid: ") || !strings.Contains(stdout, "✗ NOT WRITTEN  1 file cannot be pinned") {
		t.Errorf("the lock: exit %d\n%s", code, stdout)
	}
	if err := os.Remove(filepath.Join(c.dir, rel)); err != nil {
		t.Fatal(err)
	}
	if code, stdout, _ := c.fetch("--config", c.conf, "ena:PRJEB0001"); code != verifier.ExitOK {
		t.Errorf("exit %d once the damaged file was removed\n%s", code, stdout)
	}
	_, stdout, _ = c.status("--config", c.conf)
	contains(t, stdout, "open discrepancies: 0 fatal, 0 blocking, 0 advisory\n", "✓ COMPLETE AND VERIFIED")
}

func TestAStudyWithARecordThatCouldNotBeUsedIsNeverComplete(t *testing.T) {
	c := newCLI(t, publicENA)
	c.recordThatCannotBeUsed()
	for range 2 {
		c.fetch("--config", c.conf, "ena:PRJEB0001")
	}
	_, stdout, _ := c.status("--config", c.conf)
	contains(t, stdout,
		"ena:PRJEB0001  incomplete: 2 files (2 declared by the source) → 2 downloaded → 2 verified; 1 record of the source that could not be used: SRR0000002\n",
		"open discrepancies: 0 fatal, 1 blocking, 0 advisory\n",
		"  blocking  source_row_rejected  ena:PRJEB0001: base_count is not a non-negative integer\n",
		"INCOMPLETE  the source returned a record that could not be used")
	_, stdout, _ = c.status("--config", c.conf, "--json")
	var doc struct {
		Complete    bool `json:"complete"`
		Experiments []struct {
			Complete bool     `json:"complete"`
			Rejected []string `json:"records_rejected"`
		} `json:"experiments"`
	}
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		t.Fatalf("%v\n%s", err, stdout)
	}
	if doc.Complete || doc.Experiments[0].Complete || len(doc.Experiments[0].Rejected) != 1 || doc.Experiments[0].Rejected[0] != "SRR0000002" {
		t.Errorf("%+v", doc)
	}
	c.ena.Declare("SRR0000002", "base_count", "1500")
	for range 2 {
		c.fetch("--config", c.conf, "ena:PRJEB0001")
	}
	_, stdout, _ = c.status("--config", c.conf)
	contains(t, stdout, "ena:PRJEB0001  complete: 3 files (3 declared by the source) → 3 downloaded → 3 verified\n", "✓ COMPLETE AND VERIFIED")
	if strings.Contains(stdout, "source_row_rejected") {
		t.Errorf("the record is usable now\n%s", stdout)
	}
}
