package verifier

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/internal/diagnoses"
	"github.com/colligo-go/colligo/secret"
)

func fastqWithHeaders(headers ...string) []byte {
	var b bytes.Buffer
	for _, h := range headers {
		fmt.Fprintf(&b, "@%s\nACGTACGT\n+\nFFFFFFFF\n", h)
	}
	return b.Bytes()
}

func numbered(n int, suffix string) []string {
	headers := make([]string, n)
	for i := range headers {
		headers[i] = fmt.Sprintf("read%d%s", i+1, suffix)
	}
	return headers
}

func pairAssertions(rep *FileReport) []string {
	var ids []string
	for _, a := range rep.Assertions {
		if slices.Contains(pairIDs, a.ID) {
			ids = append(ids, a.ID)
		}
	}
	return ids
}

func writeIn(t *testing.T, dir, sub, base string, data []byte) secret.Name {
	t.Helper()
	d := filepath.Join(dir, sub)
	if err := os.MkdirAll(d, 0o755); err != nil {
		t.Fatal(err)
	}
	return write(t, d, base, data)
}

func TestMatesInDifferentDirectoriesAreNotPaired(t *testing.T) {
	dir := t.TempDir()
	r1 := writeIn(t, dir, "a", "s_R1.fastq", fastqWithHeaders(numbered(10, "")...))
	r2 := writeIn(t, dir, "b", "s_R2.fastq", fastqWithHeaders(numbered(7, "")...))
	rep := run(t, Options{}, r1, r2)
	for _, f := range rep.Files {
		if got := pairAssertions(f); len(got) != 0 {
			t.Fatalf("%s: pair assertions %v for files in different directories", f.Name, got)
		}
		if f.Status != StatusVerified {
			t.Fatalf("%s: %s", f.Name, f.Status)
		}
	}
}

func TestMateWithTwoCopiesMakesNoPairClaim(t *testing.T) {
	dir := t.TempDir()
	reads := fastqWithHeaders(numbered(10, "")...)
	cases := map[string][]secret.Name{
		"duplicated R1": {
			write(t, dir, "d_R1.fastq", reads),
			write(t, dir, "d_R1.fastq.gz", gzipped(t, reads)),
			write(t, dir, "d_R2.fastq", fastqWithHeaders(numbered(7, "")...)),
		},
		"duplicated R1 listed last": {
			write(t, dir, "e_R1.fastq", reads),
			write(t, dir, "e_R2.fastq", fastqWithHeaders(numbered(7, "")...)),
			write(t, dir, "e_R1.fastq.gz", gzipped(t, reads)),
		},
		"three copies of R1": {
			write(t, dir, "f_R1.fastq", reads),
			write(t, dir, "f_R1.fastq.gz", gzipped(t, reads)),
			write(t, dir, "f_R1.fq", reads),
			write(t, dir, "f_R2.fastq", fastqWithHeaders(numbered(7, "")...)),
		},
	}
	for name, names := range cases {
		rep := run(t, Options{}, names...)
		for _, f := range rep.Files {
			if got := pairAssertions(f); !reflect.DeepEqual(got, pairIDs) {
				t.Errorf("%s: %s says %v of its pair, want every check skipped", name, f.Name, got)
			}
			for _, a := range f.Assertions {
				if has(pairIDs, a.ID) && (!a.Skipped || a.SkippedBy != MateRepeated || a.Passed) {
					t.Errorf("%s: %s: %+v", name, f.Name, a)
				}
			}
			if f.Status != StatusVerified {
				t.Errorf("%s: %s is %s", name, f.Name, f.Status)
			}
		}
	}
}

func TestDifferentChunkNumbersAreNotPaired(t *testing.T) {
	dir := t.TempDir()
	r1 := write(t, dir, "S1_L001_R1_001.fastq", fastqWithHeaders(numbered(10, "")...))
	r2 := write(t, dir, "S1_L001_R2_002.fastq", fastqWithHeaders(numbered(7, "")...))
	rep := run(t, Options{}, r1, r2)
	for _, f := range rep.Files {
		if got := pairAssertions(f); len(got) != 0 {
			t.Fatalf("%s: pair assertions %v for different chunk numbers", f.Name, got)
		}
	}
}

