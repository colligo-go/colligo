package heavy

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/internal/verifier"
)

func (c *cli) fetchPaused(accession, base string) (release func() (int, string)) {
	c.t.Helper()
	reached, resume := c.ena.Pause(accession, base, 0)
	type ended struct {
		code int
		out  string
	}
	done := make(chan ended, 1)
	go func() {
		code, out, errs := c.fetch("--config", c.conf, "--jobs", "1", "ena:PRJEB0001")
		done <- ended{code, out + errs}
	}()
	<-reached
	c.t.Cleanup(resume)
	return func() (int, string) {
		resume()
		got := <-done
		return got.code, got.out
	}
}

func TestWhileAFetchRunsNoOtherOneStartsAndStatusSaysSo(t *testing.T) {
	c := newCLI(t, publicENA)
	release := c.fetchPaused("SRR0000001", "SRR0000001_2.fastq.gz")
	if code, out, stderr := c.fetch("--config", c.conf, "ena:PRJEB0001"); code != verifier.ExitUsage || out != "" || !strings.Contains(stderr, "another colligo process is working on this study") || !strings.Contains(stderr, "nothing was downloaded") {
		t.Errorf("a second fetch: exit %d\n%s%s", code, out, stderr)
	}
	if code, out, stderr := c.verify("--config", c.conf); code != verifier.ExitUsage || out != "" || !strings.Contains(stderr, "another colligo process is working on this study") || !strings.Contains(stderr, "nothing was read") {
		t.Errorf("a verify: exit %d\n%s%s", code, out, stderr)
	}
	if code, out, stderr := c.recheck(); code != verifier.ExitUsage || out != "" || !strings.Contains(stderr, "another colligo process is working on this study") || !strings.Contains(stderr, "nothing was asked") {
		t.Errorf("a recheck: exit %d\n%s%s", code, out, stderr)
	}
	code, out, _ := c.status("--config", c.conf)
	if code != verifier.ExitOK || !strings.Contains(out, "is still running") || strings.Contains(out, "killed") || strings.Contains(out, "to resume") {
		t.Errorf("status: exit %d\n%s", code, out)
	}
	_, out, _ = c.status("--config", c.conf, "--json")
	var doc struct {
		Interrupted *struct {
			Step    string `json:"step"`
			Running bool   `json:"running"`
		} `json:"interrupted"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil || doc.Interrupted == nil || !doc.Interrupted.Running || doc.Interrupted.Step != "fetch" {
		t.Errorf("status --json: %+v (%v)", doc.Interrupted, err)
	}
	if code, out := release(); code != verifier.ExitOK || !strings.Contains(out, "2 of 2 files done") {
		t.Fatalf("the first fetch: exit %d\n%s", code, out)
	}
	if code, out, _ := c.status("--config", c.conf); code != verifier.ExitOK || strings.Contains(out, "running") {
		t.Fatalf("status after the fetch ended: exit %d\n%s", code, out)
	}
}

func TestAnExperimentAnotherStudyIsDownloadingIsRefused(t *testing.T) {
	c := newCLI(t, publicENA)
	release := c.fetchPaused("SRR0000001", "SRR0000001_2.fastq.gz")
	code, out, _ := c.fetch("--config", c.conf, "--db", filepath.Join(c.dir, "other.db"), "ena:PRJEB0001")
	if code != verifier.ExitUsage || !strings.Contains(out, "another colligo process is writing in") || !strings.Contains(out, verdict(verifier.ExitUsage, "")) {
		t.Errorf("exit %d\n%s", code, out)
	}
	if code, out := release(); code != verifier.ExitOK {
		t.Fatalf("the first fetch: exit %d\n%s", code, out)
	}
}

func TestAFileChangedWhileTheOthersDownloadFailsTheNextVerify(t *testing.T) {
	c := newCLI(t, publicENA)
	release := c.fetchPaused("SRR0000001", "SRR0000001_2.fastq.gz")
	path := filepath.Join(c.dir, "ena", "PRJEB0001", "SRR0000001_1.fastq.gz")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	data[40] ^= 0xff
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	if code, out := release(); code != verifier.ExitOK {
		t.Fatalf("fetch: exit %d\n%s", code, out)
	}
	if _, out, _ := c.status("--config", c.conf); strings.Contains(out, "COMPLETE AND VERIFIED") {
		t.Errorf("status takes the changed file for verified:\n%s", out)
	}
	if code, out, _ := c.verify("--config", c.conf); code != verifier.ExitFatal || !strings.Contains(out, "SRR0000001_1.fastq.gz") {
		t.Errorf("verify: exit %d\n%s", code, out)
	}
}
