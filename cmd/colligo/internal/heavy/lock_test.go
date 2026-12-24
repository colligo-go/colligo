package heavy

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/internal/verifier"
)

func (c *cli) lock(args ...string) (int, string, string) {
	c.t.Helper()
	var stdout, stderr bytes.Buffer
	code := Lock(append([]string{"--config", c.conf}, args...), &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func (c *cli) lastRun() (step, shape string, exit int) {
	c.t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(c.dir, "study.db")+"?mode=ro")
	if err != nil {
		c.t.Fatal(err)
	}
	defer db.Close()
	if err := db.QueryRow(`SELECT step, argv_shape, coalesce(exit_code, -1) FROM tool_runs ORDER BY id DESC LIMIT 1`).Scan(&step, &shape, &exit); err != nil {
		c.t.Fatal(err)
	}
	return step, shape, exit
}

func pinnedBy(t *testing.T, lock string) string {
	t.Helper()
	data, err := os.ReadFile(lock)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n")[1:] {
		name, _, _ := strings.Cut(line, " ")
		names = append(names, name)
	}
	return strings.Join(names, " ")
}

func TestTheLockOfAStudyIsWrittenWithoutReadingAFile(t *testing.T) {
	c := newCLI(t, publicENA)
	c.fetched()
	lock := filepath.Join(c.dir, "colligo.lock")
	c.flipKeepingStat("ena/PRJEB0001/SRR0000001_2.fastq.gz", 40)
	code, out, errs := c.lock("--out", lock)
	if want := "colligo lock: 2 files can be pinned by the last read, and none read again\n✓ PINNED  wrote " + lock + ": 2 files  exit 0\n"; code != verifier.ExitOK || out != want {
		t.Fatalf("exit %d\n%s%s", code, out, errs)
	}
	if got := pinnedBy(t, lock); got != "ena/PRJEB0001/SRR0000001_1.fastq.gz ena/PRJEB0001/SRR0000001_2.fastq.gz" {
		t.Fatalf("the lock pins %s", got)
	}
	if code, out, _ = c.lock("--out", lock, "--quiet"); code != verifier.ExitOK || out != "✓ PINNED  "+lock+" already pins 2 files: nothing changed  exit 0\n" {
		t.Fatalf("exit %d\n%s", code, out)
	}
	step, shape, exit := c.lastRun()
	if step != "lock" || shape != "lock --config <value> --out <value> --quiet" || exit != 0 {
		t.Fatalf("run %s %q exit %d", step, shape, exit)
	}
	c.edit(`UPDATE files SET last_verified_at = '2020-01-02T00:00:00.000Z' WHERE path LIKE '%_1.fastq.gz'`)
	if code, out, _ = c.lock("--out", lock); code != verifier.ExitOK || !strings.Contains(out, "  ! the last read of 1 file is beyond the window of the study; colligo verify --deep reads it\n") {
		t.Fatalf("exit %d\n%s", code, out)
	}
	if code, out, _ = c.verify("--config", c.conf, "--deep"); code != verifier.ExitFatal {
		t.Fatalf("exit %d\n%s", code, out)
	}
	if code, out, _ = c.lock("--out", lock, "--permissive"); code != verifier.ExitFatal || pinnedBy(t, lock) != "ena/PRJEB0001/SRR0000001_1.fastq.gz" {
		t.Fatalf("exit %d: --permissive never hides a file that no longer matches\n%s", code, out)
	}
	contains(t, out, "✗ ena/PRJEB0001/SRR0000001_2.fastq.gz  invalid: ", "! PINNED  wrote "+lock+": 1 file (0 added, 0 changed, 1 no longer there), without the 1 file that cannot be  exit 2\n")
}