func TestMatesNamedWithADotBeforeR1AndR2ArePaired(t *testing.T) {
	dir := t.TempDir()
	short := run(t, Options{},
		write(t, dir, "run_00_SA508.R1.fastq", fastqWithHeaders(numbered(10, "")...)),
		write(t, dir, "run_00_SA508.R2.fastq", fastqWithHeaders(numbered(7, "")...)))
	for _, f := range short.Files {
		if !has(failed(f), diagnoses.PairCount) {
			t.Fatalf("%s: a mate that lost reads was not caught: %v", f.Name, failed(f))
		}
	}
	chunked := run(t, Options{},
		write(t, dir, "S1.R1_001.fastq", fastqWithHeaders(numbered(10, "")...)),
		write(t, dir, "S1.R2_001.fastq", asSecondMate(fastqWithHeaders(numbered(10, "")...))))
	for _, f := range chunked.Files {
		if got := pairAssertions(f); len(got) == 0 || len(failed(f)) != 0 {
			t.Fatalf("%s: pair assertions %v, failed %v", f.Name, got, failed(f))
		}
	}
}

func TestTheTwoReadsOfARunOfTheGSAAreComparedAndReplicatesAreNot(t *testing.T) {
	one := fastqWithHeaders(numbered(10, " 1:N:0:ACGT")...)
	whole, cut := asSecondMate(one), asSecondMate(fastqWithHeaders(numbered(7, " 1:N:0:ACGT")...))
	for first, second := range map[string]string{"CRR042720_f1.fastq": "CRR042720_r2.fastq", "CRR1415354_r1.fastq": "CRR1415354_r2.fastq"} {
		dir := t.TempDir()
		for _, f := range run(t, Options{}, write(t, dir, first, one), write(t, dir, second, whole)).Files {
			if len(pairAssertions(f)) != len(pairIDs) || len(failed(f)) != 0 {
				t.Errorf("%s: pair assertions %v, failed %v", f.Name, pairAssertions(f), failed(f))
			}
		}
		for _, short := range [][]byte{cut, bytes.ReplaceAll(cut, []byte(" 2:N"), []byte(" 1:N"))} {
			for _, f := range run(t, Options{}, write(t, dir, first, one), write(t, dir, second, short)).Files {
				if !has(failed(f), diagnoses.PairCount) {
					t.Errorf("%s: a mate that lost reads was not caught: %v", f.Name, failed(f))
				}
			}
		}
		for _, f := range run(t, Options{}, write(t, dir, first, one), write(t, dir, second, one)).Files {
			if !has(failed(f), diagnoses.PairSameReads) {
				t.Errorf("%s: a copy of the other mate was not caught: %v", f.Name, failed(f))
			}
		}
	}
	dir := t.TempDir()
	for _, f := range run(t, Options{}, write(t, dir, "heart_r1.fastq", one), write(t, dir, "heart_r2.fastq", cut)).Files {
		if len(pairAssertions(f)) != 0 || f.Status != StatusVerified {
			t.Errorf("%s: r1 and r2 are also how replicates are numbered: %v", f.Name, pairAssertions(f))
		}
	}
}

func TestMateSuffixStylesInReadIDs(t *testing.T) {
	cases := []struct {
		name       string
		r1, r2     string
		wantFailed []string
	}{
		{"slash against slash", "/1", "/2", nil},
		{"slash against illumina comment", "/1", " 2:N:0:ACGT", nil},
		{"illumina comment against slash", " 1:N:0:ACGT", "/2", nil},
		{"illumina comment against illumina comment", " 1:N:0:ACGT", " 2:N:0:ACGT", nil},
		{"no suffix against slash", "", "/2", nil},
		{"dot against dot", ".1", ".2", []string{diagnoses.PairIDs}},
		{"slash against dot", "/1", ".2", []string{diagnoses.PairIDs}},
		{"dot against illumina comment", ".1", " 2:N:0:ACGT", []string{diagnoses.PairIDs}},
	}
	for _, c := range cases {
		dir := t.TempDir()
		r1 := write(t, dir, "m_R1.fastq", fastqWithHeaders(numbered(10, c.r1)...))
		r2 := write(t, dir, "m_R2.fastq", asSecondMate(fastqWithHeaders(numbered(10, c.r2)...)))
		rep := run(t, Options{}, r1, r2)
		got := failed(rep.Files[0])
		if fmt.Sprint(got) != fmt.Sprint(c.wantFailed) {
			t.Errorf("%s: failed %v, want %v", c.name, got, c.wantFailed)
		}
	}
}

