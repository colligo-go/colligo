package verifier

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/internal/diagnoses"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
)

const canary = "COLLIGO_CANARY_7f3a9c"

func outline(as []model.Assertion) string {
	var out strings.Builder
	for _, a := range as {
		fmt.Fprintf(&out, " %s:%t:%t:%s:%s:%t", a.ID, a.Passed, a.Skipped, a.SkippedBy, a.Severity, a.Observed == "")
	}
	return out.String()
}

func findings(rep Report) []string {
	out := []string{fmt.Sprintf("exit %d", rep.ExitCode(false)), "source" + outline(rep.Source.Assertions)}
	for i, f := range rep.Files {
		out = append(out, fmt.Sprintf("file %d %s%s", i, f.Status, outline(f.Assertions)))
	}
	for _, r := range rep.Source.Runs {
		out = append(out, "run "+r.Accession+outline(r.Assertions))
		for _, f := range r.Files {
			out = append(out, fmt.Sprintf("run %s file there %t by %s", r.Accession, f.Local != nil, f.LinkedBy))
		}
	}
	return out
}

func TestRestrictedNamesGiveTheFindingsOfPublicOnesAndAreNotShown(t *testing.T) {
	dir := t.TempDir()
	d1, d2 := mates(t)
	lone, copied := gzipped(t, reads(canary+"2", 10, 50)), reads(canary+"2", 10, 50)
	files := []struct {
		folder, base string
		data         []byte
	}{
		{"", canary + "-1_1.fastq.gz", d1},
		{"", "renamed-" + canary + ".fastq.gz", d2},
		{"", canary + "-2.fastq", copied},
		{"", canary + "-3.fastq.gz", lone},
		{"", canary + "-3.fastq", copied},
		{"a", canary + "-4.fastq.gz", lone},
		{"b", canary + "-4.fastq.gz", lone},
		{"", canary + "_R1.fastq.gz", gzipped(t, reads(canary+"7", 12, 50))},
		{"", canary + "_R2.fastq.gz", gzipped(t, reads(canary+"7", 13, 50))},
		{"", canary + "-8_1.fastq", reads(canary+"8", 12, 50)},
		{"", canary + "-8_2.fastq", reads(canary+"9", 12, 50)},
		{"", canary + ".fa", []byte(">" + canary + "\nACGT\n>" + canary + "\nACGT\n")},
		{"", canary + "-9.fa", []byte(">" + canary + "\nACGT\n")},
		{"", "alone-" + canary + "_R1.fastq", copied},
		{"", canary + "-5.fastq.gz.part", lone},
		{"", "SRR8." + canary + ".fastq", copied},
	}
	for _, f := range files {
		writeIn(t, dir, f.folder, f.base, f.data)
	}
	paired := pairedRun(d1, d2)
	paired.Artifacts[0].Name, paired.Artifacts[1].Name = secret.NewName(canary+"-1_1.fastq.gz"), secret.NewName(canary+"-1_2.fastq.gz")
	runs := []model.Sample{paired}
	for _, n := range []string{"2", "3", "4", "6"} {
		runs = append(runs, sample("SRR"+n, "SINGLE", "public", count(10), count(500), canary+"-"+n+".fastq.gz"))
	}
	runs = append(runs, sample("SRR8", "", "suppressed", nil, nil))

	check := func(named func(raw string) secret.Name) Report {
		var names []secret.Name
		for _, f := range files {
			names = append(names, named(filepath.Join(dir, f.folder, f.base)))
		}
		var declared []model.Sample
		for _, s := range runs {
			s.Artifacts = append([]model.Artifact(nil), s.Artifacts...)
			for i, a := range s.Artifacts {
				s.Artifacts[i].Name = named(a.Name.String())
			}
			declared = append(declared, s)
		}
		return against(t, Declaration{Samples: declared}, names...)
	}
	public := check(secret.NewName)
	issued := 0
	restricted := check(func(raw string) secret.Name {
		issued++
		return secret.RestrictedName(raw, fmt.Sprintf("file-%d", issued))
	})

	want, got := findings(public), findings(restricted)
	if !reflect.DeepEqual(got, want) {
		t.Errorf("restricted names give\n%s\nand public ones\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	all := strings.Join(want, "\n")
	for _, reached := range []string{diagnoses.PairMissing, diagnoses.PairCount + ":false", diagnoses.PairIDs + ":false", diagnoses.SequenceNameRepeated + ":false", diagnoses.InputPartial, diagnoses.SourceFileUnlisted, diagnoses.SourceFileAmbiguous, diagnoses.SourceFileMissing, diagnoses.SourceRunFailed, "by " + LinkedByMD5} {
		if !strings.Contains(all, reached) {
			t.Errorf("the files here never lead to %q", reached)
		}
	}
	doc, err := json.Marshal(restricted)
	if err != nil || strings.Contains(string(doc), canary) {
		t.Errorf("the report of restricted files shows a name (%v): %s", err, doc)
	}
}
