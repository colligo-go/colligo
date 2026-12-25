package heavy

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/internal/enafake"
	"github.com/colligo-go/colligo/internal/store"
	"github.com/colligo-go/colligo/internal/verifier"
)

const withResults = publicENA + "\n[results]\ntable = \"rnaseq_qc\"\nfields = [\"mapped\"]\n"

func (c *cli) mapped(sample string, reads int, from string) {
	c.t.Helper()
	c.edit(store.ResultInputsDDL)
	c.edit(`CREATE TABLE IF NOT EXISTS rnaseq_qc (sample TEXT, mapped INTEGER, UNIQUE(sample))`)
	c.edit(`INSERT INTO tool_runs (contract_version, tool, tool_version, git_sha, go_version, argv_shape, started_at) VALUES (3, 'scribo', 'v', 's', 'g', '{}', 't')`)
	c.edit(`INSERT INTO rnaseq_qc VALUES (?, ?) ON CONFLICT (sample) DO UPDATE SET mapped = excluded.mapped`, sample, reads)
	c.edit(`INSERT INTO result_inputs (run_id, result_table, record_key, field, input_root, input_kind, recorded_at)
		SELECT (SELECT max(id) FROM tool_runs), 'rnaseq_qc', ?, 'mapped', blake3_root, 'file', 't' FROM files WHERE path LIKE ? AND status = 'done'`, `[["sample","`+sample+`"]]`, from)
}

func TestStatusGoesUpToTheResultsThatTheConfigurationNames(t *testing.T) {
	c := newCLI(t, withResults)
	c.single("PRJEB0001", "SRR0000002")
	c.fetched()
	state := func(exit int, wants ...string) {
		t.Helper()
		code, stdout, stderr := c.status("--config", c.conf, "--require-complete")
		if code != exit || stderr != "" {
			t.Errorf("exit %d, want %d\n%s", code, exit, stderr)
		}
		contains(t, stdout, wants...)
	}
	const lacking = "✗ INCOMPLETE  a sample does not have its results in rnaseq_qc  exit 3\n"
	state(verifier.ExitIncomplete, "ena:PRJEB0001  incomplete: 3 files (3 declared by the source) → 3 downloaded → 3 verified → 0 of 2 samples processed\n"+
		"  SRR0000001  2 → 2 → 2 → not processed: the study has no table rnaseq_qc\n", lacking)

	c.mapped("SRR0000001", 40, "%/SRR0000001_%")
	state(verifier.ExitIncomplete, " → 3 verified → 1 of 2 samples processed\n  SRR0000001  2 → 2 → 2 → processed\n  SRR0000002  1 → 1 → 1 → not processed: rnaseq_qc has no record of it\n", lacking)
	code, stdout, _ := c.status("--config", c.conf, "--json")
	if got := fieldOf(t, stdout, "experiments", "samples"); code != verifier.ExitOK || !strings.Contains(got, `"verified":2,"processed":true},{`) ||
		!strings.Contains(got, `"verified":1,"processed":false,"reason":"rnaseq_qchasnorecordofit"}`) || fieldOf(t, stdout, "experiments", "processed") != "1" || fieldOf(t, stdout, "complete") != "false" {
		t.Errorf("exit %d\n%s", code, stdout)
	}
	if code, stdout, stderr := c.manifest("--config", c.conf, "--out", filepath.Join(c.dir, "manifest.json")); code != verifier.ExitOK {
		t.Errorf("a manifest is of the files, and they are all there: exit %d\n%s%s", code, stdout, stderr)
	}

	c.mapped("SRR0000002", 20, "%/SRR0000002.%")
	state(verifier.ExitOK, " → 3 verified → 2 of 2 samples processed\n", "✓ COMPLETE AND VERIFIED")

	c.ena.Swap("SRR0000002", "SRR0000002.fastq.gz", enafake.Gzip(t, enafake.FASTQ("SRR0000002", 30, 70, 'T')))
	for range 2 {
		c.fetch("--config", c.conf, "ena:PRJEB0001")
	}
	state(verifier.ExitIncomplete, " → 3 verified → 1 of 2 samples processed\n", "  SRR0000002  1 → 1 → 1 → not processed: its record in rnaseq_qc has a stale value for mapped, and scribo stale says why\n", lacking)
	c.mapped("SRR0000002", 30, "%/SRR0000002.%")
	state(verifier.ExitOK, " → 3 verified → 2 of 2 samples processed\n", "✓ COMPLETE AND VERIFIED")
}

func TestWithoutResultsInTheConfigurationTheFunnelEndsAtVerified(t *testing.T) {
	c := newCLI(t, publicENA)
	c.fetched()
	code, stdout, _ := c.status("--config", c.conf, "--require-complete")
	if code != verifier.ExitOK || strings.Contains(stdout, "processed") {
		t.Errorf("exit %d\n%s", code, stdout)
	}
	_, stdout, _ = c.status("--config", c.conf, "--json")
	if fieldOf(t, stdout, "experiments", "processed") != "null" || fieldOf(t, stdout, "experiments", "samples", "processed") != "null" {
		t.Errorf("null is what says that nothing is expected\n%s", stdout)
	}
}

func TestAResultThatIsNotOfTheContractStopsTheStatus(t *testing.T) {
	c := newCLI(t, withResults)
	c.fetched()
	c.mapped("SRR0000001", 40, "%/SRR0000001_%")
	c.edit(`UPDATE result_inputs SET input_kind = 'result'`)
	code, stdout, stderr := c.status("--config", c.conf)
	if code != verifier.ExitFatal || stdout != "" || !strings.Contains(stderr, "result_inputs row 1: it is not written as CONTRACT.md §3 says") {
		t.Errorf("exit %d\n%s%s", code, stdout, stderr)
	}
}