func TestMateInGzipAndMateInPlainTextArePaired(t *testing.T) {
	dir := t.TempDir()
	reads := fastqWithHeaders(numbered(10, "")...)
	short := fastqWithHeaders(numbered(9, "")...)

	clean := run(t, Options{},
		write(t, dir, "ok_R1.fastq.gz", gzipped(t, reads)),
		write(t, dir, "ok_R2.fastq", asSecondMate(reads)))
	for _, f := range clean.Files {
		if f.Status != StatusVerified || !reflect.DeepEqual(pairAssertions(f), pairIDs) {
			t.Fatalf("%s: %s, pair assertions %v", f.Name, f.Status, pairAssertions(f))
		}
	}

	broken := run(t, Options{},
		write(t, dir, "bad_R1.fastq.gz", gzipped(t, reads)),
		write(t, dir, "bad_R2.fastq", short))
	for _, f := range broken.Files {
		if !has(failed(f), diagnoses.PairCount) {
			t.Fatalf("%s: %v", f.Name, failed(f))
		}
	}
}

func TestSwappedMiddleReadsAreCaughtByTheReadOrder(t *testing.T) {
	dir := t.TempDir()
	in := numbered(100, "/1")
	swapped := numbered(100, "/2")
	swapped[40], swapped[41] = swapped[41], swapped[40]
	rep := run(t, Options{},
		write(t, dir, "w_R1.fastq", fastqWithHeaders(in...)),
		write(t, dir, "w_R2.fastq", fastqWithHeaders(swapped...)))
	for _, f := range rep.Files {
		if f.Status != StatusInvalid || !reflect.DeepEqual(failed(f), []string{diagnoses.PairOrder}) {
			t.Fatalf("%s: %s %v, want only pair_order", f.Name, f.Status, failed(f))
		}
	}
}

func TestReadOrderIsComparedOnlyWhenTheCountAndTheEndsAgree(t *testing.T) {
	dir := t.TempDir()
	cases := map[string][2][]string{
		"different count": {numbered(10, "/1"), numbered(9, "/2")},
		"different ends":  {numbered(10, "/1"), append(numbered(9, "/2"), "@other/2")},
	}
	for name, mates := range cases {
		t.Run(name, func(t *testing.T) {
			stem := strings.ReplaceAll(name, " ", "-")
			rep := run(t, Options{},
				write(t, dir, stem+"_R1.fastq", fastqWithHeaders(mates[0]...)),
				write(t, dir, stem+"_R2.fastq", fastqWithHeaders(mates[1]...)))
			for _, f := range rep.Files {
				if has(pairAssertions(f), diagnoses.PairOrder) {
					t.Fatalf("%s: pair_order evaluated after %v failed", f.Name, failed(f))
				}
			}
		})
	}
}

func TestQuickCheckNeverComparesTheReadOrder(t *testing.T) {
	dir := t.TempDir()
	in := numbered(50, "/1")
	swapped := numbered(50, "/2")
	swapped[20], swapped[21] = swapped[21], swapped[20]
	rep := run(t, Options{Quick: true},
		write(t, dir, "q_R1.fastq", fastqWithHeaders(in...)),
		write(t, dir, "q_R2.fastq", fastqWithHeaders(swapped...)))
	for _, f := range rep.Files {
		if has(pairAssertions(f), diagnoses.PairOrder) {
			t.Fatalf("%s: a quick check compared the read order", f.Name)
		}
	}
}

func missingMateOf(rep *FileReport) (string, bool) {
	for _, a := range rep.Assertions {
		if a.ID == diagnoses.PairMissing && !a.Passed {
			return a.Declared, true
		}
	}
	return "", false
}

