package encode_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
	"github.com/colligo-go/colligo/source"
	"github.com/colligo-go/colligo/source/encode"
	"github.com/colligo-go/colligo/sourcetest"
	"github.com/colligo-go/colligo/transport"
)

func fixture(t testing.TB, experiment string) []byte {
	t.Helper()
	body, err := os.ReadFile(filepath.Join("testdata", experiment+".json"))
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func answering(body []byte) *sourcetest.Recorder {
	return &sourcetest.Recorder{Body: body, ContentType: "application/json"}
}

func fetch(body []byte, experiment string) (source.Fetched, error) {
	return encode.New(encode.WithTransport(answering(body))).Fetch(context.Background(), experiment)
}

type change func(row map[string]any)

func edited(t *testing.T, experiment string, changes map[string]change) []byte {
	t.Helper()
	var answer map[string]any
	if err := json.Unmarshal(fixture(t, experiment), &answer); err != nil {
		t.Fatal(err)
	}
	var kept []any
	for _, r := range answer["@graph"].([]any) {
		row := r.(map[string]any)
		if edit, found := changes[row["accession"].(string)]; found {
			delete(changes, row["accession"].(string))
			if edit == nil {
				continue
			}
			edit(row)
		}
		kept = append(kept, row)
	}
	if len(changes) > 0 {
		t.Fatalf("%s does not list %v", experiment, changes)
	}
	answer["@graph"], answer["total"] = kept, len(kept)
	body, err := json.Marshal(answer)
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func set(field string, value any) change {
	return func(row map[string]any) { row[field] = value }
}

func without(field string) change {
	return func(row map[string]any) { delete(row, field) }
}

func shown(samples []model.Sample) []string {
	var out []string
	for _, s := range samples {
		reads := "reads not declared"
		if s.Declared.ReadCount != nil {
			reads = fmt.Sprintf("%d reads", *s.Declared.ReadCount)
		}
		if s.ReplacedBy != "" {
			reads += ", replaced by " + s.ReplacedBy
		}
		line := fmt.Sprintf("%s %s, %s:", s.Accession, s.SourceStatus, reads)
		for _, a := range s.Artifacts {
			line += " " + a.Name.String()
			if a.Name != a.URL.Base() {
				line += "=" + strings.TrimSuffix(a.URL.Base().String(), ".fastq.gz")
			}
			if a.SourceStatus != "public" && a.SourceStatus != s.SourceStatus {
				line += " (" + a.SourceStatus + ")"
			}
		}
		out = append(out, line)
	}
	return out
}

func issuesOf(fetched source.Fetched) []string {
	var out []string
	for _, i := range fetched.Issues {
		out = append(out, fmt.Sprintf("%s %s %s", i.Severity, i.Code, i.Subject))
	}
	return out
}

func equal(t *testing.T, what string, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("%s:\n got %s\nwant %s", what, strings.Join(got, "\n     "), strings.Join(want, "\n     "))
	}
}

func TestFetchReadsTheRecordedExperiments(t *testing.T) {
	for _, tc := range []struct {
		experiment, about string
		runs, setAside    []string
		issues            []string
	}{
		{
			experiment: "ENCSR000AEM", about: "two pairs, the second read listed first",
			runs: []string{
				"ENCFF001RED public, 184344734 reads: ENCFF001RED_1.fastq.gz=ENCFF001RED ENCFF001RED_2.fastq.gz=ENCFF001RDZ",
				"ENCFF001REG public, 226655470 reads: ENCFF001REG_1.fastq.gz=ENCFF001REG ENCFF001REG_2.fastq.gz=ENCFF001REF",
			},
		},
		{
			experiment: "ENCSR957EIW", about: "a single-cell unit",
			runs: []string{
				"ENCFF436VJX public, 627578 reads: ENCFF436VJX.fastq.gz",
				"ENCFF531JZY public, 631076 reads: ENCFF531JZY.fastq.gz",
			},
		},
		{
			experiment: "ENCSR472SEY", about: "archived files with their replacements, and revoked ones",
			runs: []string{
				"ENCFF322FUB public, 54219138 reads: ENCFF322FUB_1.fastq.gz=ENCFF322FUB ENCFF322FUB_2.fastq.gz=ENCFF397ZIL",
				"ENCFF634WPJ public, 78828416 reads: ENCFF634WPJ_1.fastq.gz=ENCFF634WPJ ENCFF634WPJ_2.fastq.gz=ENCFF630JHE",
			},
			setAside: []string{
				"ENCFF081KZT revoked, reads not declared:",
				"ENCFF124UBA revoked, 0 reads: ENCFF124UBA_1.fastq.gz=ENCFF124UBA ENCFF124UBA_2.fastq.gz=ENCFF623YER",
				"ENCFF200NOB revoked, reads not declared:",
				"ENCFF458GBI revoked, 0 reads: ENCFF458GBI_1.fastq.gz=ENCFF458GBI ENCFF458GBI_2.fastq.gz=ENCFF734AXA",
				"ENCFF633NPF revoked, 0 reads: ENCFF633NPF_1.fastq.gz=ENCFF633NPF ENCFF633NPF_2.fastq.gz=ENCFF260LYX",
				"ENCFF765LQM public, 78828416 reads, replaced by ENCFF634WPJ: ENCFF765LQM_1.fastq.gz=ENCFF765LQM (archived, superseded by ENCFF634WPJ) ENCFF765LQM_2.fastq.gz=ENCFF414HZK (archived, superseded by ENCFF630JHE)",
				"ENCFF904UMM public, 54219138 reads, replaced by ENCFF322FUB: ENCFF904UMM_1.fastq.gz=ENCFF904UMM (archived, superseded by ENCFF322FUB) ENCFF904UMM_2.fastq.gz=ENCFF564DOM (archived, superseded by ENCFF397ZIL)",
				"ENCFF991QBW revoked, 0 reads: ENCFF991QBW.fastq.gz",
			},
		},
		{
			experiment: "ENCSR872ZHM", about: "pairs with an archived second read",
			runs: []string{
				"ENCFF144RFX public, 90769868 reads: ENCFF144RFX_1.fastq.gz=ENCFF144RFX ENCFF144RFX_2.fastq.gz=ENCFF465MKE (archived)",
				"ENCFF657KNO public, 78353188 reads: ENCFF657KNO_1.fastq.gz=ENCFF657KNO ENCFF657KNO_2.fastq.gz=ENCFF478TYW (archived)",
			},
		},
		{
			experiment: "ENCSR000AIZ", about: "a revoked second read that only it calls a pair",
			runs: []string{
				"ENCFF002EXG public, 40480723 reads: ENCFF002EXG.fastq.gz",
				"ENCFF002EXI public, 7585676 reads: ENCFF002EXI.fastq.gz",
				"ENCFF002EXJ public, 1607806 reads: ENCFF002EXJ.fastq.gz",
				"ENCFF002EXL public, 10693805 reads: ENCFF002EXL.fastq.gz",
				"ENCFF002EXM public, 1640232 reads: ENCFF002EXM.fastq.gz",
				"ENCFF002EXN public, 37518333 reads: ENCFF002EXN.fastq.gz",
				"ENCFF002EXO public, 10604959 reads: ENCFF002EXO.fastq.gz",
				"ENCFF002EXP public, 7483903 reads: ENCFF002EXP.fastq.gz",
				"ENCFF002EXQ public, 4726695 reads: ENCFF002EXQ.fastq.gz",
				"ENCFF002EXR public, 4580009 reads: ENCFF002EXR.fastq.gz",
			},
			setAside: []string{
				"ENCFF002EXH revoked, 40480723 reads: ENCFF002EXH.fastq.gz",
				"ENCFF002EXK revoked, 37518333 reads: ENCFF002EXK.fastq.gz",
			},
		},
		{
			experiment: "ENCSR658QEA", about: "a functional characterization experiment with index reads, and archived runs beside",
			runs: []string{
				"ENCFF784CEZ public, 608130052 reads: ENCFF784CEZ_1.fastq.gz=ENCFF784CEZ ENCFF784CEZ_2.fastq.gz=ENCFF755CKX ENCFF122FQE.fastq.gz ENCFF525CQL.fastq.gz",
			},
			setAside: []string{
				"ENCFF633SFP public, 40330491 reads: ENCFF633SFP_1.fastq.gz=ENCFF633SFP (archived) ENCFF633SFP_2.fastq.gz=ENCFF901VHM (archived) ENCFF087MAT.fastq.gz (archived)",
			},
		},
		{
			experiment: "ENCSR332LFL", about: "nothing but archived files",
			runs: []string{
				"ENCFF653TSZ public, 22272479 reads: ENCFF653TSZ.fastq.gz (archived)",
				"ENCFF994ULB public, 19433964 reads: ENCFF994ULB.fastq.gz (archived)",
			},
		},
		{
			experiment: "ENCSR634LOX", about: "files that the portal does not have to give",
			runs: []string{
				"ENCFF046LAV public, 530829836 reads:",
				"ENCFF878LYW public, reads not declared:",
			},
			issues: []string{
				"advisory no_file ENCFF046LAV",
				"advisory no_file ENCFF878LYW",
				"advisory empty_field ENCFF878LYW",
			},
		},
		{
			experiment: "ENCSR805DID", about: "filtered reads, made from the others",
			runs: []string{
				"ENCFF151EBT public, 240548283 reads: ENCFF151EBT_1.fastq.gz=ENCFF151EBT ENCFF151EBT_2.fastq.gz=ENCFF194WSA ENCFF936QVP.fastq.gz",
				"ENCFF563ADL public, 241451685 reads: ENCFF563ADL_1.fastq.gz=ENCFF563ADL ENCFF563ADL_2.fastq.gz=ENCFF456MTV ENCFF982QAC.fastq.gz",
			},
			setAside: []string{
				"ENCFF539YLL filtered reads, 313224338 reads: ENCFF539YLL_1.fastq.gz=ENCFF539YLL ENCFF539YLL_2.fastq.gz=ENCFF202XSZ",
			},
		},
		{
			experiment: "ENCSR000EXI", about: "reads that the sequencer rejected",
			runs: []string{
				"ENCFF000VIV public, 32180108 reads: ENCFF000VIV.fastq.gz",
				"ENCFF000VIX public, 21440042 reads: ENCFF000VIX.fastq.gz",
			},
			setAside: []string{
				"ENCFF000VIW rejected reads, 6900886 reads: ENCFF000VIW.fastq.gz",
				"ENCFF000VIY rejected reads, 2321832 reads: ENCFF000VIY.fastq.gz",
			},
		},
	} {
		t.Run(tc.experiment, func(t *testing.T) {
			fetched, err := fetch(fixture(t, tc.experiment), tc.experiment)
			if err != nil {
				t.Fatal(err)
			}
			equal(t, "runs of "+tc.about, shown(fetched.Samples), tc.runs)
			equal(t, "set aside", shown(fetched.SetAside), tc.setAside)
			equal(t, "issues", issuesOf(fetched), tc.issues)
			if fetched.Experiment != (model.Experiment{ID: tc.experiment, Source: "encode"}) {
				t.Errorf("experiment %+v", fetched.Experiment)
			}
			for _, s := range append(fetched.Samples, fetched.SetAside...) {
				if s.ID != s.Accession || s.ExperimentID != tc.experiment || s.Declared.BaseCount != nil {
					t.Errorf("%s: id %q, experiment %q, bases %v", s.Accession, s.ID, s.ExperimentID, s.Declared.BaseCount)
				}
			}
		})
	}
}

func TestFetchSaysOfEachFileWhatThePortalSays(t *testing.T) {
	fetched, err := fetch(fixture(t, "ENCSR658QEA"), "ENCSR658QEA")
	if err != nil {
		t.Fatal(err)
	}
	run := fetched.Samples[0]
	var got []string
	for _, a := range run.Artifacts {
		got = append(got, fmt.Sprintf("%s %d %s %s pair %q %s", a.URL, a.Size, a.MD5, a.Format, a.PairID, a.SourceStatus))
	}
	const files = "https://www.encodeproject.org/files/"
	equal(t, "files", got, []string{
		files + `ENCFF784CEZ/@@download/ENCFF784CEZ.fastq.gz 14091691404 ` + md5Of(t, "ENCSR658QEA", "ENCFF784CEZ") + ` fastq pair "ENCFF784CEZ" public`,
		files + `ENCFF755CKX/@@download/ENCFF755CKX.fastq.gz 13990870219 ` + md5Of(t, "ENCSR658QEA", "ENCFF755CKX") + ` fastq pair "ENCFF784CEZ" public`,
		files + `ENCFF122FQE/@@download/ENCFF122FQE.fastq.gz 2468834356 ` + md5Of(t, "ENCSR658QEA", "ENCFF122FQE") + ` fastq pair "" public`,
		files + `ENCFF525CQL/@@download/ENCFF525CQL.fastq.gz 2466737600 ` + md5Of(t, "ENCSR658QEA", "ENCFF525CQL") + ` fastq pair "" public`,
	})
}

func md5Of(t *testing.T, experiment, accession string) string {
	t.Helper()
	var answer struct {
		Graph []struct{ Accession, MD5Sum string } `json:"@graph"`
	}
	if err := json.Unmarshal(fixture(t, experiment), &answer); err != nil {
		t.Fatal(err)
	}
	for _, row := range answer.Graph {
		if row.Accession == accession {
			return row.MD5Sum
		}
	}
	t.Fatalf("%s does not list %s", experiment, accession)
	return ""
}

func TestARunIsOfTheLibraryThatItsAssayMakes(t *testing.T) {
	for title, want := range map[string]string{
		"polyA plus RNA-seq":                 "RNA-Seq of TRANSCRIPTOMIC",
		"shRNA RNA-seq":                      "RNA-Seq of TRANSCRIPTOMIC",
		"long read RNA-seq":                  "RNA-Seq of TRANSCRIPTOMIC",
		"scRNA-seq":                          "RNA-Seq of TRANSCRIPTOMIC SINGLE CELL",
		"perturbation followed by snRNA-seq": "RNA-Seq of TRANSCRIPTOMIC SINGLE CELL",
		"TF ChIP-seq":                        "ChIP-Seq of GENOMIC",
		"Control Mint-ChIP-seq":              "ChIP-Seq of GENOMIC",
		"microRNA-seq":                       "microRNA-seq of ",
		"snATAC-seq":                         "snATAC-seq of ",
		"":                                   " of ",
	} {
		fetched, err := fetch(edited(t, "ENCSR957EIW", map[string]change{"ENCFF436VJX": set("assay_title", title)}), "ENCSR957EIW")
		if err != nil {
			t.Fatal(err)
		}
		if s := fetched.Samples[0]; s.LibraryStrategy+" of "+s.LibrarySource != want {
			t.Errorf("%q is %s of %s, want %s", title, s.LibraryStrategy, s.LibrarySource, want)
		}
	}
}

func TestARunIsNoLongerTakenWhenThePortalRevokesOneOfItsFiles(t *testing.T) {
	const others = "ENCFF001REG public, 226655470 reads: ENCFF001REG_1.fastq.gz=ENCFF001REG ENCFF001REG_2.fastq.gz=ENCFF001REF"
	for _, revoked := range []string{"ENCFF001RED", "ENCFF001RDZ"} {
		for _, word := range []string{"revoked", "deleted"} {
			fetched, err := fetch(edited(t, "ENCSR000AEM", map[string]change{revoked: set("status", word)}), "ENCSR000AEM")
			if err != nil {
				t.Fatal(err)
			}
			equal(t, "runs", shown(fetched.Samples), []string{others})
			if len(fetched.SetAside) != 1 || fetched.SetAside[0].Accession != "ENCFF001RED" || fetched.SetAside[0].SourceStatus != word || len(fetched.SetAside[0].Artifacts) != 2 {
				t.Errorf("%s %s: set aside %q", revoked, word, shown(fetched.SetAside))
			}
			equal(t, "issues", issuesOf(fetched), nil)
		}
	}
}

func TestAnArchivedRunIsReplacedOnlyByTheSameReads(t *testing.T) {
	const old, mate, current, currentMate = "ENCFF765LQM", "ENCFF414HZK", "ENCFF634WPJ", "ENCFF630JHE"
	notPointed := without("superseded_by")
	for _, tc := range []struct {
		name    string
		changes map[string]change
		want    string
	}{
		{"named by both files", nil, current},
		{"named by one file", map[string]change{old: notPointed}, current},
		{"named, with other reads", map[string]change{old: set("read_count", 39414207)}, current},
		{"the same library and count", map[string]change{old: notPointed, mate: notPointed}, current},
		{"another library", map[string]change{
			old:  both(notPointed, set("replicate", map[string]any{"library": map[string]any{"accession": "ENCLB000ZZZ"}})),
			mate: notPointed,
		}, ""},
		{"no library", map[string]change{
			old: both(notPointed, without("replicate")), mate: notPointed, current: without("replicate"),
		}, ""},
		{"another count", map[string]change{
			old: both(notPointed, set("read_count", 39414207)), mate: notPointed,
		}, ""},
		{"no read in any file", map[string]change{
			old: both(notPointed, set("read_count", 0)), mate: both(notPointed, set("read_count", 0)),
			current: set("read_count", 0), currentMate: set("read_count", 0),
		}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fetched, err := fetch(edited(t, "ENCSR472SEY", tc.changes), "ENCSR472SEY")
			if err != nil {
				t.Fatal(err)
			}
			for _, s := range fetched.SetAside {
				if s.Accession == old && (s.ReplacedBy != tc.want || s.SourceStatus != "public") {
					t.Errorf("%s, and replaced by %q, want %q", s.SourceStatus, s.ReplacedBy, tc.want)
				}
			}
			if len(fetched.Samples) != 2 || len(fetched.SetAside) != 8 {
				t.Errorf("runs %q, set aside %q", shown(fetched.Samples), shown(fetched.SetAside))
			}
		})
	}
}

