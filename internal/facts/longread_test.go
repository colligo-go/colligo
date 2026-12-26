package facts

import (
	"bytes"
	"context"
	"fmt"
	"testing"
)

type longRead struct {
	id     string
	length int
}

func longFastq(reads []longRead, eol string) ([]byte, int64) {
	var b bytes.Buffer
	var bases int64
	for _, r := range reads {
		seq := bytes.Repeat([]byte("ACGTTGCA"), r.length/8+1)[:r.length]
		qual := bytes.Repeat([]byte("5?#I"), r.length/4+1)[:r.length]
		fmt.Fprintf(&b, "@%s%s%s%s+%s%s%s", r.id, eol, seq, eol, eol, qual, eol)
		bases += int64(r.length)
	}
	return b.Bytes(), bases
}

var nanoporeAndPacBio = []longRead{
	{"ERR0000001.1 0f1e2d3c-4b5a-6978-8796-a5b4c3d2e1f0 runid=abc read=12 ch=301 start_time=2026-01-01T00:00:00Z", 2 << 20},
	{"ERR0000001.2 1a2b3c4d-5e6f-7081-92a3-b4c5d6e7f809 runid=abc read=13 ch=17", 312_457},
	{"ERR0000001.3 m64011_190830_220126/4194370/ccs", 18_211},
	{"ERR0000001.4 m54006_160504_020705/4194370/0_9850", 9850},
	{"ERR0000001.5 short", 1},
	{"ERR0000001.6 m64011_190830_220126/123/ccs", 3_100_001},
}

type readsFact struct {
	Records  int64         `json:"records"`
	Bases    int64         `json:"bases"`
	Lengths  map[int]int64 `json:"length_histogram"`
	Overflow int64         `json:"length_overflow"`
}

func TestReadsOfMegabasesAreCountedWholeThroughGzip(t *testing.T) {
	for _, eol := range []string{"\n", "\r\n"} {
		raw, bases := longFastq(nanoporeAndPacBio, eol)
		for name, data := range map[string][]byte{"plain": raw, "gzip": gz(t, raw)} {
			res, err := Compute(context.Background(), bytes.NewReader(data), Options{ComputeHashes: true})
			if err != nil {
				t.Fatal(err)
			}
			if !allValid(t, res) {
				t.Fatalf("%s %q: %+v", name, eol, structures(t, res))
			}
			rec := factValue[readsFact](t, res, "records")
			if rec.Records != int64(len(nanoporeAndPacBio)) || rec.Bases != bases || rec.Lengths[2<<20] != 1 || rec.Lengths[3_100_001] != 1 {
				t.Fatalf("%s %q: %+v, want %d reads and %d bases", name, eol, rec, len(nanoporeAndPacBio), bases)
			}
			ends := factValue[struct{ First, Last string }](t, res, "read_ends")
			if ends.First != "ERR0000001.1" || ends.Last != "ERR0000001.6" {
				t.Fatalf("%s %q: ends %+v", name, eol, ends)
			}
		}
	}
}

func TestALongReadCutAnywhereIsCaught(t *testing.T) {
	raw, _ := longFastq(nanoporeAndPacBio[:2], "\n")
	seqStart := bytes.IndexByte(raw, '\n') + 1
	quality := bytes.Index(raw, []byte("\n+\n")) + 3
	for _, at := range []int{seqStart + 70_000, seqStart + 1<<20, quality - 1, quality + 1<<20, len(raw) - 2} {
		res, err := Compute(context.Background(), bytes.NewReader(raw[:at]), Options{})
		if err != nil {
			t.Fatal(err)
		}
		if allValid(t, res) {
			t.Fatalf("a long read cut at byte %d of %d passed", at, len(raw))
		}
	}
	res, err := Compute(context.Background(), bytes.NewReader(gz(t, raw[:seqStart+1<<20])), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if allValid(t, res) {
		t.Fatal("a long read cut inside a whole gzip passed")
	}
}

func TestMoreDistinctLengthsThanBucketsStillCountEveryBase(t *testing.T) {
	var reads []longRead
	for i := range 5000 {
		reads = append(reads, longRead{fmt.Sprintf("ERR0000002.%d", i+1), 1 + i})
	}
	raw, bases := longFastq(reads, "\n")
	res, err := Compute(context.Background(), bytes.NewReader(gz(t, raw)), Options{})
	if err != nil {
		t.Fatal(err)
	}
	rec := factValue[readsFact](t, res, "records")
	var bucketed int64
	for _, n := range rec.Lengths {
		bucketed += n
	}
	if rec.Records != 5000 || rec.Bases != bases || bucketed+rec.Overflow != 5000 || rec.Overflow != 5000-4096 {
		t.Fatalf("%d reads, %d bases (want %d), %d in the histogram and %d over it", rec.Records, rec.Bases, bases, bucketed, rec.Overflow)
	}
}
