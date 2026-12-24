package format

import (
	"encoding/json"
	"fmt"
	"runtime"
	"strings"
	"testing"
)

func seqNames(t *testing.T, v FormatValidator, data string) seqNamesValue {
	t.Helper()
	var names seqNamesValue
	if err := json.Unmarshal(extract(t, v, data, 4096)["seq_names"], &names); err != nil {
		t.Fatal(err)
	}
	return names
}

func TestTheFirstNameThatComesTwiceIsKept(t *testing.T) {
	for data, want := range map[string]string{
		">chr1 a\nAC\n>chr2\nAC\n>chr1 b\nGG\n>chr2\nTT\n": "chr1",
		">chr1\nAC\n>chr1\nAC\n":                           "chr1",
		">chr1\nAC\n>chr10\nAC\n>chr1_alt\nAC\n":           "",
	} {
		names := seqNames(t, fastaValidator{}, data)
		if names.Repeated != want {
			t.Errorf("%q: repeated %q, want %q", data, names.Repeated, want)
		}
	}
	if got := seqNames(t, gtfValidator{}, gtfLine(9, 0)+"\n"+gtfLine(9, 0)+"\n"); got.Repeated != "" || got.Distinct != 1 {
		t.Errorf("features on one chromosome are not a repeated name: %+v", got)
	}
}

func TestLongNamesCostNoMemory(t *testing.T) {
	const count, size = 4000, 60 << 10
	e := newFastaExtractor()
	record := []byte(">" + strings.Repeat("x", size) + "\nA\n")
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	for i := range count {
		copy(record[1:], fmt.Sprintf("%08d", i))
		if _, err := e.Write(record); err != nil {
			t.Fatal(err)
		}
	}
	runtime.GC()
	runtime.ReadMemStats(&after)
	if kept := int64(after.HeapAlloc) - int64(before.HeapAlloc); kept > 8<<20 {
		t.Errorf("%d names of %d bytes keep %d bytes in memory", count, size, kept)
	}
	facts, err := e.Finish()
	if err != nil || len(facts) != 3 {
		t.Fatalf("%d facts, %v", len(facts), err)
	}
	var names seqNamesValue
	if err := json.Unmarshal(facts[2].Value, &names); err != nil || names.Distinct != count || names.Repeated != "" {
		t.Errorf("%d distinct names, repeated %q, %v", names.Distinct, names.Repeated, err)
	}
	if len(facts[2].Value) > 64<<10 {
		t.Errorf("the fact holds %d bytes of names", len(facts[2].Value))
	}
}

func TestTheSequencesAtTheEndOfAGFF3AreNotFeatures(t *testing.T) {
	feature := gtfLine(9, 0) + "\n"
	for name, end := range map[string]string{
		"directive":         "##FASTA\n>chr1\nACGT\nAC\tGT\n",
		"Windows endings":   "##FASTA\r\n>chr1\r\nACGT\r\n",
		"implied directive": ">chr1\nACGT\n",
	} {
		facts := extract(t, gtfValidator{}, "##gff-version 3\n"+feature+feature+end, 5)
		if s := structureOf(t, facts); !s.Valid {
			t.Errorf("%s: %s", name, s.Reason)
			continue
		}
		if records, _ := recordCounts(t, facts); records != 2 {
			t.Errorf("%s: %d features, want 2", name, records)
		}
	}
}

func TestAFileWithoutItsLastLineBreakSaysSo(t *testing.T) {
	for _, tc := range []struct {
		v    FormatValidator
		data string
	}{
		{fastqValidator{}, "@r\nACGT\n+\nIIII"}, {fastaValidator{}, ">a\nACGT"}, {gtfValidator{}, gtfLine(9, 0)},
	} {
		if s := structureOf(t, extract(t, tc.v, tc.data, 3)); !s.Valid || !s.NoFinalNewline {
			t.Errorf("%s without it: %+v", tc.v.Format(), s)
		}
		if s := structureOf(t, extract(t, tc.v, tc.data+"\n", 3)); !s.Valid || s.NoFinalNewline {
			t.Errorf("%s with it: %+v", tc.v.Format(), s)
		}
	}
}

func TestALastLineCutInTheMiddleIsCalledIncomplete(t *testing.T) {
	for _, tc := range []struct {
		v    FormatValidator
		data string
	}{
		{fastqValidator{}, "@r\nACGT\n+\nIII"}, {fastqValidator{}, "@r\nACGT\n+\nIIII\n@abc"}, {gtfValidator{}, gtfLine(9, 0) + "\nchr1\tHAVANA"},
	} {
		if s := structureOf(t, extract(t, tc.v, tc.data, 3)); s.Valid || s.Reason != "last line is incomplete" {
			t.Errorf("%q: %+v", tc.data, s)
		}
	}
}
