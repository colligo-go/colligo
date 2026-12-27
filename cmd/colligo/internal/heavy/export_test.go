package heavy

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/internal/verifier"
)

func (c *cli) export(args ...string) (int, string, string) {
	c.t.Helper()
	var stdout, stderr bytes.Buffer
	code := Export(append([]string{"--config", c.conf}, args...), &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func rowsOf(t *testing.T, name string) []map[string]string {
	t.Helper()
	f, err := os.Open(name)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	table := csv.NewReader(f)
	if filepath.Ext(name) == ".tsv" {
		table.Comma = '\t'
	}
	lines, err := table.ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	var rows []map[string]string
	for _, line := range lines[1:] {
		row := map[string]string{}
		for i, column := range lines[0] {
			row[column] = line[i]
		}
		rows = append(rows, row)
	}
	return rows
}

func TestATableHasARowForEachFileOfTheStudy(t *testing.T) {
	c := withGENCODEAndEnsembl(t)
	if code, out, errs := c.adopt(c.made("made/index", genomeOfGENCODE, annotationOfGENCODE)...); code != verifier.ExitOK {
		t.Fatalf("exit %d\n%s%s", code, out, errs)
	}
	out := filepath.Join(c.dir, "files.tsv")
	code, said, errs := c.export("--out", out)
	if code != verifier.ExitOK || errs != "" || said != "colligo export: 5 files of the study ref: 4 verified, 1 adopted\n"+
		"  · the source publishes only a sum of 16 bits for 2 files: each file matches it, as 1 damaged file in 65,536 would\n"+
		"✓ WRITTEN  "+out+", and beside it "+out+".custody.json; the source publishes only a sum of 16 bits for 2 of them  exit 0\n" {
		t.Fatalf("exit %d\n%s%s", code, said, errs)
	}
	if step, shape, exit := c.lastRun(); step != "export" || shape != "export --config <value> --out <value>" || exit != 0 {
		t.Errorf("run %s %q exit %d", step, shape, exit)
	}
	rows := map[string]map[string]string{}
	for _, row := range rowsOf(t, out) {
		rows[row["name"]] = row
	}
	for name, want := range map[string]map[string]string{
		genomeOfGENCODE:     {"source": "gencode", "experiment": "GENCODE 45", "custody_state": "verified", "verified_fraction": "1", "source_checksum": "", "assembly": "GRCh38", "release": "GENCODE 45", "release_confidence": "confirmed", "chromosome_naming": "ucsc", "derived_from": ""},
		annotationOfEnsembl: {"source": "ensembl", "custody_state": "verified", "source_checksum": "weak", "chromosome_naming": "ensembl"},
		"made/index":        {"source": "lab", "experiment": "index", "sample": "star", "custody_state": "adopted", "size": "18", "incomplete": "", "derived_from": genomeOfGENCODE + ";" + annotationOfGENCODE, "builder": "STAR", "builder_version": "2.7.11b", "url": ""},
	} {
		for column, value := range want {
			if got, ok := rows[name][column]; !ok || got != value {
				t.Errorf("%s: %s is %q, want %q", name, column, got, value)
			}
		}
	}
	if len(rows) != 5 || rows[genomeOfGENCODE]["url"] == "" || rows[genomeOfGENCODE]["md5"] == "" || rows[genomeOfGENCODE]["last_verified_at"] == "" {
		t.Errorf("%d rows, and the genome is %v", len(rows), rows[genomeOfGENCODE])
	}
	for _, other := range []string{"files.CSV", "files.json"} {
		if code, _, errs := c.export("--quiet", "--out", filepath.Join(c.dir, other)); code != verifier.ExitOK {
			t.Errorf("%s: exit %d\n%s", other, code, errs)
		}
	}
	if rows := rowsOf(t, filepath.Join(c.dir, "files.CSV")); len(rows) != 5 {
		t.Errorf("%d rows as CSV", len(rows))
	}
	text, err := os.ReadFile(filepath.Join(c.dir, "files.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct{ Files []struct{ Name string } }
	if err := json.Unmarshal(text, &doc); err != nil || len(doc.Files) != 5 {
		t.Errorf("%d rows as JSON (%v)", len(doc.Files), err)
	}
}

func TestATableOfAStudyThatIsNotCompleteSaysSoInEachRow(t *testing.T) {
	c := newCLI(t, publicENA)
	c.fetched()
	out := filepath.Join(c.dir, "files.csv")
	c.edit(`UPDATE files SET status = 'pending', blake3_root = NULL, last_verified_at = NULL WHERE path LIKE '%_2.fastq.gz'`)
	c.edit(`DELETE FROM file_groups WHERE file_id IN (SELECT id FROM files WHERE path LIKE '%_2.fastq.gz')`)
	code, said, errs := c.export("--out", out)
	if code != verifier.ExitIncomplete || !strings.HasSuffix(said, "✗ NOT WRITTEN  the study is not complete; --permissive writes its table, which says so  exit 3\n") {
		t.Fatalf("exit %d\n%s%s", code, said, errs)
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Fatal("a refused table was written")
	}
	if code, said, _ = c.export("--out", out, "--permissive", "--quiet"); code != verifier.ExitOK || said != "! WRITTEN  "+out+", of a study that is not complete, and beside it "+out+".custody.json  exit 0 (--permissive)\n" {
		t.Fatalf("exit %d\n%s", code, said)
	}
	const why = "not every declared file is downloaded"
	rows := rowsOf(t, out)
	if len(rows) != 2 || rows[0]["incomplete"] != why || rows[1]["incomplete"] != why || rows[0]["verified_fraction"] != "1" || rows[1]["verified_fraction"] != "0" || rows[1]["custody_state"] != "unverified" || rows[1]["last_verified_at"] != "" {
		t.Errorf("the rows are %v", rows)
	}
	said = read(t, out+".custody.json")
	contains(t, said, `"complete": false`, `"reason": "`+why+`"`)

	c.edit(`UPDATE files SET status = 'superseded'`)
	if code, said, _ = c.export("--out", out); code != verifier.ExitIncomplete || said != "✗ NOT WRITTEN  the study holds no file; colligo status shows where it stands  exit 3\n" || len(rowsOf(t, out)) != 2 {
		t.Errorf("exit %d\n%s", code, said)
	}
}

func read(t *testing.T, name string) string {
	t.Helper()
	text, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return string(text)
}

func TestATableOfAStudyWithADamageIsNeverAnExportThatPassed(t *testing.T) {
	c := newCLI(t, publicENA)
	c.fetched()
	c.flipKeepingStat("ena/PRJEB0001/SRR0000001_1.fastq.gz", 33)
	c.verify("--config", c.conf, "--deep")
	out := filepath.Join(c.dir, "files.tsv")
	if code, said, _ := c.export("--out", out); code != verifier.ExitFatal || !strings.Contains(said, "✗ NOT WRITTEN") {
		t.Fatalf("exit %d\n%s", code, said)
	}
	if code, said, _ := c.export("--out", out, "--permissive"); code != verifier.ExitFatal || !strings.HasSuffix(said, "  exit 2\n") {
		t.Fatalf("--permissive: exit %d\n%s", code, said)
	}
	if rows := rowsOf(t, out); rows[0]["custody_state"] != "invalid" || rows[0]["verified_fraction"] != "0" || rows[1]["custody_state"] != "verified" {
		t.Errorf("the rows are %v", rows)
	}
}

func TestATableThatCannotBeWrittenSaysWhy(t *testing.T) {
	c := newCLI(t, publicENA)
	out := filepath.Join(c.dir, "files.tsv")
	if code, _, errs := c.export("--out", out); code != verifier.ExitUsage || !strings.Contains(errs, "no study database at ") {
		t.Fatalf("exit %d: %s", code, errs)
	}
	c.fetched()
	sheet := c.put("samples.csv", []byte("sample,condition\nS1,treated\n"))
	for name, k := range map[string]struct {
		args []string
		code int
		says string
	}{
		"no --out":                 {nil, verifier.ExitUsage, "colligo export: give --out, the table to write, with a name that ends in .tsv, .csv or .json\nnothing was written\n"},
		"another format":           {[]string{"--out", out + ".xlsx"}, verifier.ExitUsage, "with a name that ends in .tsv, .csv or .json"},
		"a path":                   {[]string{"--out", out, "a.fastq"}, verifier.ExitUsage, "it writes the whole study and takes no path"},
		"a flag that is not there": {[]string{"--out", out, "--jobs", "2"}, verifier.ExitUsage, "-jobs"},
		"a sheet of someone":       {[]string{"--out", sheet}, verifier.ExitUsage, "samples.csv is there and was not replaced: no .custody.json beside it says that colligo export wrote it\nno table was written\n"},
		"a folder not there":       {[]string{"--out", filepath.Join(c.dir, "gone", "files.tsv")}, verifier.ExitFatal, "files.tsv was not written"},
	} {
		code, said, errs := c.export(k.args...)
		if code != k.code || said != "" || !strings.Contains(errs, k.says) {
			t.Errorf("%s: exit %d, %q, %q", name, code, said, errs)
		}
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) || read(t, sheet) != "sample,condition\nS1,treated\n" {
		t.Error("a refused table was written")
	}
	if code, said, errs := c.export("-h"); code != verifier.ExitOK || said != "" || !strings.HasPrefix(errs, "usage: colligo export") || !strings.Contains(errs, "-journal-mode") {
		t.Errorf("-h: exit %d, %s", code, errs)
	}
}