func TestARunWithOneArchivedReadIsTakenBesideTheOthers(t *testing.T) {
	fetched, err := fetch(edited(t, "ENCSR000AEM", map[string]change{"ENCFF001RDZ": set("status", "archived")}), "ENCSR000AEM")
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "runs", shown(fetched.Samples), []string{
		"ENCFF001RED public, 184344734 reads: ENCFF001RED_1.fastq.gz=ENCFF001RED ENCFF001RED_2.fastq.gz=ENCFF001RDZ (archived)",
		"ENCFF001REG public, 226655470 reads: ENCFF001REG_1.fastq.gz=ENCFF001REG ENCFF001REG_2.fastq.gz=ENCFF001REF",
	})
}

func TestAnArchivedRunThatThePortalNoLongerHasSaysThatItIsArchived(t *testing.T) {
	fetched, err := fetch(edited(t, "ENCSR658QEA", map[string]change{"ENCFF901VHM": set("no_file_available", true)}), "ENCSR658QEA")
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "set aside", shown(fetched.SetAside), []string{"ENCFF633SFP archived, 40330491 reads:"})
	equal(t, "issues", issuesOf(fetched), nil)
	fetched, err = fetch(edited(t, "ENCSR472SEY", map[string]change{"ENCFF765LQM": set("no_file_available", true)}), "ENCSR472SEY")
	if err != nil {
		t.Fatal(err)
	}
	if lines := shown(fetched.SetAside); !slices.Contains(lines, "ENCFF765LQM archived, 78828416 reads, replaced by ENCFF634WPJ:") {
		t.Errorf("a run with a replacement and no file: %q", lines)
	}
}

