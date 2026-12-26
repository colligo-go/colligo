package text_test

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/internal/diagnoses"
	"github.com/colligo-go/colligo/internal/render/text"
	"github.com/colligo-go/colligo/internal/render/theme"
	"github.com/colligo-go/colligo/internal/verifier"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
)

func options(code int) text.Options {
	return text.Options{Theme: theme.NoColor(), ExitCode: code}
}

func render(t *testing.T, r verifier.Report, o text.Options) string {
	t.Helper()
	var out strings.Builder
	if err := text.Check(&out, r, o); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func fastq(reads int) []byte {
	var b strings.Builder
	for i := 0; i < reads; i++ {
		b.WriteString("@r\nACGTACGTAC\n+\nFFFFFFFFFF\n")
	}
	return []byte(b.String())
}

func TestAReportOnRestrictedNamesIsThePublicOneWithOtherNames(t *testing.T) {
	dir := t.TempDir()
	otherBases := int64(9)
	reported := func(folder secret.Name, declared func(base string) secret.Name) string {
		run := model.Sample{Accession: "SRR0000001", SourceStatus: "public", Declared: model.RunCounts{BaseCount: &otherBases}}
		var names []secret.Name
		for i, base := range []string{"patient-1.fastq", "patient-2.fastq", "patient-3.fastq"} {
			if err := os.WriteFile(filepath.Join(dir, base), fastq(17+i), 0o644); err != nil {
				t.Fatal(err)
			}
			names = append(names, folder.Join(secret.NewName(base)))
			if i < 2 {
				run.Artifacts = append(run.Artifacts, model.Artifact{Name: declared(base + []string{"", ".gz"}[i])})
			}
		}
		report, err := verifier.CheckAgainstSource(t.Context(), names, verifier.Declaration{Source: "ena", Accession: run.Accession, Samples: []model.Sample{run}}, verifier.Options{})
		if err != nil {
			t.Fatal(err)
		}
		report.Elapsed = 0
		return strings.Join(strings.Fields(render(t, report, options(verifier.ExitIncomplete))), " ")
	}
	public := reported(secret.NewName(dir), secret.NewName)
	for _, row := range []string{"patient-1.fastq 17 170", "patient-2.fastq 18 180", "patient-3.fastq 19 190"} {
		if !strings.Contains(public, row) {
			t.Fatalf("the public report has no row %q:\n%s", row, public)
		}
	}
	issued := 0
	got := reported(secret.RestrictedName(dir, "study-1"), func(base string) secret.Name {
		issued++
		return secret.RestrictedName(base, "declared-"+strconv.Itoa(issued))
	})
	const hidden = "study-1/[REDACTED]"
	want := strings.NewReplacer(dir+string(filepath.Separator), "", "patient-1.fastq", hidden, "patient-2.fastq", hidden, "patient-3.fastq", hidden).Replace(public)
	if got != want {
		t.Errorf("restricted, the report is\n%s\nand public it is\n%s", got, want)
	}
}

func checked(t *testing.T, files map[string][]byte) verifier.Report {
	t.Helper()
	dir := t.TempDir()
	var names []secret.Name
	for _, base := range []string{"a.fastq", "b.fastq", "c.fastq", "ok.fastq"} {
		data, present := files[base]
		if !present {
			continue
		}
		path := filepath.Join(dir, base)
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
		names = append(names, secret.NewName(path))
	}
	report, err := verifier.CheckAll(t.Context(), names, verifier.Options{})
	if err != nil {
		t.Fatal(err)
	}
	return report
}

func failing(id string, severity model.Severity) model.Assertion {
	return model.Assertion{ID: id, Mode: "M1", Severity: severity, Observation: "observed " + id, Cause: "cause of " + id, Action: "action for " + id}
}

func TestVerdictIsTheFirstLineWithSymbolWordAndExitCode(t *testing.T) {
	healthy := checked(t, map[string][]byte{"ok.fastq": fastq(5)})
	broken := checked(t, map[string][]byte{"a.fastq": fastq(5)[:40]})
	cases := []struct {
		name   string
		report verifier.Report
		code   int
		want   string
	}{
		{"verified", healthy, 0, "✓ VERIFIED  1 file passes every check run  exit 0"},
		{"failed", broken, 3, "✗ FAILED  1 of 1 file failed a check  exit 3"},
		{"nothing", verifier.Report{}, 3, "✗ NOTHING CHECKED  no data file was found, so nothing is verified  exit 3"},
		{"quick", verifier.Report{Files: healthy.Files, Quick: true}, 5, "! QUICK  1 file read in part: a quick check is never verified  exit 5"},
	}
	for _, c := range cases {
		out := render(t, c.report, options(c.code))
		if first := strings.SplitN(out, "\n", 2)[0]; first != c.want {
			t.Errorf("%s: first line %q, want %q", c.name, first, c.want)
		}
	}
}

func TestPermissiveNeverHidesTheFailure(t *testing.T) {
	broken := checked(t, map[string][]byte{"a.fastq": fastq(5)[:40]})
	o := options(0)
	o.Permissive = true
	first := strings.SplitN(render(t, broken, o), "\n", 2)[0]
	if !strings.HasPrefix(first, "✗ FAILED") || !strings.HasSuffix(first, "exit 0 (--permissive)") {
		t.Errorf("%q", first)
	}
}

func TestAProblemIsStatedOnceHoweverManyFilesShareIt(t *testing.T) {
	broken := checked(t, map[string][]byte{"a.fastq": fastq(5)[:40], "b.fastq": fastq(5)[:40], "c.fastq": fastq(5)[:40]})
	out := render(t, broken, options(3))
	for _, once := range []string{"structure_invalid · blocking", "Likely", "Do  "} {
		if got := strings.Count(out, once); got != 1 {
			t.Errorf("%q appears %d times, want once:\n%s", once, got, out)
		}
	}
	if !strings.Contains(out, "in a.fastq, b.fastq, c.fastq") {
		t.Errorf("the files that share the problem are not named:\n%s", out)
	}
}

func TestQuietPrintsOnlyTheVerdict(t *testing.T) {
	broken := checked(t, map[string][]byte{"a.fastq": fastq(5)[:40]})
	o := options(3)
	o.Quiet = true
	out := render(t, broken, o)
	if strings.Count(out, "\n") != 1 || !strings.HasPrefix(out, "✗ FAILED") {
		t.Errorf("%q", out)
	}
}

func TestColligosOwnOutputsAreHiddenUnlessVerbose(t *testing.T) {
	report := checked(t, map[string][]byte{"ok.fastq": fastq(5)})
	report.Skipped = []string{"dir/notes.txt", "dir/ok.fastq.colligo-cert.json", "dir/colligo.sha256", "dir/colligo.b3"}
	plain := render(t, report, options(0))
	for _, own := range []string{"colligo-cert", "colligo.sha256", "colligo.b3"} {
		if strings.Contains(plain, own) {
			t.Errorf("default output names %s:\n%s", own, plain)
		}
	}
	if !strings.Contains(plain, "1 other file skipped") {
		t.Errorf("the one real skipped file must still be counted:\n%s", plain)
	}
	o := options(0)
	o.Verbose = true
	verbose := render(t, report, o)
	for _, want := range []string{"dir/notes.txt", "dir/ok.fastq.colligo-cert.json", "dir/colligo.sha256", "dir/colligo.b3", "✓ html_body"} {
		if !strings.Contains(verbose, want) {
			t.Errorf("verbose output lacks %q:\n%s", want, verbose)
		}
	}
}

func TestProseWrapsToTheWidthAndTablesDoNot(t *testing.T) {
	broken := checked(t, map[string][]byte{"a.fastq": fastq(5)[:40]})
	o := options(3)
	o.Width = 60
	out := render(t, broken, o)
	for _, line := range strings.Split(out, "\n") {
		if n := len([]rune(line)); n > 60 {
			t.Errorf("%d columns: %q", n, line)
		}
	}
	if !strings.Contains(out, "Likely") {
		t.Fatalf("no issue in the report:\n%s", out)
	}
}

func TestEveryFailedIdGetsItsExplainCommandOnce(t *testing.T) {
	broken := checked(t, map[string][]byte{"a.fastq": fastq(5)[:40], "b.fastq": fastq(5)[:40]})
	out := render(t, broken, options(3))
	if got := strings.Count(out, "colligo explain structure_invalid"); got != 1 {
		t.Errorf("explain line appears %d times:\n%s", got, out)
	}
	healthy := checked(t, map[string][]byte{"ok.fastq": fastq(5)})
	if out := render(t, healthy, options(0)); strings.Contains(out, "colligo explain") {
		t.Errorf("a clean report must not suggest explain:\n%s", out)
	}
}

func TestColourIsOnlyEscapesAroundTheSameText(t *testing.T) {
	broken := checked(t, map[string][]byte{"a.fastq": fastq(5)[:40]})
	plain := render(t, broken, options(3))
	o := options(3)
	o.Theme = theme.Color()
	colour := render(t, broken, o)
	if !strings.Contains(colour, "\x1b[") {
		t.Fatal("the colour theme wrote no colour")
	}
	if got := regexp.MustCompile(`\x1b\[[0-9;]*m`).ReplaceAllString(colour, ""); got != plain {
		t.Errorf("colour changes the words, not only their colour:\n--- plain\n%s\n--- colour\n%s", plain, got)
	}
	if strings.Contains(plain, "\x1b") {
		t.Error("the plain theme wrote an escape")
	}
}

func int64p(n int64) *int64 { return &n }

func TestTwoFilesOfTheSameNameAreToldApartByTheirFolders(t *testing.T) {
	var r verifier.Report
	for _, path := range []string{"lane1/reads.fastq", "lane2/reads.fastq", "lane2/other.fastq"} {
		r.Files = append(r.Files, &verifier.FileReport{Name: secret.NewName(path), Status: verifier.StatusInvalid, Assertions: []model.Assertion{failing("problem", model.Blocking)}})
	}
	out := render(t, r, options(verifier.ExitIncomplete))
	if want := "in lane1/reads.fastq, lane2/reads.fastq, other.fastq\n"; !strings.Contains(out, want) {
		t.Errorf("no %q in\n%s", want, out)
	}
}

func studyReport() verifier.Report {
	name := func(s string) secret.Name { return secret.NewName(s) }
	local := name("/data/SRR1_1.fastq.gz")
	return verifier.Report{Source: &verifier.SourceReport{ID: "ena", Accession: "PRJ1", Runs: []*verifier.RunReport{
		{Accession: "SRR1", Layout: "PAIRED", Status: "public", Declared: model.RunCounts{BaseCount: int64p(3454158)},
			Measured: &verifier.RunTotals{Reads: 10, Bases: 3454158},
			Files:    []verifier.RunFile{{Name: name("SRR1_1.fastq.gz"), Local: &local, LinkedBy: verifier.LinkedByName}},
			Assertions: []model.Assertion{
				{ID: diagnoses.CountMismatch, Severity: model.Blocking, Passed: true}}},
		{Accession: "SRR2", Layout: "SINGLE", Status: "public", Declared: model.RunCounts{BaseCount: int64p(3454158)},
			Measured:   &verifier.RunTotals{Reads: 10, Bases: 1747050},
			Assertions: []model.Assertion{failing(diagnoses.CountMismatch, model.Blocking)}},
		{Accession: "SRR3", Layout: "SINGLE", Status: "public"},
	}}}
}

func TestSummaryTableHasOneRowPerRunWithTheDifferenceInPercent(t *testing.T) {
	out := render(t, studyReport(), options(3))
	if !strings.HasPrefix(out, "✗ FAILED  1 of 3 runs of PRJ1 do not match ENA: do not use their files  exit 3\n") {
		t.Errorf("verdict:\n%s", out)
	}
	for _, want := range []string{"SRR1  PAIRED", "1/1", "0/0", "3,454,158", "-49.4%", "✗ fails", "✓ matches", "not declared"} {
		if !strings.Contains(out, want) {
			t.Errorf("summary lacks %q:\n%s", want, out)
		}
	}
}

func TestARunJudgedByItsReadsIsNotSaidToBeJudgedByItsBases(t *testing.T) {
	r := studyReport()
	r.Source.ID = "encode"
	for _, run := range r.Source.Runs {
		run.Declared = model.RunCounts{ReadCount: int64p(10)}
	}
	out := render(t, r, options(3))
	if !strings.Contains(out, "reads against what ENCODE declares: 1 of 2 runs pass") || strings.Contains(out, "bases against") {
		t.Errorf("%s", out)
	}
	if out := render(t, studyReport(), options(3)); !strings.Contains(out, "bases against what ENA declares: 1 of 2 runs pass") {
		t.Errorf("%s", out)
	}
}

func TestOnlyTheRunsThatFailedGetDetails(t *testing.T) {
	out := render(t, studyReport(), options(3))
	if strings.Count(out, "Run SRR2") != 1 || strings.Contains(out, "Run SRR1") || strings.Contains(out, "Run SRR3") {
		t.Errorf("details must follow only the failed run:\n%s", out)
	}
	if !strings.Contains(out, "3,454,158 declared by ENA, 1,747,050 observed (-49.4%)") {
		t.Errorf("the numbers of the failed run are missing:\n%s", out)
	}
}

func TestFailedRunsComeBeforeRunsWithANote(t *testing.T) {
	r := studyReport()
	r.Source.Runs[0].Assertions = []model.Assertion{failing(diagnoses.LayoutMismatch, model.Advisory)}
	out := render(t, r, options(3))
	if strings.Index(out, "Run SRR2") > strings.Index(out, "Run SRR1") || !strings.Contains(out, "Run SRR1") {
		t.Errorf("failures must come first:\n%s", out)
	}
}

func TestWithoutASourceEnaNamesGetTheSuggestionAndOtherNamesDoNot(t *testing.T) {
	file := func(base string) *verifier.FileReport {
		return &verifier.FileReport{Name: secret.NewName("/data/" + base), Status: verifier.StatusVerified, Assertions: []model.Assertion{}}
	}
	ena := verifier.Report{Files: []*verifier.FileReport{file("DRR021374_1.fastq.gz"), file("DRR021374_2.fastq.gz")}}
	out := render(t, ena, options(0))
	for _, want := range []string{"Not checked", "comparison with a source: not made", "add --source ena:DRR021374"} {
		if !strings.Contains(out, want) {
			t.Errorf("lacks %q:\n%s", want, out)
		}
	}
	other := verifier.Report{Files: []*verifier.FileReport{file("sample_R1.fastq.gz")}}
	if out := render(t, other, options(0)); strings.Contains(out, "--source") || !strings.Contains(out, "comparison with a source: not made") {
		t.Errorf("a name that is not an accession must not get a suggestion:\n%s", out)
	}
	several := verifier.Report{Files: []*verifier.FileReport{file("ERR1_1.fastq"), file("SRR2_1.fastq")}}
	if out := render(t, several, options(0)); !strings.Contains(out, "look like 2 ENA runs (ERR1, SRR2)") {
		t.Errorf("several runs:\n%s", out)
	}
	withSource := studyReport()
	if out := render(t, withSource, options(3)); strings.Contains(out, "comparison with a source: not made") {
		t.Errorf("a report that has a source must not say it was not compared:\n%s", out)
	}
}

func TestWithoutASourceNamesOfEncodeFilesAreToldWhatToAskFor(t *testing.T) {
	file := func(base string) *verifier.FileReport {
		return &verifier.FileReport{Name: secret.NewName("/data/" + base), Status: verifier.StatusVerified, Assertions: []model.Assertion{}}
	}
	for _, names := range [][]string{{"ENCFF001RED.fastq.gz"}, {"ENCFF001RED_1.fastq.gz", "ENCFF001RED_2.fastq.gz"}, {"ENCFF001RED.fastq.gz", "SRR2_1.fastq"}} {
		var r verifier.Report
		for _, name := range names {
			r.Files = append(r.Files, file(name))
		}
		out := render(t, r, options(0))
		ofTheENA := strings.Contains(out, "add --source ena:SRR2 to compare")
		if !strings.Contains(out, "the names look like files of ENCODE: add --source encode:<experiment>") || ofTheENA != slices.Contains(names, "SRR2_1.fastq") {
			t.Errorf("%q:\n%s", names, out)
		}
	}
	if out := render(t, verifier.Report{Files: []*verifier.FileReport{file("ENCFFabc.fastq.gz")}}, options(0)); strings.Contains(out, "ENCODE") {
		t.Errorf("a name that is not of a file of ENCODE got the suggestion:\n%s", out)
	}
}

func TestAFileUnderTheNameOfTheSourceIsNotAnExtractedOne(t *testing.T) {
	report := func(local string) verifier.Report {
		name := secret.NewName("/data/" + local)
		file := &verifier.FileReport{Name: name, Status: verifier.StatusVerified, Assertions: []model.Assertion{}}
		return verifier.Report{Files: []*verifier.FileReport{file}, Source: &verifier.SourceReport{ID: "encode", Accession: "ENCSR000AEM", Runs: []*verifier.RunReport{{
			Accession: "ENCFF001RED", Layout: "PAIRED", Status: "public",
			Files: []verifier.RunFile{{Name: secret.NewName("ENCFF001RED_2.fastq.gz"), SourceName: secret.NewName("ENCFF001RDZ.fastq.gz"), Local: &name, LinkedBy: verifier.LinkedByName}},
		}}}}
	}
	for local, extracted := range map[string]bool{"ENCFF001RED_2.fastq.gz": false, "ENCFF001RDZ.fastq.gz": false, "ENCFF001RED_2.fastq": true, "ENCFF001RDZ.fastq": true} {
		if out := render(t, report(local), options(0)); strings.Contains(out, "1 extracted file") != extracted {
			t.Errorf("%s:\n%s", local, out)
		}
	}
}

func TestFileLinkedByContentShowsTheNameTheSourceUses(t *testing.T) {
	local := secret.NewName("/data/sample1_R1.fastq.gz")
	file := &verifier.FileReport{Name: local, Status: verifier.StatusVerified, Assertions: []model.Assertion{}}
	r := verifier.Report{Files: []*verifier.FileReport{file}, Source: &verifier.SourceReport{ID: "ena", Accession: "SRR1", Runs: []*verifier.RunReport{{
		Accession: "SRR1", Layout: "SINGLE", Status: "public",
		Files:      []verifier.RunFile{{Name: secret.NewName("SRR1_1.fastq.gz"), Local: &local, LinkedBy: verifier.LinkedByMD5}},
		Assertions: []model.Assertion{failing(diagnoses.CountMismatch, model.Blocking)},
	}}}}
	if out := render(t, r, options(3)); !strings.Contains(out, "sample1_R1.fastq.gz  (for SRR1_1.fastq.gz)") {
		t.Errorf("%s", out)
	}
}

func TestASamplesheetReportSaysSoInItsVerdict(t *testing.T) {
	remote := &verifier.FileReport{Name: secret.NewName("https://host.example/a.fq.gz"), Status: verifier.StatusInvalid,
		Assertions: []model.Assertion{failing(diagnoses.SheetRemotePath, model.Blocking)}}
	out := render(t, verifier.Report{Files: []*verifier.FileReport{remote}, FromSamplesheet: true}, options(3))
	if !strings.Contains(out, "samplesheet: ") {
		t.Errorf("a samplesheet report must say so:\n%s", out)
	}
}

func TestASamplesheetWithASourceNamesTheRunsThatFailedTheirOwnComparison(t *testing.T) {
	study := studyReport()
	study.FromSamplesheet = true
	if out := render(t, study, options(3)); !strings.HasPrefix(out, "✗ FAILED  1 of 3 runs of PRJ1 do not match ENA: do not use their files  exit 3\n") {
		t.Errorf("a run that failed its own comparison must be named, not the samplesheet:\n%s", out)
	}
	single := studyReport()
	single.FromSamplesheet = true
	single.Source.Runs = single.Source.Runs[1:2]
	if out := render(t, single, options(3)); !strings.HasPrefix(out, "✗ FAILED  SRR2 does not match ENA: do not use these files  exit 3\n") {
		t.Errorf("a single run that failed its own comparison must be named, not the samplesheet:\n%s", out)
	}
}

func TestTheInterpretationOfTheAccessionIsShownEvenWhenQuiet(t *testing.T) {
	for from, want := range map[string]string{
		"link":       "Input: accession PRJ1, taken from the link",
		"deduced":    "Input: accession PRJ1, deduced from the file names",
		"normalized": "Input: accession PRJ1, upper-cased from what was typed",
	} {
		r := studyReport()
		r.Source.AccessionFrom = from
		for _, quiet := range []bool{false, true} {
			o := options(0)
			o.Quiet = quiet
			if out := render(t, r, o); !strings.Contains(out, want) {
				t.Errorf("%s (quiet %v): the report lacks %q:\n%s", from, quiet, want, out)
			}
		}
	}
}

func TestAnAccessionTypedAsIsIsNotExplained(t *testing.T) {
	if out := render(t, studyReport(), options(0)); strings.Contains(out, "Input:") {
		t.Errorf("an accession typed as is was explained:\n%s", out)
	}
}

func TestMatesWithoutReadOrderAreAGapAndNotAClaim(t *testing.T) {
	report := checked(t, map[string][]byte{"a.fastq": fastq(3)})
	mate := func(name string) *verifier.FileReport {
		return &verifier.FileReport{Name: secret.NewName("/x/" + name), Status: verifier.StatusVerified, Content: "fastq", Assertions: []model.Assertion{
			{ID: diagnoses.PairCount, Passed: true, Severity: model.Blocking},
			{ID: diagnoses.PairIDs, Passed: true, Severity: model.Blocking},
			{ID: diagnoses.PairOrder, Skipped: true, SkippedBy: verifier.NoReadOrder, Severity: model.Blocking},
			{ID: diagnoses.PairSameReads, Skipped: true, SkippedBy: verifier.NoReadOrder, Severity: model.Blocking},
		}}
	}
	report.Files = []*verifier.FileReport{mate("s_1.fastq"), mate("s_2.fastq")}
	out := render(t, report, options(0))
	if !strings.Contains(out, "the order of the reads in 2 mates: not compared") {
		t.Fatalf("the gap is not reported:\n%s", out)
	}
	if strings.Contains(out, "read names and read order") || !strings.Contains(out, "agree in read count and read names") {
		t.Fatalf("the report claims an order that was never compared:\n%s", out)
	}
	if !strings.Contains(strings.SplitN(out, "\n", 2)[0], "with gaps") {
		t.Fatalf("verdict %q", strings.SplitN(out, "\n", 2)[0])
	}
}

func TestARunDeclaredPairedWithoutAPairIsAGap(t *testing.T) {
	r := studyReport()
	r.Source.Runs = r.Source.Runs[:1]
	r.Source.Runs[0].Assertions = append(r.Source.Runs[0].Assertions,
		model.Assertion{ID: diagnoses.LayoutMismatch, Severity: model.Advisory, Skipped: true, SkippedBy: verifier.NoPair, Declared: "PAIRED", Observed: "no pair"})
	out := render(t, r, options(0))
	if verdict := strings.SplitN(out, "\n", 2)[0]; !strings.HasPrefix(verdict, "! VERIFIED  SRR1 matches ENA") || !strings.Contains(verdict, "with gaps") {
		t.Errorf("verdict %q", verdict)
	}
	if !strings.Contains(out, "of run SRR1: ENA declares it paired, and its files form no confirmed pair") {
		t.Errorf("Not checked does not say why:\n%s", out)
	}
}

func runWithoutFiles(accession string) *verifier.RunReport {
	return &verifier.RunReport{Accession: accession, Layout: "SINGLE", Status: "public", Assertions: []model.Assertion{
		{ID: diagnoses.CountMismatch, Severity: model.Blocking, Skipped: true, SkippedBy: verifier.NoFilesListed},
	}}
}

func TestARunWithoutFilesIsNeverAMatch(t *testing.T) {
	r := studyReport()
	r.Source.Runs = []*verifier.RunReport{r.Source.Runs[0], runWithoutFiles("SRR4"), runWithoutFiles("SRR5")}
	out := render(t, r, options(0))
	verdict := strings.SplitN(out, "\n", 2)[0]
	if verdict != "! VERIFIED  1 of 3 runs of PRJ1 match ENA; 2 list no file, with gaps: see Not checked  exit 0" {
		t.Errorf("verdict %q", verdict)
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "SRR4") || strings.HasPrefix(line, "SRR5") {
			if strings.Contains(line, "✓") || strings.Contains(line, "matches") || !strings.HasSuffix(line, "– no file listed") {
				t.Errorf("a run without files reads as a match: %q", line)
			}
		}
		if strings.HasPrefix(line, "SRR1") && !strings.HasSuffix(line, "✓ matches") {
			t.Errorf("a run with its file lost its match: %q", line)
		}
	}
	if !strings.Contains(out, "3 runs: 1 match, 2 without a file listed") {
		t.Errorf("the footer counts a run without files as a match:\n%s", out)
	}
	if !strings.Contains(out, "of run SRR4: ENA lists no file for the run") {
		t.Errorf("Not checked does not name the run:\n%s", out)
	}
}

func TestTheVerdictCountsOnlyRunsThatListFiles(t *testing.T) {
	r := studyReport()
	for _, c := range []struct {
		runs []*verifier.RunReport
		want string
	}{
		{[]*verifier.RunReport{runWithoutFiles("SRR4")}, "ENA lists no file for SRR4"},
		{[]*verifier.RunReport{runWithoutFiles("SRR4"), runWithoutFiles("SRR5")}, "ENA lists no file for any of the 2 runs of PRJ1"},
		{[]*verifier.RunReport{r.Source.Runs[0], r.Source.Runs[0], runWithoutFiles("SRR4")}, "2 of 3 runs of PRJ1 match ENA; 1 lists no file"},
		{[]*verifier.RunReport{r.Source.Runs[0]}, "SRR1 matches ENA"},
	} {
		r.Source.Runs = c.runs
		verdict := strings.SplitN(render(t, r, options(0)), "\n", 2)[0]
		if !strings.Contains(verdict, "  "+c.want+"  exit") && !strings.Contains(verdict, "  "+c.want+", with") {
			t.Errorf("verdict %q, want %q", verdict, c.want)
		}
	}
}
