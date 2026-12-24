package heavy

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/colligo-go/colligo/internal/verifier"
)

func TestVerifyOfAStudyWithoutADoneFileVerifiesNothingAndSaysWhatIsNotDone(t *testing.T) {
	c := newCLI(t, publicENA)
	c.ena.Fail("SRR0000001", "SRR0000001_1.fastq.gz", 404)
	c.ena.Fail("SRR0000001", "SRR0000001_2.fastq.gz", 404)
	if code, stdout, _ := c.fetch("--config", c.conf, "ena:PRJEB0001"); code != verifier.ExitIncomplete {
		t.Fatalf("fetch exit %d\n%s", code, stdout)
	}
	code, stdout, _ := c.verify("--config", c.conf)
	if code != verifier.ExitIncomplete {
		t.Fatalf("exit %d: a verify that read nothing never passes\n%s", code, stdout)
	}
	for _, want := range []string{"0 files under custody, 0 bytes read: nothing to read", "2 files are not under custody and not verified; colligo status lists them", "✗ NOTHING VERIFIED"} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("no %q in:\n%s", want, stdout)
		}
	}
}

func TestVerifyTrustMtimeNamesTheChangedFileAndPermissiveKeepsTheVerdict(t *testing.T) {
	c := newCLI(t, publicENA)
	c.fetched()
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(filepath.Join(c.dir, "ena", "PRJEB0001", "SRR0000001_1.fastq.gz"), later, later); err != nil {
		t.Fatal(err)
	}
	line := "! ena/PRJEB0001/SRR0000001_1.fastq.gz  changed: its modification time changed since its last read, and it was not read"
	code, stdout, _ := c.verify("--config", c.conf, "--trust-mtime")
	if code != verifier.ExitIncomplete || !strings.Contains(stdout, line) || !strings.Contains(stdout, "✗ FAILED") {
		t.Fatalf("exit %d\n%s", code, stdout)
	}
	code, stdout, _ = c.verify("--config", c.conf, "--trust-mtime", "--permissive")
	if code != verifier.ExitQuick || !strings.Contains(stdout, "✗ FAILED") || !strings.Contains(stdout, "exit 5 (--permissive)") {
		t.Fatalf("exit %d: --permissive changes the exit code, never the verdict\n%s", code, stdout)
	}
}

func TestVerifyNamesAnInterruptedFetchBeforeItReads(t *testing.T) {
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
	code, stdout, stderr := c.verify("--config", c.conf)
	if code != verifier.ExitOK || !strings.Contains(stdout, "1 file is not under custody and not verified") || !strings.Contains(stderr, "the fetch started at") || !strings.Contains(stderr, "colligo fetch --config "+c.conf+" ena:PRJEB0001") {
		t.Fatalf("exit %d\n%s\n%s", code, stdout, stderr)
	}
}