func both(first, second change) change {
	return func(row map[string]any) { first(row); second(row) }
}

func TestAPairWithoutOneOfItsReadsIsRefused(t *testing.T) {
	const others = "ENCFF001REG public, 226655470 reads: ENCFF001REG_1.fastq.gz=ENCFF001REG ENCFF001REG_2.fastq.gz=ENCFF001REF"
	for name, tc := range map[string]struct {
		changes map[string]change
		refused []string
	}{
		"the second read is not listed":      {map[string]change{"ENCFF001RDZ": nil}, []string{"ENCFF001RED"}},
		"the first read is not listed":       {map[string]change{"ENCFF001RED": nil}, []string{"ENCFF001RDZ"}},
		"the second read names another file": {map[string]change{"ENCFF001RDZ": set("paired_with", "/files/ENCFF001REG/")}, []string{"ENCFF001RDZ", "ENCFF001RED"}},
		"both are the first read":            {map[string]change{"ENCFF001RDZ": set("paired_end", "1")}, []string{"ENCFF001RDZ", "ENCFF001RED"}},
		"one names no mate":                  {map[string]change{"ENCFF001RED": without("paired_with")}, []string{"ENCFF001RDZ", "ENCFF001RED"}},
		"one is filtered reads":              {map[string]change{"ENCFF001RDZ": set("output_type", "filtered reads")}, []string{"ENCFF001RED"}},
		"one does not say that it is a pair": {map[string]change{"ENCFF001RED": without("run_type"), "ENCFF001RDZ": nil}, []string{"ENCFF001RED"}},
	} {
		t.Run(name, func(t *testing.T) {
			fetched, err := fetch(edited(t, "ENCSR000AEM", tc.changes), "ENCSR000AEM")
			if err != nil {
				t.Fatal(err)
			}
			equal(t, "runs", shown(fetched.Samples), []string{others})
			var want []string
			for _, accession := range tc.refused {
				want = append(want, "blocking no_mate "+accession)
			}
			equal(t, "issues", issuesOf(fetched), want)
		})
	}
}

