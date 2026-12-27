package heavy

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/internal/enafake"
	"github.com/colligo-go/colligo/internal/manifest"
	"github.com/colligo-go/colligo/internal/verifier"
	"github.com/colligo-go/colligo/secret"
)

func (c *cli) goesWithout(experiment string, entries ...string) {
	c.t.Helper()
	toml := publicENA + "[experiments." + experiment + "]\nleft_out = [\n"
	for _, e := range entries {
		toml += "  \"" + e + "\",\n"
	}
	if err := os.WriteFile(c.conf, []byte(toml+"]\n"), 0o644); err != nil {
		c.t.Fatal(err)
	}
}

func fieldOf(t *testing.T, stdout string, path ...string) string {
	t.Helper()
	doc := json.RawMessage(stdout)
	for _, key := range path {
		var list []json.RawMessage
		if json.Unmarshal(doc, &list) == nil {
			doc = list[0]
		}
		var object map[string]json.RawMessage
		if err := json.Unmarshal(doc, &object); err != nil {
			t.Fatalf("%v\n%s", err, stdout)
		}
		doc = object[key]
	}
	return strings.Join(strings.Fields(string(doc)), "")
}

func TestEveryCommandSaysWhatTheConfigurationLeavesOutAndWhy(t *testing.T) {
	c := newCLI(t, publicENA)
	c.single("PRJEB0001", "SRR0000002")
	c.fetched()
	c.ena.Withdraw("SRR0000002", "suppressed")
	if code, stdout, _ := c.fetch("--config", c.conf, "ena:PRJEB0001"); code != verifier.ExitIncomplete || !strings.HasSuffix(stdout, goneForGood) {
		t.Fatalf("exit %d\n%s", code, stdout)
	}
	c.goesWithout("PRJEB0001", "SRR0000002: suppressed by the archive")

	const line = "  – SRR0000002  left out by the configuration: suppressed by the archive"
	first := "colligo fetch ena:PRJEB0001 (PRJEB0001): 2 of 2 files done, without SRR0000002\n"
	last := "every file is done and verified; the configuration leaves out 1 run\n"
	for args, want := range map[string]string{"--quiet=false": first + line + "\n" + last, "--quiet": first + last} {
		if code, stdout, _ := c.fetch("--config", c.conf, args, "ena:PRJEB0001"); code != verifier.ExitOK || stdout != want {
			t.Errorf("fetch %s: exit %d\n%s", args, code, stdout)
		}
	}
	_, stdout, _ := c.fetch("--config", c.conf, "--json", "ena:PRJEB0001")
	if complete, left := fieldOf(t, stdout, "experiments", "complete"), fieldOf(t, stdout, "experiments", "left_out"); complete != "true" || left != `[{"experiment":"PRJEB0001","run":"SRR0000002","reason":"suppressedbythearchive"}]` {
		t.Errorf("fetch: complete %s, left out %s", complete, left)
	}

	code, stdout, _ := c.status("--config", c.conf)
	if code != verifier.ExitOK {
		t.Errorf("status: exit %d", code)
	}
	contains(t, stdout,
		"ena:PRJEB0001  complete: 2 files (2 declared by the source, without SRR0000002) → 2 downloaded → 2 verified\n  SRR0000001  2 → 2 → 2\n"+line+"\n  · 1 file of what is left out stays as it is, outside custody\n",
		"open discrepancies: 0 fatal, 0 blocking, 1 advisory\n",
		"✓ COMPLETE AND VERIFIED  every file was read and passed within the window; the configuration leaves out 1 run  exit 0\n")
	_, stdout, _ = c.status("--config", c.conf, "--json")
	if left, files := fieldOf(t, stdout, "experiments", "left_out"), fieldOf(t, stdout, "experiments", "files_left_out"); left != `[{"experiment":"PRJEB0001","run":"SRR0000002","reason":"suppressedbythearchive"}]` || files != `["ena/PRJEB0001/SRR0000002.fastq.gz"]` {
		t.Errorf("status: left out %s, files %s", left, files)
	}

	lock := filepath.Join(c.dir, "colligo.lock")
	if code, stdout, _ := c.lock("--out", lock); code != verifier.ExitOK || stdout != "colligo lock: 2 files can be pinned by the last read, and none read again\n"+line+"\n✓ PINNED  wrote "+lock+": 2 files; the configuration leaves out 1 run  exit 0\n" {
		t.Errorf("lock: exit %d\n%s", code, stdout)
	}
	if code, stdout, _ := c.lock("--out", lock, "--quiet"); code != verifier.ExitOK || stdout != "✓ PINNED  "+lock+" already pins 2 files: nothing changed; the configuration leaves out 1 run  exit 0\n" {
		t.Errorf("lock --quiet: exit %d\n%s", code, stdout)
	}
	_, stdout, _ = c.lock("--out", lock, "--json")
	if cannot, left := fieldOf(t, stdout, "left_out"), fieldOf(t, stdout, "study_left_out"); cannot != "[]" || left != `[{"experiment":"PRJEB0001","run":"SRR0000002","reason":"suppressedbythearchive"}]` {
		t.Errorf("lock: %s cannot be pinned, left out %s", cannot, left)
	}

	out := filepath.Join(c.dir, "study.json")
	if code, stdout, _ := c.manifest("--out", out); code != verifier.ExitOK || stdout != "colligo manifest export: 2 files of the study demo: 2 verified\n"+line+"\n✓ WRITTEN  "+out+"; the configuration leaves out 1 run  exit 0\n" {
		t.Errorf("manifest: exit %d\n%s", code, stdout)
	}
	if code, stdout, _ := c.manifest("--out", out, "--quiet"); code != verifier.ExitOK || stdout != "✓ WRITTEN  "+out+"; the configuration leaves out 1 run  exit 0\n" {
		t.Errorf("manifest --quiet: exit %d\n%s", code, stdout)
	}
	if left := c.attest(out, c.dir).Manifest.LeftOut; len(left) != 1 || left[0] != (manifest.LeftOut{Experiment: "PRJEB0001", Run: "SRR0000002", Reason: "suppressed by the archive"}) {
		t.Errorf("the manifest says %+v", left)
	}
	c.edit(`UPDATE files SET status = 'pending' WHERE path LIKE '%_2.fastq.gz'`)
	if code, stdout, _ := c.lock("--out", lock, "--quiet", "--permissive"); code != verifier.ExitOK || stdout != "! PINNED  wrote "+lock+": 1 file (0 added, 0 changed, 1 no longer there), without the 1 file that cannot be; the configuration leaves out 1 run  exit 0 (--permissive)\n" {
		t.Errorf("lock --permissive: exit %d\n%s", code, stdout)
	}
}

