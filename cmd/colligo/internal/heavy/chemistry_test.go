package heavy

import (
	"testing"

	"github.com/colligo-go/colligo/internal/enafake"
	"github.com/colligo-go/colligo/internal/verifier"
)

const notItsChemistry = "  ✗ SRR0000021  chemistry_mismatch: The read 1 of run SRR0000021 has 26 bases, too few for a barcode of 16 and a UMI of 12, but the study declares the chemistry SC3Pv3.\n"

func (c *cli) cells(run string, readOne int) {
	c.t.Helper()
	c.ena.AddRun("PRJEB0021", run, "PAIRED",
		enafake.File{Base: run + "_1.fastq.gz", Data: enafake.Gzip(c.t, enafake.FASTQ(run, 40, readOne, 'A'))},
		enafake.File{Base: run + "_2.fastq.gz", Data: enafake.Gzip(c.t, enafake.FASTQ(run, 40, 91, 'C'))})
}

func TestFetchSaysThatARunIsNotOfTheChemistryUntilItIsCorrected(t *testing.T) {
	c := newCLI(t, publicENA)
	c.cells("SRR0000021", 26)
	c.typed("PRJEB0021", "type = \"singlecell\"\nchemistry = \"SC3Pv3\"\n")
	for _, held := range []string{"", ", and nothing was downloaded"} {
		code, stdout, stderr := c.fetch("--config", c.conf, "PRJEB0021")
		if want := "colligo fetch ena:PRJEB0021 (PRJEB0021): 2 of 2 files done" + held + "\n" + notItsChemistry + "the study is incomplete: " + misfit + "\n"; code != verifier.ExitIncomplete || stdout != want {
			t.Errorf("exit %d\n%s%s", code, stdout, stderr)
		}
	}
	_, stdout, _ := c.fetch("--config", c.conf, "--json", "PRJEB0021")
	if failed := fieldOf(t, stdout, "experiments", "failed"); failed != `[{"run":"SRR0000021","id":"chemistry_mismatch","severity":"blocking","declared":"SC3Pv3","observed":"26bases,toofewforabarcodeof16andaUMIof12"}]` {
		t.Errorf("failed %s", failed)
	}
	if code, stdout, _ := c.recheck(); code != verifier.ExitIncomplete || stdout != "colligo recheck ena:PRJEB0021 (PRJEB0021): 2 of 2 files as the source declares them now\n"+notItsChemistry+"✗ NOT AS DECLARED  "+misfit+"  exit 3\n" {
		t.Errorf("recheck: exit %d\n%s", code, stdout)
	}
	_, stdout, _ = c.status("--config", c.conf)
	contains(t, stdout,
		"  blocking  chemistry_mismatch  ena:PRJEB0021: SRR0000021: 26 bases, too few for a barcode of 16 and a UMI of 12, and the study declares SC3Pv3\n",
		"INCOMPLETE  a run of the study does not fit the type or the chemistry that its experiment declares  exit 0")

	c.typed("PRJEB0021", "type = \"singlecell\"\nchemistry = \"SC3Pv2\"\n")
	if code, stdout, _ := c.recheck(); code != verifier.ExitOK {
		t.Errorf("once corrected, recheck: exit %d\n%s", code, stdout)
	}
	if code, stdout, _ := c.status("--config", c.conf, "--require-complete"); code != verifier.ExitOK {
		t.Errorf("once corrected, status: exit %d\n%s", code, stdout)
	}
}