func TestARowWithADefectIsRefusedAndTheOthersStay(t *testing.T) {
	const other = "ENCFF531JZY public, 631076 reads: ENCFF531JZY.fastq.gz"
	for name, tc := range map[string]struct {
		edit  change
		issue string
	}{
		"no accession":           {without("accession"), "blocking bad_accession file 2"},
		"an odd accession":       {set("accession", "ENCFF436VJX/.."), "blocking bad_accession file 2"},
		"an accession of a text": {set("accession", 7), "blocking bad_record file 2"},
		"no status":              {without("status"), "blocking empty_field ENCFF436VJX"},
		"no type":                {without("output_type"), "blocking empty_field ENCFF436VJX"},
		"no MD5":                 {without("md5sum"), "blocking bad_md5 ENCFF436VJX"},
		"an MD5 cut short":       {set("md5sum", "e8bc4fe57fb052f904470866c73f904"), "blocking bad_md5 ENCFF436VJX"},
		"no size":                {without("file_size"), "blocking bad_number ENCFF436VJX"},
		"a negative size":        {set("file_size", -1), "blocking bad_number ENCFF436VJX"},
		"a size that is a text":  {set("file_size", "22493837"), "blocking bad_record ENCFF436VJX"},
		"a negative count":       {set("read_count", -5), "blocking bad_number ENCFF436VJX"},
		"no address":             {without("href"), "blocking bad_url ENCFF436VJX"},
		"an address of a folder": {set("href", "/files/ENCFF436VJX/"), "blocking bad_url ENCFF436VJX"},
		"the number of the other": {set("accession", "ENCFF531JZY"),
			"blocking duplicate_file ENCFF531JZY"},
	} {
		t.Run(name, func(t *testing.T) {
			fetched, err := fetch(edited(t, "ENCSR957EIW", map[string]change{"ENCFF436VJX": tc.edit}), "ENCSR957EIW")
			if err != nil {
				t.Fatal(err)
			}
			equal(t, "runs", shown(fetched.Samples), []string{other})
			equal(t, "issues", issuesOf(fetched), []string{tc.issue})
		})
	}
}