func TestMateWithoutItsOtherMateIsAdvisoryAndNamesTheExpectedFile(t *testing.T) {
	dir := t.TempDir()
	reads := fastqWithHeaders(numbered(10, "")...)
	cases := []struct {
		lone, want string
	}{
		{"a_R1.fastq", "a_R2.fastq"},
		{"b_R2.fastq.gz", "b_R1.fastq.gz"},
		{"c_1.fq", "c_2.fq"},
		{"d.2.fastq", "d.1.fastq"},
		{"S1_L001_R1_001.fastq", "S1_L001_R2_001.fastq"},
		{"CRR042720_f1.fastq", "CRR042720_r2.fastq"},
	}
	for _, c := range cases {
		data := reads
		if strings.HasSuffix(c.lone, ".gz") {
			data = gzipped(t, reads)
		}
		rep := run(t, Options{}, write(t, dir, c.lone, data), write(t, dir, "unrelated-"+c.lone[:1]+".fastq", reads))
		got, ok := missingMateOf(rep.Files[0])
		if !ok || got != c.want {
			t.Errorf("%s: pair_missing %q (%v), want %q", c.lone, got, ok, c.want)
		}
		if rep.Files[0].Status != StatusVerified || rep.ExitCode(false) != ExitOK {
			t.Errorf("%s: pair_missing must stay advisory: %s", c.lone, rep.Files[0].Status)
		}
		if _, flagged := missingMateOf(rep.Files[1]); flagged {
			t.Errorf("a file without a mate suffix was flagged")
		}
	}
}

func TestPairMissingNeedsMoreThanOneFile(t *testing.T) {
	dir := t.TempDir()
	rep := run(t, Options{}, write(t, dir, "solo_R1.fastq", fastqWithHeaders(numbered(10, "")...)))
	if _, flagged := missingMateOf(rep.Files[0]); flagged {
		t.Fatal("a single-file run must not claim a missing mate")
	}
}

func TestPairMissingIsNotRaisedForCompletePairsOrDuplicatedMates(t *testing.T) {
	dir := t.TempDir()
	reads := fastqWithHeaders(numbered(10, "")...)
	complete := run(t, Options{}, write(t, dir, "ok_R1.fastq", reads), write(t, dir, "ok_R2.fastq", reads))
	dup := run(t, Options{},
		write(t, dir, "dup_R1.fastq", reads),
		write(t, dir, "dup_R1.fastq.gz", gzipped(t, reads)),
		write(t, dir, "dup_R2.fastq", reads))
	for _, rep := range []Report{complete, dup} {
		for _, f := range rep.Files {
			if _, flagged := missingMateOf(f); flagged {
				t.Errorf("%s flagged", f.Name)
			}
		}
	}
}

func TestMatesInDifferentDirectoriesOrWithDifferentChunksEachMissTheirMate(t *testing.T) {
	dir := t.TempDir()
	reads := fastqWithHeaders(numbered(10, "")...)
	apart := run(t, Options{}, writeIn(t, dir, "a", "s_R1.fastq", reads), writeIn(t, dir, "b", "s_R2.fastq", reads))
	chunks := run(t, Options{}, write(t, dir, "S_R1_001.fastq", reads), write(t, dir, "S_R2_002.fastq", reads))
	for name, rep := range map[string]Report{"directories": apart, "chunks": chunks} {
		for _, f := range rep.Files {
			if _, flagged := missingMateOf(f); !flagged {
				t.Errorf("%s: %s not flagged", name, f.Name)
			}
		}
	}
}

func spots(accession string, n int, mate string) []string {
	headers := make([]string, n)
	for i := range headers {
		headers[i] = fmt.Sprintf("%s.%d%s", accession, i+1, mate)
	}
	return headers
}

func TestFastqDumpReadIDsPairWithoutPairIDs(t *testing.T) {
	dir := t.TempDir()
	r1 := write(t, dir, "SRR001666_1.fastq", fastqWithHeaders(spots("SRR001666", 10, ".1")...))
	r2 := write(t, dir, "SRR001666_2.fastq", asSecondMate(fastqWithHeaders(spots("SRR001666", 10, ".2")...)))
	rep := run(t, Options{}, r1, r2)
	for _, f := range rep.Files {
		if got := failed(f); len(got) != 0 {
			t.Errorf("%s: failed %v", f.Name, got)
		}
	}
}