func TestARunOfAnotherChemistryIsCorrectedBeforeAnotherFetchCanMoveTheRest(t *testing.T) {
	c := newCLI(t, publicENA)
	c.cells("SRR0000021", 26)
	c.cells("SRR0000022", 28)
	c.ena.Fail("SRR0000022", "SRR0000022_2.fastq.gz", 404)
	c.typed("PRJEB0021", "chemistry = \"SC3Pv3\"\n")
	const missing = "  ✗ ena/PRJEB0021/SRR0000022_2.fastq.gz  "
	_, stdout, _ := c.fetch("--config", c.conf, "PRJEB0021")
	contains(t, c.relative(stdout), "3 of 4 files done\n"+notItsChemistry, missing, "the study is incomplete: "+misfit+"\n")
	_, stdout, _ = c.fetch("--config", c.conf, "--permissive", "PRJEB0021")
	contains(t, c.relative(stdout), "3 of 4 files done\n"+notItsChemistry, missing, mayMove)
}

func TestFetchDownloadsNothingOfARunWithoutTheReadOfItsBarcodes(t *testing.T) {
	c := newCLI(t, publicENA)
	c.single("PRJEB0021", "SRR0000021")
	c.typed("PRJEB0021", "chemistry = \"SC5P-R2\"\n")
	code, stdout, stderr := c.fetch("--config", c.conf, "PRJEB0021")
	if want := "colligo fetch ena:PRJEB0021 (PRJEB0021): 0 of 1 files done, and nothing was downloaded\n" +
		"  ✗ SRR0000021  barcode_read_missing: The chemistry SC5P-R2 needs the read with the cell barcodes and the one with the transcript, but for run SRR0000021 the source lists only SRR0000021.fastq.gz.\n" +
		"the study is incomplete: " + misfit + "\n"; code != verifier.ExitIncomplete || stdout != want {
		t.Errorf("exit %d\n%s%s", code, stdout, stderr)
	}
	if asked := c.ena.Requests(); len(asked) != 0 {
		t.Errorf("asked for %v", asked)
	}
}

func TestAChemistryThatTheReadsDoNotShowIsNotConfirmed(t *testing.T) {
	c := newCLI(t, publicENA)
	c.cells("SRR0000021", 91)
	c.typed("PRJEB0021", "chemistry = \"SC3Pv3\"\n")
	const untold = "  ? SRR0000021  the chemistry SC3Pv3 is not confirmed: its read 1 does not show how long the UMI is\n"
	if code, stdout, _ := c.fetch("--config", c.conf, "PRJEB0021"); code != verifier.ExitOK || stdout != "colligo fetch ena:PRJEB0021 (PRJEB0021): 2 of 2 files done\n"+untold+"every file is done and verified\n" {
		t.Errorf("exit %d\n%s", code, stdout)
	}
	if _, stdout, _ := c.fetch("--config", c.conf, "--quiet", "PRJEB0021"); stdout != "colligo fetch ena:PRJEB0021 (PRJEB0021): 2 of 2 files done\nevery file is done and verified\n" {
		t.Errorf("quiet\n%s", stdout)
	}
	_, stdout, _ := c.fetch("--config", c.conf, "--json", "PRJEB0021")
	if got := fieldOf(t, stdout, "experiments", "chemistry_not_confirmed"); got != `[{"run":"SRR0000021","chemistry":"SC3Pv3","reason":"itsread1doesnotshowhowlongtheUMIis"}]` {
		t.Errorf("not confirmed %s", got)
	}
	if code, stdout, _ := c.recheck(); code != verifier.ExitOK || stdout != "colligo recheck ena:PRJEB0021 (PRJEB0021): 2 of 2 files as the source declares them now\n"+untold+"✓ NOTHING CHANGED  every source asked still declares what the study holds  exit 0\n" {
		t.Errorf("recheck: exit %d\n%s", code, stdout)
	}
	c.edit(`DELETE FROM facts WHERE kind = 'barcode'`)
	if code, stdout, _ := c.recheck(); code != verifier.ExitOK {
		t.Errorf("recheck of an older study: exit %d\n%s", code, stdout)
	} else {
		contains(t, stdout, "  ? SRR0000021  the chemistry SC3Pv3 is not confirmed: an older version of Colligo read its read 1, and colligo fetch reads it again\n")
	}
}