func TestADefectIsOfTheRunAndNamesTheFile(t *testing.T) {
	for _, tc := range []struct {
		edit change
		want string
	}{
		{without("href"), "href of ENCFF001RDZ does not lead to a file"},
		{without("md5sum"), "md5sum of ENCFF001RDZ is not 32 hex digits"},
		{without("file_size"), "file_size of ENCFF001RDZ is not a non-negative integer"},
		{set("read_count", -5), "read_count of ENCFF001RDZ is not a non-negative integer"},
	} {
		fetched, err := fetch(edited(t, "ENCSR000AEM", map[string]change{"ENCFF001RDZ": tc.edit}), "ENCSR000AEM")
		if err != nil {
			t.Fatal(err)
		}
		if len(fetched.Issues) != 1 || fetched.Issues[0].Subject != "ENCFF001RED" || fetched.Issues[0].Message != tc.want {
			t.Errorf("want %q of the run ENCFF001RED: %+v", tc.want, fetched.Issues)
		}
	}
}

func TestAnArchivedRunIsReplacedAlsoByOneWithARecordThatCannotBeUsed(t *testing.T) {
	fetched, err := fetch(edited(t, "ENCSR472SEY", map[string]change{"ENCFF634WPJ": without("md5sum")}), "ENCSR472SEY")
	if err != nil {
		t.Fatal(err)
	}
	if len(fetched.Samples) != 1 || len(fetched.Issues) != 1 || fetched.Issues[0].Subject != "ENCFF634WPJ" {
		t.Fatalf("runs %q, issues %+v", shown(fetched.Samples), fetched.Issues)
	}
	for _, s := range fetched.SetAside {
		if s.Accession == "ENCFF765LQM" && s.ReplacedBy != "ENCFF634WPJ" {
			t.Errorf("replaced by %q", s.ReplacedBy)
		}
	}
}