func TestDistinctSpotsEndingInDotOneAndDotTwoStillGivePairIDs(t *testing.T) {
	dir := t.TempDir()
	r1 := write(t, dir, "SRR1_1.fastq", fastqWithHeaders("SRR1.1", "SRR1.3"))
	r2 := write(t, dir, "SRR1_2.fastq", fastqWithHeaders("SRR1.2", "SRR1.3"))
	rep := run(t, Options{}, r1, r2)
	if got := failed(rep.Files[0]); fmt.Sprint(got) != fmt.Sprint([]string{diagnoses.PairIDs}) {
		t.Errorf("failed %v, want [pair_ids]", got)
	}
}

func TestASecondMateThatRepeatsTheFirstIsBlocked(t *testing.T) {
	dir := t.TempDir()
	first := fastqWithHeaders(numbered(30, "/1")...)
	relabelled := bytes.ReplaceAll(first, []byte("/1\n"), []byte("/2\n"))
	for name, second := range map[string][]byte{"copy": first, "relabelled": relabelled} {
		for _, stem := range []string{name + "_R", name + "_", "SRR1_"} {
			rep := run(t, Options{},
				write(t, dir, stem+"1.fastq.gz", gzipped(t, first)),
				write(t, dir, stem+"2.fastq", second))
			for _, f := range rep.Files {
				if f.Status != StatusInvalid || !reflect.DeepEqual(failed(f), []string{diagnoses.PairSameReads}) {
					t.Errorf("%s: %s %v", f.Name, f.Status, failed(f))
				}
			}
			for _, a := range rep.Files[0].Assertions {
				if a.ID == diagnoses.PairSameReads && !strings.Contains(a.Observation, "the first 30 sequences are identical") {
					t.Errorf("%s: %s", stem, a.Observation)
				}
			}
		}
	}
}

func TestSamplesNumberedOneAndTwoAreNotCalledABrokenPair(t *testing.T) {
	dir := t.TempDir()
	for style, mate := range map[string]string{"slash": "/1", "comment": " 1:N:0:ACGT"} {
		one, two := fastqWithHeaders(numbered(10, mate)...), []byte(otherBases.Replace(string(fastqWithHeaders(numbered(7, mate)...))))
		rep := run(t, Options{}, write(t, dir, style+"_1.fastq", one), write(t, dir, style+"_2.fastq", two))
		for _, f := range rep.Files {
			if f.Status != StatusVerified || !reflect.DeepEqual(failed(f), []string{diagnoses.PairSameMate}) || len(pairAssertions(f)) != 0 {
				t.Errorf("%s: %s %v, pair checks %v", f.Name, f.Status, failed(f), pairAssertions(f))
			}
			if note := f.Assertions[len(f.Assertions)-1].Observation; !strings.Contains(note, "say they are mate 1") {
				t.Errorf("%s: %s", f.Name, note)
			}
		}
		for _, stem := range []string{style + "_R", "SRR7_"} {
			rep := run(t, Options{}, write(t, dir, stem+"1.fastq", one), write(t, dir, stem+"2.fastq", two))
			if got := failed(rep.Files[0]); !reflect.DeepEqual(got, []string{diagnoses.PairCount}) {
				t.Errorf("%s: a name that states the mate is still held to it: %v", stem, got)
			}
		}
	}
	mixed := run(t, Options{},
		write(t, dir, "mixed_1.fastq", fastqWithHeaders(append(numbered(9, "/1"), "read10/2")...)),
		write(t, dir, "mixed_2.fastq", asSecondMate(fastqWithHeaders(numbered(7, "/1")...))))
	if got := failed(mixed.Files[0]); !reflect.DeepEqual(got, []string{diagnoses.PairCount}) {
		t.Errorf("reads that do not all say the same mate: %v", got)
	}
}

func TestMatesWithoutACalledBaseAreNotCalledACopy(t *testing.T) {
	dir := t.TempDir()
	blank := bytes.ReplaceAll(fastqWithHeaders(numbered(10, "")...), []byte("ACGTACGT"), []byte("NNNNNNNN"))
	rep := run(t, Options{}, write(t, dir, "n_R1.fastq", blank), write(t, dir, "n_R2.fastq", blank))
	for _, f := range rep.Files {
		last := f.Assertions[len(f.Assertions)-1]
		if f.Status != StatusVerified || last.ID != diagnoses.PairSameReads || last.Observed != "no base called" {
			t.Errorf("%s: %s %+v", f.Name, f.Status, last)
		}
	}
}