func TestAnEntryThatIsNoRunOfAPublicSourceIsRefusedBeforeAnything(t *testing.T) {
	c := newCLI(t, publicENA)
	for _, entry := range []string{"PRJEB0001: suppressed", "SRX0000002: suppressed", "withdrawn: SRR0000002"} {
		c.goesWithout("PRJEB0001", "SRR0000003: suppressed", entry)
		code, stdout, stderr := c.fetch("--config", c.conf, "ena:PRJEB0001")
		if code != verifier.ExitUsage || stdout != "" || len(c.ena.Requests()) != 0 {
			t.Errorf("%s: exit %d, %d requests\n%s%s", entry, code, len(c.ena.Requests()), stdout, stderr)
		}
		contains(t, stderr, "left_out of argument 1: entry 2 is neither a run of ena nor the name of a file: an entry is one of them")
	}
	if _, err := os.Stat(filepath.Join(c.dir, "study.db")); !os.IsNotExist(err) {
		t.Errorf("the study exists (%v)", err)
	}
}

func TestNothingLeftOutIsSaidAsAnEmptyList(t *testing.T) {
	c := newCLI(t, publicENA)
	c.fetched()
	_, stdout, _ := c.fetch("--config", c.conf, "--json", "ena:PRJEB0001")
	if left := fieldOf(t, stdout, "experiments", "left_out"); left != "[]" {
		t.Errorf("fetch: %s", left)
	}
	_, stdout, _ = c.status("--config", c.conf, "--json")
	if left, files := fieldOf(t, stdout, "experiments", "left_out"), fieldOf(t, stdout, "experiments", "files_left_out"); left != "[]" || files != "[]" {
		t.Errorf("status: %s, files %s", left, files)
	}
	_, stdout, _ = c.lock("--out", filepath.Join(c.dir, "colligo.lock"), "--json")
	if left := fieldOf(t, stdout, "study_left_out"); left != "[]" {
		t.Errorf("lock: %s", left)
	}
}