func TestADefectInAFileSetAsideIsNoIssue(t *testing.T) {
	fetched, err := fetch(edited(t, "ENCSR472SEY", map[string]change{
		"ENCFF991QBW": both(without("md5sum"), without("href")),
		"ENCFF081KZT": set("read_count", -1),
	}), "ENCSR472SEY")
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "issues", issuesOf(fetched), nil)
	if len(fetched.Samples) != 2 || len(fetched.SetAside) != 8 {
		t.Fatalf("runs %q, set aside %q", shown(fetched.Samples), shown(fetched.SetAside))
	}
	if last := shown(fetched.SetAside)[7]; last != "ENCFF991QBW revoked, 0 reads:" {
		t.Errorf("a revoked run without an MD5 is %q", last)
	}
}

func TestAnEmptyFieldIsNotDeclaredAndIsNoted(t *testing.T) {
	for _, field := range []string{"read_count", "run_type"} {
		fetched, err := fetch(edited(t, "ENCSR957EIW", map[string]change{"ENCFF436VJX": without(field)}), "ENCSR957EIW")
		if err != nil {
			t.Fatal(err)
		}
		equal(t, "issues without "+field, issuesOf(fetched), []string{"advisory empty_field ENCFF436VJX"})
		if s := fetched.Samples[0]; (s.Declared.ReadCount == nil) != (field == "read_count") || (s.Layout == "") != (field == "run_type") {
			t.Errorf("without %s: reads %v, layout %q", field, s.Declared.ReadCount, s.Layout)
		}
	}
	fetched, err := fetch(edited(t, "ENCSR000AEM", map[string]change{"ENCFF001RDZ": without("read_count")}), "ENCSR000AEM")
	if err != nil {
		t.Fatal(err)
	}
	if s := fetched.Samples[0]; s.Declared.ReadCount != nil || s.Layout != "PAIRED" {
		t.Errorf("one read without a count: %d reads declared for the pair, layout %q", *s.Declared.ReadCount, s.Layout)
	}
}

func TestIndexReadsWithoutTheirReadsAreSetAside(t *testing.T) {
	fetched, err := fetch(edited(t, "ENCSR805DID", map[string]change{"ENCFF151EBT": nil, "ENCFF194WSA": nil}), "ENCSR805DID")
	if err != nil {
		t.Fatal(err)
	}
	if len(fetched.Samples) != 1 || !slices.Contains(shown(fetched.SetAside), "ENCFF936QVP index reads, 80182761 reads: ENCFF936QVP.fastq.gz") {
		t.Errorf("runs %q, set aside %q", shown(fetched.Samples), shown(fetched.SetAside))
	}
}

func TestAnExperimentWithNothingToTakeIsNotFoundAndSaysWhy(t *testing.T) {
	for experiment, want := range map[string][]string{
		"ENCSR176BAH": {"ENCFF408TVU revoked, 126358286 reads: ENCFF408TVU_1.fastq.gz=ENCFF408TVU ENCFF408TVU_2.fastq.gz=ENCFF834WKY"},
		"ENCSR874XXM": {
			"ENCFF498ZHI R2C2 subreads, 10621539 reads: ENCFF498ZHI.fastq.gz",
			"ENCFF605OXP R2C2 subreads, 11314116 reads: ENCFF605OXP.fastq.gz",
			"ENCFF988MFC R2C2 subreads, 9863892 reads: ENCFF988MFC.fastq.gz",
		},
	} {
		fetched, err := fetch(fixture(t, experiment), experiment)
		var absent *model.NotFoundError
		if !errors.As(err, &absent) || absent.Accession != experiment || absent.Source != "encode" {
			t.Errorf("%s: %v", experiment, err)
		}
		equal(t, "set aside", shown(fetched.SetAside), want)
		if len(fetched.Samples) != 0 || len(fetched.Raw) != 1 {
			t.Errorf("%s: %d runs and %d answers", experiment, len(fetched.Samples), len(fetched.Raw))
		}
	}
}

