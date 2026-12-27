package heavy

import (
	"os"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/internal/enafake"
	"github.com/colligo-go/colligo/internal/verifier"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
)

func TestAStudyTakesABAMOnlyFromASourceThatSaysItIsOne(t *testing.T) {
	for said, want := range map[string]struct {
		code int
		line string
	}{
		"bam":   {verifier.ExitOK, "  ! 1 file is in a format colligo does not read (bam): only the hashes are kept, and the content was not checked\nevery file is done and verified"},
		"fastq": {verifier.ExitIncomplete, "SRR0000002.bam  invalid: input_alignment: "},
	} {
		c := newCLI(t, strings.Replace(publicENA, "sources.ena", "sources.lab", 1))
		c.ena.AddRun("PRJEB0001", "SRR0000002", "SINGLE", enafake.File{Base: "SRR0000002.fastq.gz", Data: enafake.Gzip(t, []byte("BAM\x01 and the rest"))})
		code, stdout := c.fetchLab(func(run string, a *model.Artifact) {
			if run == "SRR0000002" {
				a.Name, a.Format = secret.NewName("SRR0000002.bam"), said
			}
		}, "lab:PRJEB0001")
		if code != want.code || !strings.Contains(stdout, want.line) {
			t.Errorf("a BAM that its source calls %s: exit %d\n%s", said, code, stdout)
		}
	}
}

func TestStatusSaysThatAContentWasNotCheckedOfAFileThatItTrustsAlone(t *testing.T) {
	const unread = "  ! 1 file is in a format colligo does not read (bam)"
	c := newCLI(t, publicEGA)
	bam := c.put("raw/a.bam", enafake.Gzip(t, []byte("BAM\x01 and the rest")))
	c.adopt("--source", "ega", "--experiment", "EGAD1", "--sample", "S1", bam)
	if _, stdout, _ := c.status("--config", c.conf); !strings.Contains(stdout, unread) {
		t.Errorf("status:\n%s", stdout)
	}
	if err := os.Remove(bam); err != nil {
		t.Fatal(err)
	}
	if _, stdout, _ := c.status("--config", c.conf); strings.Contains(stdout, unread) || !strings.Contains(stdout, "raw/a.bam") {
		t.Errorf("status of a file that is gone:\n%s", stdout)
	}
}
