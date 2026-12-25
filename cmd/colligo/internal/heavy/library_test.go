package heavy

import (
	"os"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/internal/verifier"
)

const (
	notOfItsType = "  ✗ SRR0000012  library_mismatch: The source calls the library of run SRR0000012 ATAC-seq (GENOMIC), but the study declares the type rnaseq.\n"
	wayOutOfType = "the source calls a run above another kind of library than the type of its experiment; correct type in [experiments.<accession>], or name the run in left_out, as colligo fetch -h shows"
)

func (c *cli) typed(experiment, lines string) {
	c.t.Helper()
	if err := os.WriteFile(c.conf, []byte(publicENA+"\n[experiments."+experiment+"]\n"+lines), 0o644); err != nil {
		c.t.Fatal(err)
	}
}

func mixedSeries(t *testing.T) *cli {
	t.Helper()
	c := newCLI(t, publicENA)
	c.series()
	c.ena.Declare("SRR0000012", "library_strategy", "ATAC-seq")
	c.ena.Declare("SRR0000012", "library_source", "GENOMIC")
	c.typed("GSE100", "type = \"rnaseq\"\n")
	return c
}

func TestFetchSaysThatARunIsNotOfTheTypeAndDownloadsNothing(t *testing.T) {
	c := mixedSeries(t)
	for _, args := range [][]string{{"GSE100"}, {"--quiet", "GSE100"}} {
		code, stdout, stderr := c.fetch(append([]string{"--config", c.conf}, args...)...)
		if want := "colligo fetch ena:GSE100 (GSE100): 0 of 2 files done, and nothing was downloaded\n" + notOfItsType + "the study is incomplete: " + wayOutOfType + "\n"; code != verifier.ExitIncomplete || stdout != want {
			t.Errorf("exit %d\n%s%s", code, stdout, stderr)
		}
	}
	if asked := c.ena.Requests(); len(asked) != 0 {
		t.Errorf("asked for %v", asked)
	}
	_, stdout, _ := c.fetch("--config", c.conf, "--json", "GSE100")
	if failed := fieldOf(t, stdout, "experiments", "failed"); failed != `[{"run":"SRR0000012","id":"library_mismatch","severity":"blocking","declared":"rnaseq","observed":"ATAC-seq(GENOMIC)"}]` {
		t.Errorf("failed %s", failed)
	}
	_, stdout, _ = c.status("--config", c.conf)
	contains(t, stdout,
		"  blocking  library_mismatch  ena:GSE100: SRR0000012: ATAC-seq (GENOMIC), and the study declares rnaseq\n",
		"INCOMPLETE  a run of the study is not of the type that its experiment declares  exit 0")

	c.typed("GSE100", "type = \"rnaseq\"\nleft_out = [\"SRR0000012: ATAC-seq\"]\n")
	if code, stdout, _ := c.fetch("--config", c.conf, "GSE100"); code != verifier.ExitOK || !strings.Contains(stdout, "1 of 1 files done, without SRR0000012\n") {
		t.Errorf("without the run: exit %d\n%s", code, stdout)
	}
	if code, stdout, _ := c.status("--config", c.conf, "--require-complete"); code != verifier.ExitOK {
		t.Errorf("status without the run: exit %d\n%s", code, stdout)
	}
}

func TestAPermissiveFetchDownloadsARunThatIsNotOfTheTypeAndSaysIt(t *testing.T) {
	c := mixedSeries(t)
	code, stdout, stderr := c.fetch("--config", c.conf, "--permissive", "GSE100")
	if want := "colligo fetch ena:GSE100 (GSE100): 2 of 2 files done\n" + notOfItsType + "the study is incomplete: " + wayOutOfType + "\n"; code != verifier.ExitOK || stdout != want {
		t.Errorf("exit %d\n%s%s", code, stdout, stderr)
	}
	c.ena.Fail("SRR0000011", "SRR0000011.fastq.gz", 404)
	c.edit(`UPDATE files SET status = 'pending', blake3_root = NULL WHERE path LIKE '%SRR0000011%'`)
	if err := os.Remove(c.dir + "/ena/GSE100/SRR0000011.fastq.gz"); err != nil {
		t.Fatal(err)
	}
	_, stdout, _ = c.fetch("--config", c.conf, "--permissive", "GSE100")
	contains(t, c.relative(stdout), "1 of 2 files done\n", "  ✗ ena/GSE100/SRR0000011.fastq.gz  ", mayMove)
}

func TestRecheckSaysThatARunIsNotOfTheTypeDeclaredNow(t *testing.T) {
	c := mixedSeries(t)
	c.typed("GSE100", "type = \"generic\"\n")
	if code, stdout, _ := c.fetch("--config", c.conf, "GSE100"); code != verifier.ExitOK {
		t.Fatalf("exit %d\n%s", code, stdout)
	}
	c.typed("GSE100", "type = \"rnaseq\"\n")
	code, stdout, _ := c.recheck()
	if want := "colligo recheck ena:GSE100 (GSE100): 2 of 2 files as the source declares them now\n" + notOfItsType + "✗ NOT OF THE TYPE DECLARED  " + wayOutOfType + "  exit 3\n"; code != verifier.ExitIncomplete || stdout != want {
		t.Errorf("exit %d\n%s", code, stdout)
	}
	c.ena.Withdraw("SRR0000011", "suppressed")
	if _, stdout, _ = c.recheck(); !strings.Contains(stdout, "✗ CHANGED  a source withdrew") {
		t.Errorf("with a run withdrawn as well\n%s", stdout)
	}
}