func TestAFileTheSourceNoLongerDeclaresIsLeftOutByItsName(t *testing.T) {
	c := newCLI(t, publicENA)
	c.fetched()
	c.goesWithout("PRJEB0001", "SRR0000001_2.fastq.gz: only the first read is published now")
	requests := len(c.ena.Requests())
	code, stdout, _ := c.fetch("--config", c.conf, "ena:PRJEB0001")
	if code != verifier.ExitUsage || len(c.ena.Requests()) != requests {
		t.Errorf("a file that the source declares: exit %d, %d requests", code, len(c.ena.Requests())-requests)
	}
	contains(t, stdout, "colligo fetch ena:PRJEB0001: left_out names SRR0000001_2.fastq.gz, and the source declares it: take it off left_out, or leave out its whole run, SRR0000001\n", "nothing was downloaded for an accession above: see why there\n")

	c.ena.Publish("SRR0000001", enafake.File{Base: "SRR0000001_1.fastq.gz", Data: enafake.Gzip(t, enafake.FASTQ("SRR0000001", 20, 50, 'A'))})
	c.fetch("--config", c.conf, "ena:PRJEB0001")
	code, stdout, _ = c.fetch("--config", c.conf, "ena:PRJEB0001")
	if code != verifier.ExitOK || stdout != "colligo fetch ena:PRJEB0001 (PRJEB0001): 1 of 1 files done, without SRR0000001_2.fastq.gz\n"+
		"  – SRR0000001_2.fastq.gz  left out by the configuration: only the first read is published now\n"+
		"every file is done and verified; the configuration leaves out 1 file\n" {
		t.Errorf("exit %d\n%s", code, stdout)
	}
	_, stdout, _ = c.fetch("--config", c.conf, "--json", "ena:PRJEB0001")
	if left := fieldOf(t, stdout, "experiments", "left_out"); left != `[{"experiment":"PRJEB0001","file":"SRR0000001_2.fastq.gz","reason":"onlythefirstreadispublishednow"}]` {
		t.Errorf("left out %s", left)
	}
	_, stdout, _ = c.status("--config", c.conf)
	contains(t, stdout, "without SRR0000001_2.fastq.gz) → 1 downloaded → 1 verified\n", "  – SRR0000001_2.fastq.gz  left out by the configuration: only the first read is published now\n  · 1 file of what is left out stays as it is, outside custody\n", "; the configuration leaves out 1 file  exit 0\n")
}

func TestAnExperimentWithoutAnyRunLeftSaysSoAndNeverThatTheSourceListsNothing(t *testing.T) {
	c := newCLI(t, publicENA)
	c.single("SRR0000003", "SRR0000003")
	c.goesWithout("SRR0000003", "SRR0000003: suppressed by the archive")
	code, stdout, _ := c.fetch("--config", c.conf, "ena:SRR0000003")
	if code != verifier.ExitOK || stdout != "colligo fetch ena:SRR0000003 (SRR0000003): 0 of 0 files done, without SRR0000003\n"+
		"  – SRR0000003  left out by the configuration: suppressed by the archive\n"+
		"every file is done and verified; the configuration leaves out 1 run\n" {
		t.Errorf("exit %d\n%s", code, stdout)
	}
	_, stdout, _ = c.status("--config", c.conf)
	contains(t, stdout, "ena:SRR0000003  complete: 0 files (0 declared by the source, without SRR0000003) → 0 downloaded → 0 verified\n  – SRR0000003  left out by the configuration: suppressed by the archive\ncustody: ",
		"INCOMPLETE  the configuration leaves out the whole study ")
	if code, stdout, _ := c.fetch("--config", c.conf, "ena:SRR0000003", "ena:PRJEB0001"); code != verifier.ExitOK || !strings.HasSuffix(stdout, "(PRJEB0001): 2 of 2 files done\nevery file is done and verified; the configuration leaves out 1 run\n") {
		t.Errorf("exit %d\n%s", code, stdout)
	}
	_, stdout, _ = c.status("--config", c.conf)
	contains(t, stdout, "✓ COMPLETE AND VERIFIED  every file was read and passed within the window; the configuration leaves out 1 run  exit 0\n")
	c.edit(`UPDATE files SET last_verified_at = '2020-01-02T00:00:00.000Z' WHERE path LIKE '%_1.fastq.gz'`)
	_, stdout, _ = c.status("--config", c.conf)
	contains(t, stdout, "COMPLETE  1 of 2 files verified within the window; colligo verify --deep reads the others; the configuration leaves out 1 run  exit 0\n")
	c.ena.AddRun("ERR0000009", "ERR0000009", "SINGLE")
	code, stdout, _ = c.fetch("--config", c.conf, "ena:SRR0000003", "ena:ERR0000009")
	if code != verifier.ExitIncomplete || !strings.HasSuffix(stdout, "\nthe study is incomplete: the source lists nothing to download for a run above, and running colligo fetch again will not change that; to go on without it, name it in left_out, as colligo fetch -h shows\n") {
		t.Errorf("exit %d\n%s", code, stdout)
	}
}

func TestWhatIsLeftOutIsCountedByKind(t *testing.T) {
	run, file := manifest.LeftOut{Run: "SRR1"}, manifest.LeftOut{File: secret.NewName("a.fastq.gz")}
	for want, left := range map[string][]manifest.LeftOut{
		"":                                      nil,
		"; the configuration leaves out 1 run":  {run},
		"; the configuration leaves out 2 runs": {run, run},
		"; the configuration leaves out 1 file": {file},
		"; the configuration leaves out 1 run and 2 files":  {file, run, file},
		"; the configuration leaves out 2 runs and 1 file":  {run, file, run},
		"; the configuration leaves out 2 runs and 2 files": {run, file, run, file},
	} {
		if got := leavesOut(left); got != want {
			t.Errorf("%+v: %q, want %q", left, got, want)
		}
	}
}