func kindOf(t *testing.T, err error) model.SourceErrorKind {
	t.Helper()
	var refused *model.SourceError
	if !errors.As(err, &refused) || refused.Source != "encode" {
		t.Fatalf("err = %v, want a *model.SourceError of encode", err)
	}
	return refused.Kind
}

func TestAnAnswerThatCannotBeTrustedIsRefused(t *testing.T) {
	short := edited(t, "ENCSR957EIW", nil)
	for name, tc := range map[string]struct {
		body []byte
		want model.SourceErrorKind
	}{
		"empty":                 {nil, model.SourceNotTabular},
		"a text":                {[]byte("Service Unavailable"), model.SourceNotTabular},
		"JSON of another kind":  {[]byte(`{"status": "error", "description": "Forbidden"}`), model.SourceNotTabular},
		"cut in the middle":     {short[:len(short)/2], model.SourceNotTabular},
		"fewer files than said": {bytes.Replace(short, []byte(`"total":2`), []byte(`"total":3`), 1), model.SourceNotTabular},
		"every file refused": {edited(t, "ENCSR957EIW", map[string]change{
			"ENCFF436VJX": without("md5sum"), "ENCFF531JZY": without("md5sum")}), model.SourceNoUsableRuns},
	} {
		fetched, err := fetch(tc.body, "ENCSR957EIW")
		if got := kindOf(t, err); got != tc.want {
			t.Errorf("%s: %s, want %s", name, got, tc.want)
		}
		if len(fetched.Samples) != 0 || len(fetched.Raw) != 1 {
			t.Errorf("%s: %d runs, %d answers kept", name, len(fetched.Samples), len(fetched.Raw))
		}
	}
}

func TestOnlyTheNumberOfAnExperimentIsAsked(t *testing.T) {
	for _, accession := range []string{"", "ENCSR", "encsr000aem", "ENCSR000AEM/", "ENCSR0000AEM", "ENCFF001RED", "SRR1552444", "ENCSR000AEM&type=User"} {
		r := answering(nil)
		_, err := encode.New(encode.WithTransport(r)).Fetch(context.Background(), accession)
		if got := kindOf(t, err); got != model.SourceInvalidAccession || r.Requests() != 0 {
			t.Errorf("%q: %s after %d requests", accession, got, r.Requests())
		}
	}
	_, err := encode.New(encode.WithTransport(answering(nil))).Fetch(context.Background(), "ENCFF001RED")
	if !strings.Contains(err.Error(), "is the one of a file") || strings.Contains(err.Error(), "ENCFF001RED") {
		t.Errorf("the number of a file: %v", err)
	}
	if _, err := encode.New().Fetch(context.Background(), "ENCSR000AEM"); kindOf(t, err) != model.SourceNoTransport {
		t.Errorf("without a transport: %v", err)
	}
}

func TestTheAnswerIsKeptWithWhereAndWhenItCame(t *testing.T) {
	at := time.Date(2026, 12, 25, 12, 0, 0, 0, time.FixedZone("BRT", -3*3600))
	body := fixture(t, "ENCSR957EIW")
	fetched, err := encode.New(encode.WithTransport(answering(body)), encode.WithClock(func() time.Time { return at })).Fetch(context.Background(), "ENCSR957EIW")
	if err != nil {
		t.Fatal(err)
	}
	raw := fetched.Raw[0]
	if !bytes.Equal(raw.Body, body) || raw.Source != "encode" || raw.StatusCode != 200 || raw.ContentType != "application/json" ||
		raw.FetchedAt != at.UTC() || raw.URL.String() != "https://www.encodeproject.org/search/" {
		t.Errorf("kept %+v", raw)
	}
}

func TestTheAdapterDeclaresThePortalAndItsTwoBuckets(t *testing.T) {
	equal(t, "hosts", encode.New().Hosts(), []string{
		"encodeproject.org", "www.encodeproject.org", "encode-public.s3.amazonaws.com", "encode-private.s3.amazonaws.com",
	})
}

func TestTheFilesComeFromTheBaseAddress(t *testing.T) {
	base, err := secret.NewEndpoint("https://mirror.example/encode/")
	if err != nil {
		t.Fatal(err)
	}
	mirror := encode.New(encode.WithTransport(answering(fixture(t, "ENCSR957EIW"))), encode.WithBaseURL(base))
	fetched, err := mirror.Fetch(context.Background(), "ENCSR957EIW")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(mirror.Hosts(), "mirror.example") || fetched.Raw[0].URL.String() != "https://mirror.example/encode/search/" ||
		fetched.Samples[0].Artifacts[0].URL.String() != "https://mirror.example/encode/files/ENCFF436VJX/@@download/ENCFF436VJX.fastq.gz" {
		t.Errorf("hosts %q, asked %s, file %s", mirror.Hosts(), fetched.Raw[0].URL, fetched.Samples[0].Artifacts[0].URL)
	}
}

