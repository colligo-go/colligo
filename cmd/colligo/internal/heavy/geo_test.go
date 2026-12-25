package heavy

import (
	"testing"

	"github.com/colligo-go/colligo/internal/verifier"
)

func (c *cli) series() {
	c.t.Helper()
	c.single("GSE100", "SRR0000011")
	c.single("GSE100", "SRR0000012")
	c.ena.Declare("SRR0000011", "experiment_alias", "GSM1_r1")
	c.ena.Declare("SRR0000012", "experiment_alias", "GSM2_r1")
}

func TestAStudyHoldsASeriesOfGEOAsAnyOtherExperiment(t *testing.T) {
	c := newCLI(t, publicENA)
	c.series()
	for range 2 {
		code, stdout, stderr := c.fetch("--config", c.conf, "GSE100")
		if code != verifier.ExitOK {
			t.Fatalf("exit %d\n%s\n%s", code, stdout, stderr)
		}
		contains(t, stdout, "colligo fetch ena:GSE100 (GSE100): 2 of 2 files done\n", "every file is done and verified")
	}
	if code, stdout, _ := c.recheck(); code != verifier.ExitOK {
		t.Errorf("recheck: exit %d\n%s", code, stdout)
	}
	c.ena.Withdraw("SRR0000012", "suppressed")
	code, stdout, _ := c.recheck()
	if code != verifier.ExitIncomplete {
		t.Errorf("recheck after a run was withdrawn: exit %d", code)
	}
	contains(t, stdout, "SRR0000012  the source no longer lists it: the archive withdrew it (suppressed)")
	_, stdout, _ = c.status("--config", c.conf)
	contains(t, stdout, "ena:GSE100  incomplete", "ena/GSE100/SRR0000012.fastq.gz")
}
