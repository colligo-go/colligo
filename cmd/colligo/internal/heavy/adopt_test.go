package heavy

import (
	"bytes"
	"crypto/md5"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/internal/adopt"
	"github.com/colligo-go/colligo/internal/enafake"
	"github.com/colligo-go/colligo/internal/store"
	"github.com/colligo-go/colligo/internal/verifier"
)

const publicEGA = publicENA + "\n[sources.ega]\nclassification = \"public\"\n\n[experiments.EGAD1]\ntype = \"rnaseq\"\n"

func (c *cli) adopt(args ...string) (int, string, string) {
	c.t.Helper()
	var stdout, stderr bytes.Buffer
	code := Adopt(append([]string{"--config", c.conf}, args...), &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func (c *cli) put(rel string, data []byte) string {
	c.t.Helper()
	path := filepath.Join(c.dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		c.t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		c.t.Fatal(err)
	}
	return path
}

func (c *cli) edit(statement string, args ...any) {
	c.t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(c.dir, "study.db"))
	if err != nil {
		c.t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(statement, args...); err != nil {
		c.t.Fatal(err)
	}
}

func contains(t *testing.T, out string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}
}

func TestAdoptTakesAListAndEveryCommandAgreesOnIt(t *testing.T) {
	c := newCLI(t, publicEGA)
	data := enafake.Gzip(t, enafake.FASTQ("S1", 20, 50, 'A'))
	sum := md5.Sum(data)
	c.put("raw/s1.fastq.gz", data)
	c.put("raw/s2.fastq.gz", data)
	c.put("raw/x.sra", []byte("NCBI.sra and the rest"))
	list := c.put("raw/list.csv", []byte("path,sample,md5\ns1.fastq.gz,S1,"+hex.EncodeToString(sum[:])+"\ns2.fastq.gz,S2,\nx.sra,S3,\n"))
	args := []string{"--source", "ega", "--experiment", "EGAD1", "--manifest", list}

	code, stdout, stderr := c.adopt(args...)
	if code != verifier.ExitOK || stderr != "" {
		t.Fatalf("exit %d\n%s%s", code, stdout, stderr)
	}
	contains(t, stdout, "colligo adopt ega:EGAD1: 3 files, ", ": 1 done, 2 adopted\n",
		"  ! 1 file is in a format colligo does not read (sra): only the hashes are kept, and the content was not checked\n",
		"  ! 2 files have no MD5 to compare with: colligo can tell from now on whether they change, and not that they arrived whole\n",
		"  ! the same content under different samples: raw/s1.fastq.gz (S1 of ega:EGAD1), raw/s2.fastq.gz (S2 of ega:EGAD1); as replicates they would count twice\n",
		"✓ UNDER CUSTODY  every file is recorded, and colligo verify reads it again  exit 0\n")
	if _, stdout, _ = c.adopt(append(args, "--quiet")...); stdout != "✓ UNDER CUSTODY  every file is recorded, and colligo verify reads it again  exit 0\n" {
		t.Errorf("--quiet: %s", stdout)
	}

	_, stdout, _ = c.adopt(append(args, "--json")...)
	var doc struct {
		Source, Experiment string
		Counts             map[string]int
		Files              []struct {
			Path, Sample, Outcome, Format string
			ContentChecked                bool   `json:"content_checked"`
			Root                          string `json:"blake3_root"`
			Read                          int64  `json:"bytes_read"`
		}
		Duplicates []struct {
			Root  string `json:"blake3_root"`
			Files []struct{ Path, Experiment, Sample string }
		}
		ExitCode int `json:"exit_code"`
	}
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		t.Fatalf("%v\n%s", err, stdout)
	}
	if doc.Source != "ega" || doc.Experiment != "EGAD1" || doc.Counts["unchanged"] != 3 || len(doc.Files) != 3 || len(doc.Duplicates) != 1 || len(doc.Duplicates[0].Files) != 2 {
		t.Fatalf("%+v", doc)
	}
	if f := doc.Files[2]; f.Path != "raw/x.sra" || f.Sample != "S3" || f.Format != "sra" || f.ContentChecked || len(f.Root) != 64 || f.Read != 0 || !doc.Files[0].ContentChecked {
		t.Fatalf("%+v", doc.Files)
	}

	code, stdout, _ = c.status("--config", c.conf)
	if code != verifier.ExitOK {
		t.Fatalf("status exit %d\n%s", code, stdout)
	}
	contains(t, stdout, "ega:EGAD1  incomplete: 3 files (no count declared) → 3 adopted → 1 verified\n",
		"custody: 1 verified, 2 adopted, 0 stale, 0 unverified, 0 invalid\n",
		"  · 2 files are adopted: their content is the one the study took, and no checksum was given to say that they arrived whole\n",
		"  ! 1 file is in a format colligo does not read (sra): only the hashes are kept, and the content was not checked\n",
		"  ! the same content under different samples: ",
		"INCOMPLETE  no source has declared how many files the experiment has")
	_, stdout, _ = c.status("--config", c.conf, "--json")
	contains(t, stdout, `"adopted": 3,`, `"origin": "adopted"`, `"custody": "adopted"`, `"duplicates": [`+"\n    {")

	c.flipKeepingStat("raw/x.sra", 15)
	if code, stdout, _ = c.verify("--config", c.conf, "--deep"); code != verifier.ExitFatal {
		t.Fatalf("verify exit %d\n%s", code, stdout)
	}
	contains(t, stdout, "colligo verify (deep): 3 files under custody, ", "✗ raw/x.sra  stale: group 0 of 1 no longer matches the chaining value verified when the file was adopted")
	code, stdout, _ = c.adopt(args...)
	if code != verifier.ExitFatal {
		t.Fatalf("exit %d\n%s", code, stdout)
	}
	contains(t, stdout, "2 unchanged, 1 stale", "✗ raw/x.sra  stale: ", "✗ FAILED  a file above is not the one it was said to be, or was not read  exit 2")
	if code, stdout, _ = c.verify("--config", c.conf); code != verifier.ExitFatal {
		t.Fatalf("verify exit %d with the damage still there\n%s", code, stdout)
	}
	contains(t, stdout, "✗ raw/x.sra  stale: found by an earlier run and not read again: group 0 of 1 no longer matches", "; colligo adopt takes it again once the content it had is back at its path\n")
	c.flipKeepingStat("raw/x.sra", 15)
	if code, stdout, _ = c.adopt(args...); code != verifier.ExitOK {
		t.Fatalf("exit %d with the content back\n%s", code, stdout)
	}
	if code, stdout, _ = c.verify("--config", c.conf); code != verifier.ExitOK {
		t.Fatalf("verify exit %d with the content back\n%s", code, stdout)
	}

	var step, shape, kind string
	db, err := sql.Open("sqlite", "file:"+filepath.Join(c.dir, "study.db")+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.QueryRow(`SELECT step, argv_shape, (SELECT type FROM experiments) FROM tool_runs WHERE step = 'adopt' ORDER BY id LIMIT 1`).Scan(&step, &shape, &kind); err != nil ||
		shape != "adopt --config <value> --experiment <value> --manifest <value> --source <value>" || kind != "rnaseq" {
		t.Fatalf("run %q of a study of %q (%v)", shape, kind, err)
	}
}

func TestAdoptFindsTheTypeOfItsExperimentInAnyLetterCase(t *testing.T) {
	c := newCLI(t, strings.Replace(publicEGA, "EGAD1", "egad1", 1))
	name := c.put("a.fastq.gz", enafake.Gzip(t, enafake.FASTQ("S1", 20, 50, 'A')))
	if code, stdout, stderr := c.adopt("--config", c.conf, "--source", "ega", "--experiment", "EGAD1", "--sample", "S1", name); code != verifier.ExitOK {
		t.Fatalf("exit %d\n%s%s", code, stdout, stderr)
	}
	db, err := sql.Open("sqlite", "file:"+filepath.Join(c.dir, "study.db")+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var id, kind string
	if err := db.QueryRow(`SELECT id, type FROM experiments`).Scan(&id, &kind); err != nil || id != "EGAD1" || kind != "rnaseq" {
		t.Errorf("%s is recorded with the type %q (%v)", id, kind, err)
	}
}

func TestADeepVerifyKnowsAgainAFormatThatHasNoExtractor(t *testing.T) {
	c := newCLI(t, publicEGA)
	c.put("raw/a.bam", enafake.Gzip(t, []byte("BAM\x01\x00\x00\x00\x00\x00\x00\x00\x00")))
	c.put("raw/b.vcf.gz", enafake.Gzip(t, []byte("##fileformat=VCFv4.2\n")))
	list := c.put("raw/list.csv", []byte("path,sample,format\na.bam,S1,bam\nb.vcf.gz,S1,vcf\n"))
	if code, stdout, stderr := c.adopt("--source", "ega", "--experiment", "EGAD1", "--manifest", list); code != verifier.ExitOK {
		t.Fatalf("exit %d\n%s%s", code, stdout, stderr)
	}
	for range 2 {
		code, stdout, stderr := c.verify("--config", c.conf, "--deep")
		if code != verifier.ExitOK {
			t.Fatalf("exit %d for files that nobody touched\n%s%s", code, stdout, stderr)
		}
		contains(t, stdout, "2 verified")
	}
}

func TestAdoptOfFilesGivenOneByOne(t *testing.T) {
	c := newCLI(t, publicEGA)
	data := enafake.Gzip(t, enafake.FASTQ("S1", 20, 50, 'A'))
	sum := md5.Sum(data)
	one, cut := c.put("a.fastq.gz", data), c.put("b.fastq.gz", data[:60])
	t.Chdir(c.dir)
	code, stdout, stderr := c.adopt("--source", "ega", "--experiment", "EGAD1", "--sample", "S1", "--md5", hex.EncodeToString(sum[:]), "a.fastq.gz")
	if code != verifier.ExitOK || !strings.Contains(stdout, "1 done") {
		t.Fatalf("exit %d\n%s%s", code, stdout, stderr)
	}
	code, stdout, _ = c.adopt("--source", "ega", "--experiment", "EGAD1", "--sample", "S1", one, cut)
	if code != verifier.ExitIncomplete {
		t.Fatalf("exit %d\n%s", code, stdout)
	}
	contains(t, stdout, "2 files, 60 bytes read: 1 unchanged, 1 invalid", "  ✗ b.fastq.gz  invalid: structure_invalid: ", "✗ FAILED  a check above failed; the files are recorded, and colligo status lists them  exit 3\n")
	code, stdout, _ = c.adopt("--source", "ega", "--experiment", "EGAD1", "--sample", "S1", "--permissive", one, cut)
	if code != verifier.ExitOK || !strings.HasSuffix(stdout, "exit 0 (--permissive)\n") || !strings.Contains(stdout, "✗ FAILED") {
		t.Fatalf("exit %d\n%s", code, stdout)
	}
	_, stdout, _ = c.status("--config", c.conf)
	contains(t, stdout, "✗ b.fastq.gz  invalid: the last adopt found structure_invalid (blocking)", "INCOMPLETE  not every adopted file is under custody")
}

func TestAdoptTakesTheMD5OfTheListThatCameWithTheFiles(t *testing.T) {
	c := newCLI(t, publicEGA)
	one, two := enafake.Gzip(t, enafake.FASTQ("S1", 20, 50, 'A')), enafake.Gzip(t, enafake.FASTQ("S1", 20, 50, 'C'))
	files := []string{c.put("raw/CRR1/CRR1_f1.fq.gz", one), c.put("raw/CRR1/CRR1_r2.fq.gz", two)}
	var lines string
	for _, f := range []struct {
		name string
		data []byte
	}{{"CRR1_f1.fq.gz", one}, {"CRR1_r2.fq.gz", two}, {"CRR1.sra", nil}} {
		sum := md5.Sum(f.data)
		lines += hex.EncodeToString(sum[:]) + "\t/CRA1/CRR1/" + f.name + "\n"
	}
	sums := c.put("raw/md5sum.txt", []byte(lines))
	list := c.put("raw/list.csv", []byte("path,sample\nCRR1/CRR1_f1.fq.gz,S1\nCRR1/CRR1_r2.fq.gz,S1\n"))
	base := []string{"--source", "ega", "--experiment", "EGAD1", "--md5sum", sums}
	for name, args := range map[string][]string{"files": append([]string{"--sample", "S1"}, files...), "a list of files": {"--manifest", list}} {
		code, stdout, stderr := c.adopt(append(base, args...)...)
		if code != verifier.ExitOK || !strings.Contains(stdout, ": 2 done\n") || strings.Contains(stdout, "no MD5 to compare with") {
			t.Errorf("%s: exit %d\n%s%s", name, code, stdout, stderr)
		}
		c.edit(`DELETE FROM files`)
	}
	c.put("raw/CRR1/CRR1_r2.fq.gz", one)
	code, stdout, _ := c.adopt(append(base, "--manifest", list)...)
	if code != verifier.ExitFatal {
		t.Fatalf("exit %d\n%s", code, stdout)
	}
	contains(t, stdout, "1 done, 1 failed", "✗ raw/CRR1/CRR1_r2.fq.gz  failed: checksum_mismatch: ")
}

func TestWhatAnAdoptNoticesIsSaidFileByFile(t *testing.T) {
	c := newCLI(t, publicEGA)
	one, two := enafake.FASTQ("S1", 20, 50, 'A'), enafake.FASTQ("S1", 20, 50, 'C')
	files := []string{c.put("s1_1.fastq", append(one, "\n\n"...)), c.put("s1_1.fastq.gz", enafake.Gzip(t, one)), c.put("s1_2.fastq.gz", enafake.Gzip(t, two))}
	args := append([]string{"--source", "ega", "--experiment", "EGAD1", "--sample", "S1"}, files...)
	code, stdout, stderr := c.adopt(args...)
	if code != verifier.ExitOK {
		t.Fatalf("exit %d\n%s%s", code, stdout, stderr)
	}
	contains(t, stdout, "  ! s1_1.fastq  trailing_blank_lines: ", "  ! s1_2.fastq.gz  not compared with its mate: a mate is there in more than one copy, so no pair is certain\n")

	c.edit(`DELETE FROM files`)
	_, stdout, _ = c.adopt(append([]string{"--json"}, args...)...)
	var doc struct {
		Files []struct {
			Path        string
			NotCompared string `json:"pair_not_compared"`
			Notes       []struct{ ID, Severity string }
		}
	}
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil || len(doc.Files) != 3 {
		t.Fatalf("%v\n%s", err, stdout)
	}
	if notes := doc.Files[0].Notes; len(notes) != 1 || notes[0].ID != "trailing_blank_lines" || notes[0].Severity != "advisory" || doc.Files[2].NotCompared == "" {
		t.Fatalf("%+v", doc.Files)
	}
}

func TestAnAdoptThatCannotStartAdoptsNothing(t *testing.T) {
	c := newCLI(t, publicEGA)
	data := enafake.Gzip(t, enafake.FASTQ("S1", 20, 50, 'A'))
	one, two := c.put("a.fastq.gz", data), c.put("b.fastq.gz", data)
	list := c.put("list.csv", []byte("path,sample\nabsent.fastq.gz,S1\na.fastq.gz,S1\n"))
	sum := md5.Sum(data)
	sums := c.put("md5sum.txt", []byte(hex.EncodeToString(sum[:])+"  a.fastq.gz\n"))
	base := []string{"--source", "ega", "--experiment", "EGAD1"}
	for name, tc := range map[string]struct {
		args []string
		want string
	}{
		"no source":                    {[]string{"--experiment", "EGAD1", "--sample", "S1", one}, "--source says where the files came from"},
		"no experiment":                {[]string{"--source", "ega", "--sample", "S1", one}, "--experiment names the experiment"},
		"no sample":                    {append(base, one), "--sample names the sample"},
		"no file":                      {append(base, "--sample", "S1"), "give the files to adopt"},
		"one MD5 for two files":        {append(base, "--sample", "S1", "--md5", strings.Repeat("0", 32), one, two), "--md5 is of one file"},
		"an MD5 and a list of them":    {append(base, "--sample", "S1", "--md5", strings.Repeat("0", 32), "--md5sum", sums, one), "--md5 is the MD5 of the file, and --md5sum the list"},
		"no line for a file":           {append(base, "--sample", "S1", "--md5sum", sums, one, two), "b.fastq.gz: the list of MD5 does not name it"},
		"no list of MD5 there":         {append(base, "--sample", "S1", "--md5sum", sums+"x", one), "list " + sums + "x: "},
		"a list and a file":            {append(base, "--manifest", list, one), "--manifest lists every file"},
		"a list and a sample":          {append(base, "--manifest", list, "--sample", "S1"), "--manifest lists every file"},
		"a list and a format":          {append(base, "--manifest", list, "--format", "vcf"), "--manifest lists every file"},
		"a list and an MD5":            {append(base, "--manifest", list, "--md5", strings.Repeat("0", 32)), "--manifest lists every file"},
		"a source without its class":   {[]string{"--source", "geo", "--experiment", "GSE1", "--sample", "S1", one}, "source geo has no classification"},
		"a list with a file not there": {append(base, "--manifest", list), "line 2: " + filepath.Join(c.dir, "absent.fastq.gz") + ": no file is there"},
		"a list that is not there":     {append(base, "--manifest", list+"x"), "list " + list + "x: "},
		"no worker":                    {append(base, "--sample", "S1", "--jobs", "0", one), "--jobs takes a number of files above 0"},
		"an unknown flag":              {[]string{"--verbose"}, "run colligo adopt -h for the flags"},
	} {
		code, stdout, stderr := c.adopt(tc.args...)
		if code != verifier.ExitUsage || stdout != "" || !strings.Contains(stderr, tc.want) || (name != "an unknown flag" && !strings.HasSuffix(stderr, "\nnothing was adopted\n")) {
			t.Errorf("%s: exit %d\n%s%s", name, code, stdout, stderr)
		}
	}
	if _, err := os.Stat(filepath.Join(c.dir, "study.db")); err == nil {
		t.Fatal("a command that could not start created the study")
	}
	if code, _, stderr := c.adopt("-h"); code != verifier.ExitOK || !strings.Contains(stderr, "usage: colligo adopt") {
		t.Errorf("help: exit %d", code)
	}
}

func TestAnAdoptTheStudyRefusesSaysWhyAndEndsItsRun(t *testing.T) {
	c := newCLI(t, publicEGA)
	c.fetched()
	code, stdout, stderr := c.adopt("--source", "ega", "--experiment", "EGAD1", "--sample", "S1", filepath.Join(c.dir, "ena", "PRJEB0001", "SRR0000001_1.fastq.gz"))
	if code != verifier.ExitUsage || stdout != "" || !strings.Contains(stderr, "colligo fetch downloaded it into this study") || !strings.HasSuffix(stderr, "nothing was adopted\n") {
		t.Fatalf("exit %d\n%s%s", code, stdout, stderr)
	}
	if _, _, stderr = c.status("--config", c.conf); strings.Contains(stderr, "adopt") {
		t.Fatalf("the refused adopt is taken for an interrupted one: %s", stderr)
	}
}

func TestADownloadIntoAnAdoptedPathIsRefused(t *testing.T) {
	c := newCLI(t, publicEGA)
	path := c.put("ena/PRJEB0001/SRR0000001_1.fastq.gz", enafake.Gzip(t, enafake.FASTQ("S1", 20, 50, 'A')))
	if code, stdout, stderr := c.adopt("--source", "ena", "--experiment", "PRJEB0001", "--sample", "SRR0000001", path); code != verifier.ExitOK {
		t.Fatalf("exit %d\n%s%s", code, stdout, stderr)
	}
	code, stdout, stderr := c.fetch("--config", c.conf, "ena:PRJEB0001")
	if code != verifier.ExitUsage || !strings.Contains(stdout+stderr, "this study already holds a file adopted at this path, and a download never takes its place") {
		t.Fatalf("exit %d\n%s%s", code, stdout, stderr)
	}
	if _, stdout, _ := c.status("--config", c.conf); !strings.Contains(stdout, "custody: 0 verified, 1 adopted") {
		t.Fatalf("status\n%s", stdout)
	}
}

func TestAClockThatIsBehindStopsEveryCommandThatWrites(t *testing.T) {
	c := newCLI(t, publicEGA)
	c.fetched()
	file := c.put("a.fastq.gz", enafake.Gzip(t, enafake.FASTQ("S1", 20, 50, 'A')))
	c.edit(`UPDATE tool_runs SET ended_at = '2999-01-01T00:00:00.000Z'`)
	const behind = "behind the last event this study recorded (2999-01-01T00:00:00.000Z)"
	take := []string{"--source", "ega", "--experiment", "EGAD1", "--sample", "S1", file}
	for command, attempt := range map[string]func(...string) (int, string, string){
		"adopt": func(more ...string) (int, string, string) { return c.adopt(append(take, more...)...) },
		"verify": func(more ...string) (int, string, string) {
			return c.verify(append([]string{"--config", c.conf}, more...)...)
		},
		"fetch": func(more ...string) (int, string, string) {
			return c.fetch(append([]string{"--config", c.conf, "ena:PRJEB0001"}, more...)...)
		},
	} {
		code, stdout, stderr := attempt()
		if code != verifier.ExitIncomplete || stdout != "" || !strings.Contains(stderr, behind) || !strings.Contains(stderr, "\nnothing was ") || !strings.Contains(stderr, "correct the clock; if it is right now and was wrong then, --permissive goes on") {
			t.Errorf("%s: exit %d\n%s%s", command, code, stdout, stderr)
		}
	}
	if code, _, stderr := c.status("--config", c.conf); code != verifier.ExitOK || !strings.Contains(stderr, behind) {
		t.Errorf("status: exit %d\n%s", code, stderr)
	}
	if code, stdout, stderr := c.adopt(append(take, "--permissive")...); code != verifier.ExitOK || !strings.Contains(stderr, behind) || !strings.Contains(stdout, "1 adopted") {
		t.Errorf("--permissive: exit %d\n%s%s", code, stdout, stderr)
	}
	if code, stdout, stderr := c.verify("--config", c.conf); code != verifier.ExitOK || stderr != "" {
		t.Errorf("after an event with the right clock: exit %d\n%s%s", code, stdout, stderr)
	}
}

func TestNoVerdictBlamesAFileWhenTheStudyCannotRecordTheRun(t *testing.T) {
	c := newCLI(t, publicEGA)
	c.fetched()
	file := c.put("a.fastq.gz", enafake.Gzip(t, enafake.FASTQ("S1", 20, 50, 'A')))
	c.edit(`CREATE TRIGGER no_room BEFORE UPDATE ON tool_runs BEGIN SELECT RAISE(ABORT, 'no room'); END`)
	for command, attempt := range map[string]func() (int, string, string){
		"adopt": func() (int, string, string) {
			return c.adopt("--source", "ega", "--experiment", "EGAD1", "--sample", "S1", file)
		},
		"recheck": func() (int, string, string) { return c.recheck() },
		"status":  func() (int, string, string) { return c.status("--config", c.conf) },
		"verify":  func() (int, string, string) { return c.verify("--config", c.conf) },
	} {
		code, stdout, stderr := attempt()
		if code != verifier.ExitFatal || !strings.Contains(stderr, "no room") || !strings.HasSuffix(stdout, "\n✗ FAILED  the run could not finish or be recorded in the study: see the error above  exit 2\n") {
			t.Errorf("%s: exit %d\n%s%s", command, code, stdout, stderr)
		}
	}
}

func TestAnAdoptStoppedBeforeItsFirstReadSaysSo(t *testing.T) {
	var out strings.Builder
	req := adopt.Request{Source: "ega", Experiment: "EGAD1"}
	if err := emitAdopt(&out, req, adopt.Result{}, verifier.ExitInterrupted, &fetchSettings{}); err != nil {
		t.Fatal(err)
	}
	if want := "colligo adopt ega:EGAD1: 0 files, 0 bytes read: nothing was read\n! INTERRUPTED  run the same colligo adopt again: the files already read are not read again  exit 4\n"; out.String() != want {
		t.Fatalf("got %s", out.String())
	}
}

func TestAnInterruptedAdoptIsReportedWithHowToGoOn(t *testing.T) {
	in := &store.Interruption{Step: "adopt", StartedAt: "2026-12-24T10:00:00Z", NotAdopted: 3}
	got := strings.Join(interruption(in, &fetchSettings{configFile: "colligo.toml"}), "\n")
	if want := "colligo: the adopt started at 2026-12-24T10:00:00Z was killed before it ended; 3 files are not adopted yet\n  to resume, run the same colligo adopt again: the files already read are not read again"; got != want {
		t.Fatalf("got %s", got)
	}
	if got := strings.Join(interruption(&store.Interruption{Step: "adopt", StartedAt: "2026-12-24T10:00:00Z", Cancelled: true}, &fetchSettings{}), "\n"); !strings.HasPrefix(got, "colligo: the adopt started at 2026-12-24T10:00:00Z was interrupted\n  to resume, run") {
		t.Fatalf("got %s", got)
	}
}

func TestVerifyScrubReadsUpToItsCeilingAndSaysWhatWaits(t *testing.T) {
	c := newCLI(t, publicENA+"\n[verify]\nscrub_io_cap = \"1B\"\n")
	c.fetched()
	c.edit(`UPDATE files SET last_verified_at = '2026-01-02T00:00:00.000Z' WHERE path LIKE '%_1.fastq.gz'`)
	c.edit(`UPDATE files SET last_verified_at = '2026-01-01T00:00:00.000Z' WHERE path LIKE '%_2.fastq.gz'`)
	code, stdout, stderr := c.verify("--config", c.conf, "--scrub")
	if code != verifier.ExitOK || stderr != "" {
		t.Fatalf("exit %d\n%s%s", code, stdout, stderr)
	}
	contains(t, stdout, "colligo verify (scrub): 2 files under custody, ", ": 1 verified, 1 unchanged\n",
		"  ! 1 file waits for the next scrub: [verify] scrub_io_cap lets one read 1 bytes, and the oldest read left is of 2026-01-02T00:00:00.000Z\n",
		"✓ NOTHING FOUND  1 read and verified, 1 not read (stat unchanged)  exit 0\n")
	_, stdout, _ = c.verify("--config", c.conf, "--scrub", "--json")
	var doc struct {
		Mode    string `json:"mode"`
		Ceiling int64  `json:"scrub_io_cap"`
		Oldest  string `json:"oldest_read"`
	}
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil || doc.Mode != "scrub" || doc.Ceiling != 1 || doc.Oldest <= "2026-01-02" {
		t.Fatalf("%+v (%v)\n%s", doc, err, stdout)
	}
	for _, other := range []string{"--deep", "--trust-mtime"} {
		if code, _, stderr := c.verify("--config", c.conf, "--scrub", other); code != verifier.ExitUsage || !strings.Contains(stderr, "give one") {
			t.Errorf("--scrub %s: exit %d\n%s", other, code, stderr)
		}
	}
	if err := os.WriteFile(c.conf, []byte(publicENA+"\n[verify]\nscrub_io_cap = \"99999999TB\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, _, stderr := c.verify("--config", c.conf, "--scrub"); code != verifier.ExitUsage || !strings.Contains(stderr, "too large a size") {
		t.Errorf("a ceiling no number holds: exit %d\n%s", code, stderr)
	}
}

func TestStatusOfAnExperimentWithDownloadedAndAdoptedFiles(t *testing.T) {
	c := newCLI(t, publicENA)
	c.fetched()
	path := c.put("extra.fastq.gz", enafake.Gzip(t, enafake.FASTQ("S9", 20, 50, 'A')))
	if code, stdout, stderr := c.adopt("--source", "ena", "--experiment", "PRJEB0001", "--sample", "S9", path); code != verifier.ExitOK {
		t.Fatalf("exit %d\n%s%s", code, stdout, stderr)
	}
	_, stdout, _ := c.status("--config", c.conf)
	contains(t, stdout, "ena:PRJEB0001  complete: 3 files (2 declared by the source, 1 adopted) → 3 downloaded or adopted → 2 verified\n",
		"COMPLETE  2 of 3 files verified within the window, 1 adopted without a checksum  exit 0\n")
	c.edit(`UPDATE files SET last_verified_at = '2020-01-01T00:00:00.000Z' WHERE path LIKE '%_1.fastq.gz'`)
	_, stdout, _ = c.status("--config", c.conf)
	contains(t, stdout, "COMPLETE  1 of 3 files verified within the window, 1 adopted without a checksum; colligo verify --deep reads the others  exit 0\n")
}