func TestResolveGivesTheFilesOfARunThatAStudyHolds(t *testing.T) {
	adapter := encode.New(encode.WithTransport(answering(fixture(t, "ENCSR472SEY"))))
	for run, want := range map[string]int{"ENCFF634WPJ": 2, "ENCFF765LQM": 2, "ENCFF991QBW": 1} {
		files, err := adapter.Resolve(context.Background(), model.Sample{Accession: run, ExperimentID: "ENCSR472SEY"})
		if err != nil || len(files) != want {
			t.Errorf("%s: %d files, %v", run, len(files), err)
		}
	}
	var absent *model.NotFoundError
	if _, err := adapter.Resolve(context.Background(), model.Sample{Accession: "ENCFF001RED", ExperimentID: "ENCSR472SEY"}); !errors.As(err, &absent) || absent.Accession != "ENCFF001RED" {
		t.Errorf("a run of another experiment: %v", err)
	}
	revoked := encode.New(encode.WithTransport(answering(fixture(t, "ENCSR176BAH"))))
	if files, err := revoked.Resolve(context.Background(), model.Sample{Accession: "ENCFF408TVU", ExperimentID: "ENCSR176BAH"}); err != nil || len(files) != 2 {
		t.Errorf("a run of an experiment with nothing to take: %d files, %v", len(files), err)
	}
	unreachable := encode.New(encode.WithTransport(&sourcetest.Recorder{Err: errors.New("connection refused")}))
	var failure *model.SourceError
	if _, err := unreachable.Resolve(context.Background(), model.Sample{Accession: "ENCFF634WPJ", ExperimentID: "ENCSR472SEY"}); !errors.As(err, &failure) || failure.Kind != model.SourceUnavailable {
		t.Errorf("a portal out of reach: %v, want the failure of the source and not a run that is not there", err)
	}
}

func TestTheAdapterPassesTheConformanceSuite(t *testing.T) {
	sourcetest.Run(t, sourcetest.Case{
		New:         func(net transport.Transport) source.Source { return encode.New(encode.WithTransport(net)) },
		Found:       "ENCSR472SEY",
		FoundBody:   fixture(t, "ENCSR472SEY"),
		NotFound:    "ENCSR999ZZZ",
		ContentType: "application/json",
	})
}

func TestAnExperimentThatThePortalDoesNotListIsNotFound(t *testing.T) {
	r := &sourcetest.Recorder{Err: &transport.NotFoundError{Status: http.StatusNotFound}}
	_, err := encode.New(encode.WithTransport(r)).Fetch(context.Background(), "ENCSR999ZZZ")
	var absent *model.NotFoundError
	if !errors.As(err, &absent) || absent.Accession != "ENCSR999ZZZ" || absent.Source != "encode" {
		t.Errorf("err = %v", err)
	}
}

func FuzzSearch(f *testing.F) {
	for _, record := range []string{
		`"status":"released","output_type":"reads","run_type":"single-ended","read_count":4`,
		`"status":"released","output_type":"reads","run_type":"paired-ended","paired_end":"1","paired_with":"/files/ENCFF000BBB/"`,
		`"status":"archived","output_type":"reads","superseded_by":["/files/ENCFF000BBB/"]`,
		`"status":"released","output_type":"index reads","index_of":["/files/ENCFF000BBB/"]`,
		`"status":"revoked","output_type":"reads","no_file_available":true`,
	} {
		f.Add([]byte(`{"total":2,"@graph":[{"accession":"ENCFF000AAA","href":"/f/a","file_size":1,"md5sum":"78a0b2a9bb0c63cfdaff82023a49040a",` + record + `},` +
			`{"accession":"ENCFF000BBB","href":"/f/b","file_size":1,"md5sum":"b2a9bb0c63cfdaff82023a49040a78a0","status":"released","output_type":"reads","paired_end":"2","paired_with":"/files/ENCFF000AAA/","read_count":4}]}`))
	}
	f.Fuzz(func(t *testing.T, body []byte) {
		fetched, err := fetch(body, "ENCSR472SEY")
		if err == nil && len(fetched.Samples) == 0 {
			t.Fatal("no run and no error")
		}
		taken := map[string]bool{}
		for _, s := range append(fetched.Samples, fetched.SetAside...) {
			if taken[s.Accession] || s.SourceStatus == "" {
				t.Fatalf("the run %q is given twice or has no status: %q", s.Accession, s.SourceStatus)
			}
			taken[s.Accession] = true
			for _, a := range s.Artifacts {
				if a.Name != a.Name.Base() || !strings.HasPrefix(a.URL.String(), "https://www.encodeproject.org/") {
					t.Fatalf("the file %q at %q", a.Name, a.URL)
				}
			}
		}
	})
}