func TestAFileThatCannotBePinnedKeepsTheLockAsItWas(t *testing.T) {
	c := newCLI(t, publicENA)
	c.fetched()
	lock := filepath.Join(c.dir, "colligo.lock")
	if code, out, errs := c.lock("--out", lock); code != verifier.ExitOK {
		t.Fatalf("exit %d\n%s%s", code, out, errs)
	}
	before := pinnedBy(t, lock)
	c.edit(`UPDATE files SET status = 'pending' WHERE path LIKE '%_2.fastq.gz'`)
	code, out, _ := c.lock("--out", lock)
	if code != verifier.ExitIncomplete || pinnedBy(t, lock) != before {
		t.Fatalf("exit %d\n%s", code, out)
	}
	contains(t, out, "✗ ena/PRJEB0001/SRR0000001_2.fastq.gz  unverified: not downloaded (pending)", "✗ NOT WRITTEN  1 file cannot be pinned, and "+lock+" is as it was; --permissive pins only the others  exit 3\n")

	code, out, _ = c.lock("--out", lock, "--json")
	var doc struct {
		Lock    string      `json:"lock"`
		Files   int         `json:"files"`
		Changes *changesDoc `json:"changes"`
		LeftOut []struct {
			Path, Custody, Reason string
		} `json:"left_out"`
		ExitCode int `json:"exit_code"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil || code != verifier.ExitIncomplete || doc.ExitCode != code || doc.Files != 1 || doc.Lock != lock || doc.Changes != nil || len(doc.LeftOut) != 1 || doc.LeftOut[0].Path != "ena/PRJEB0001/SRR0000001_2.fastq.gz" || doc.LeftOut[0].Custody != "unverified" || doc.LeftOut[0].Reason != "not downloaded (pending)" {
		t.Fatalf("exit %d, %+v (%v)\n%s", code, doc, err, out)
	}
	code, out, _ = c.lock("--out", lock, "--json", "--permissive")
	if err := json.Unmarshal([]byte(out), &doc); err != nil || code != verifier.ExitOK || doc.Changes == nil || *doc.Changes != (changesDoc{Removed: 1}) {
		t.Fatalf("exit %d, %+v (%v)\n%s", code, doc, err, out)
	}
	if code, out, _ = c.lock("--out", lock, "--quiet", "--permissive"); code != verifier.ExitOK || out != "! PINNED  "+lock+" already pins 1 file: nothing changed, without the 1 file that cannot be  exit 0 (--permissive)\n" {
		t.Fatalf("exit %d\n%s", code, out)
	}

	c.edit(`UPDATE files SET status = 'pending'`)
	if code, out, _ = c.lock("--out", lock, "--permissive"); code != verifier.ExitIncomplete || !strings.Contains(out, "✗ NOT WRITTEN  2 files cannot be pinned") {
		t.Fatalf("exit %d: a lock that pins nothing replaced the one there\n%s", code, out)
	}
	c.edit(`UPDATE files SET status = 'superseded'`)
	if code, out, _ = c.lock("--out", lock); code != verifier.ExitIncomplete || !strings.Contains(out, "✗ NOT WRITTEN  the study holds no file to pin; colligo status shows where it stands  exit 3\n") {
		t.Fatalf("exit %d\n%s", code, out)
	}
}

func TestALockOfAStudyThatCannotStartPinsNothing(t *testing.T) {
	c := newCLI(t, publicENA)
	if code, _, errs := c.lock(); code != verifier.ExitUsage || !strings.Contains(errs, "no study database at "+filepath.Join(c.dir, "study.db")) {
		t.Fatalf("exit %d: %s", code, errs)
	}
	c.fetched()
	notes := c.put("notes.txt", []byte("the notes of a person\n"))
	elsewhere := filepath.Join(t.TempDir(), "colligo.lock")
	for name, k := range map[string]struct {
		args []string
		says string
	}{
		"a path":                    {[]string{"a.fastq"}, "takes no path (a.fastq)"},
		"a flag that is not there":  {[]string{"--jobs", "2"}, "-jobs"},
		"a configuration not there": {[]string{"--config", c.conf + ".gone"}, "colligo.toml.gone"},
		"a file of someone":         {[]string{"--out", notes}, "notes.txt is there and was not replaced"},
		"a lock away from the data": {[]string{"--out", elsewhere}, "SRR0000001_1.fastq.gz is outside " + filepath.Dir(elsewhere)},
	} {
		code, out, errs := c.lock(k.args...)
		if code != verifier.ExitUsage || out != "" || !strings.Contains(errs, k.says) {
			t.Errorf("%s: exit %d, %q, %q", name, code, out, errs)
		}
	}
	if _, err := os.Stat(elsewhere); !os.IsNotExist(err) {
		t.Error("a refused lock was written")
	}
	if _, _, exit := c.lastRun(); exit != verifier.ExitUsage {
		t.Errorf("the run of a refused lock ended with %d", exit)
	}
	if code, out, errs := c.lock("--out", elsewhere, "--root", c.dir); code != verifier.ExitOK || !strings.HasPrefix(pinnedBy(t, elsewhere), "ena/PRJEB0001/") {
		t.Fatalf("exit %d\n%s%s", code, out, errs)
	}
	if code, _, errs := c.lock("-h"); code != verifier.ExitOK || !strings.HasPrefix(errs, "usage: colligo lock --config") || !strings.Contains(errs, "-permissive") {
		t.Fatalf("exit %d: %s", code, errs)
	}
}
