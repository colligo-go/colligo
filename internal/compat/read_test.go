package compat

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/klauspost/compress/gzip"
)

func bam(text string, sequences ...Sequence) string {
	var b bytes.Buffer
	b.WriteString("BAM\x01")
	number := func(n int) { _ = binary.Write(&b, binary.LittleEndian, int32(n)) }
	number(len(text))
	b.WriteString(text)
	number(len(sequences))
	for _, s := range sequences {
		number(len(s.Label) + 1)
		b.WriteString(s.Label + "\x00")
		number(int(s.Length))
	}
	return b.String()
}

func compressed(t testing.TB, text string) string {
	t.Helper()
	var b bytes.Buffer
	w := gzip.NewWriter(&b)
	if _, err := w.Write([]byte(text)); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

const feature = "\thavana\tgene\t1\t9\t.\t+\t.\tgene_id \"g\";\n"

func TestEachFormatGivesItsCoordinateSystem(t *testing.T) {
	const u = UnknownLength
	long := strings.Repeat("0|1\t", 40<<10)
	cases := map[string]struct {
		data, table, format string
		want                []Sequence
		headerOnly          bool
	}{
		"fasta":                 {">chr1 first\nACGT\nAC\n>chr2\nNN\n", "", "fasta", []Sequence{{"chr1", 6}, {"chr2", 2}}, false},
		"fai":                   {"chr1\t100\t6\t60\t61\nchr2\t50\t120\t60\t61\n", FormatIndex, "fai", []Sequence{{"chr1", 100}, {"chr2", 50}}, false},
		"fai without line end":  {"chr1\t4\t6\t60\t61", FormatIndex, "fai", []Sequence{{"chr1", 4}}, false},
		"bam":                   {bam("@HD\tVN:1.6\n", Sequence{"chr1", 100}, Sequence{"chr2", 50}) + "records", "", "bam", []Sequence{{"chr1", 100}, {"chr2", 50}}, true},
		"gtf":                   {"##description: x\nchr1" + feature + "chr1" + feature + "chr2" + feature, "", "gtf", []Sequence{{"chr1", u}, {"chr2", u}}, false},
		"gff3 with its fasta":   {"##gff-version 3\nchr1" + feature + "##FASTA\n>chr9\nAC\n", "", "gtf", []Sequence{{"chr1", u}}, false},
		"bed":                   {"track name=x\n#c\n\nchr2\t5\t9\nchr1 0 4 peak\nchr2\t1\t2\n", FormatBED, "bed", []Sequence{{"chr2", u}, {"chr1", u}}, false},
		"vcf with its contigs":  {"##fileformat=VCFv4.2\n##contig=<ID=chr1,length=100,assembly=\"a,b>\\\"\",md5=x>\r\n##contig=<ID=chr2>\n#CHROM\tPOS\nchr9\t1\n", "", "vcf", []Sequence{{"chr1", 100}, {"chr2", u}}, true},
		"vcf without a contig":  {"##fileformat=VCFv4.2\n#CHROM\tPOS\nchr1\t1\t" + long + "\nchr2\t7\n", "", "vcf", []Sequence{{"chr1", u}, {"chr2", u}}, false},
		"content over its name": {">chr1\nAC\n", FormatBED, "fasta", []Sequence{{"chr1", 2}}, false},
	}
	for name, c := range cases {
		for how, data := range map[string]string{"plain": c.data, "gzip": compressed(t, c.data)} {
			got, err := Read(iotest.HalfReader(strings.NewReader(data)), c.table)
			if err != nil || got.Format != c.format || !slices.Equal(got.Sequences, c.want) || got.HeaderOnly != c.headerOnly {
				t.Errorf("%s, %s: %+v %v", name, how, got, err)
			}
		}
	}
}

func TestAFileThatDoesNotSayItsCoordinatesIsInvalid(t *testing.T) {
	whole := bam("@HD\n", Sequence{"chr1", 100}, Sequence{"chr2", 50})
	cases := map[string]struct{ data, table, reason string }{
		"empty":                     {"", "", "empty"},
		"fastq":                     {"@r1\nAC\n+\nII\n", "", "a fastq file is not one"},
		"a page":                    {"<html></html>", FormatBED, "a html file is not one"},
		"numbers without a name":    {"chr1\t1\t2\t60\t61\n", "", "told by its name"},
		"fasta with a name twice":   {">chr1\nAC\n>chr1\nGG\n", "", "two sequences with the name \"chr1\""},
		"fasta without a name":      {">\nAC\n", "", "no name"},
		"fai cut":                   {"chr1\t100\t6\t60\t61\nchr2\t5", FormatIndex, "line 2 of the fai has 2"},
		"fai without a length":      {"chr1\tx\t6\t60\t61\n", FormatIndex, "no length"},
		"fai with a negative one":   {"chr1\t-4\t6\t60\t61\n", FormatIndex, "no length"},
		"fai with a name twice":     {"chr1\t4\t6\t60\t61\nchr1\t4\t6\t60\t61\n", FormatIndex, "two sequences"},
		"bed with two fields":       {"chr1\t4\n", FormatBED, "line 1 of the bed has 2"},
		"bed that ends early":       {"chr1\t4\t2\n", FormatBED, "no start and end"},
		"bed without a feature":     {"track name=x\n", FormatBED, "names no sequence"},
		"gtf with a short line":     {"chr1" + feature + "chr2\thavana\n", "", "line 2 of the gtf has 2"},
		"vcf without #CHROM":        {"##fileformat=VCFv4.2\n##contig=<ID=chr1>\n", "", "no #CHROM line"},
		"vcf with a record early":   {"##fileformat=VCFv4.2\nchr1\t1\n", "", "before its #CHROM"},
		"vcf without a record":      {"##fileformat=VCFv4.2\n#CHROM\tPOS\n", "", "names no sequence"},
		"contig that is not closed": {"##fileformat=VCFv4.2\n##contig=<ID=chr1\n#CHROM\tPOS\n", "", "closing >"},
		"contig with an open quote": {"##fileformat=VCFv4.2\n##contig=<ID=chr1,a=\"b>\n#CHROM\tPOS\n", "", "closing >"},
		"contig without a name":     {"##fileformat=VCFv4.2\n##contig=<length=4>\n#CHROM\tPOS\n", "", "no name"},
		"contig with a bad length":  {"##fileformat=VCFv4.2\n##contig=<ID=chr1,length=x>\n#CHROM\tPOS\n", "", "not a number"},
		"contig with two lengths":   {"##fileformat=VCFv4.2\n##contig=<ID=chr1,length=4>\n##contig=<ID=chr1,length=5>\n#CHROM\tPOS\n", "", "two lengths"},
		"bam without a sequence":    {bam("@HD\n"), "", "names no sequence"},
		"bam with a name twice":     {bam("", Sequence{"chr1", 4}, Sequence{"chr1", 4}), "", "two sequences"},
		"bam with a negative size":  {"BAM\x01\xff\xff\xff\xff", "", "negative header text"},
		"bam with a name of none":   {"BAM\x01\x00\x00\x00\x00\x01\x00\x00\x00\x00\x00\x00\x00", "", "a name of 0 bytes"},
		"bam with a name unended":   {"BAM\x01\x00\x00\x00\x00\x01\x00\x00\x00\x02\x00\x00\x00ab\x04\x00\x00\x00", "", "does not end"},
		"name that is not text":     {"\xff\xfe\t4\t6\t60\t61\n", FormatIndex, "not valid UTF-8"},
		"gzip cut":                  {compressed(t, ">chr1\nACGT\n")[:20], "", "damaged or cut short"},
	}
	for n := 4; n < len(whole); n++ {
		cases["bam cut at "+string(rune('0'+n/10))+string(rune('0'+n%10))] = struct{ data, table, reason string }{whole[:n], "", "damaged or cut short"}
	}
	for name, c := range cases {
		_, err := Read(strings.NewReader(c.data), c.table)
		var known *InvalidError
		if !errors.As(err, &known) || !strings.Contains(err.Error(), c.reason) {
			t.Errorf("%s: %v, want %q", name, err, c.reason)
		}
	}
}

func TestAFailureOfTheDiskIsNotTakenForADamagedFile(t *testing.T) {
	broken := errors.New("input/output error")
	for name, data := range map[string]string{"plain": ">chr1\nACGT\n", "gzip": compressed(t, ">chr1\nACGT\n")[:20]} {
		src := &failing{Reader: strings.NewReader(data), err: broken}
		if _, err := Read(src, ""); !errors.Is(err, broken) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

type failing struct {
	io.Reader
	err error
}

func (f *failing) Read(p []byte) (int, error) {
	if n, err := f.Reader.Read(p); err == nil {
		return n, nil
	}
	return 0, f.err
}

func TestMoreSequencesThanTheLimitAreRefused(t *testing.T) {
	b := newBuilder(FormatIndex)
	b.bytes = maxLabelsBytes - 3
	if err := b.declare([]byte("chr"), 1); err != nil {
		t.Fatal(err)
	}
	if err := b.declare([]byte("x"), 1); err == nil {
		t.Error("the names have no bound")
	}
	if _, err := newBuilder(FormatIndex).add(bytes.Repeat([]byte("x"), maxLabelBytes+1), 1); err == nil {
		t.Error("a name has no bound")
	}
}

func FuzzRead(f *testing.F) {
	for _, seed := range []string{
		">chr1\nACGT\n", "chr1\t100\t6\t60\t61\n", "chr1\t1\t9\n", "chr1" + feature,
		bam("@HD\n", Sequence{"chr1", 100}), "##fileformat=VCFv4.2\n##contig=<ID=chr1,length=4,a=\"b\">\n#CHROM\tPOS\nchr1\t1\n",
		compressed(f, ">chr1\nACGT\n"),
	} {
		f.Add([]byte(seed), uint8(0))
		f.Add([]byte(seed), uint8(1))
		f.Add([]byte(seed), uint8(2))
	}
	f.Fuzz(func(t *testing.T, data []byte, table uint8) {
		got, err := Read(bytes.NewReader(data), []string{"", FormatIndex, FormatBED}[table%3])
		var known *InvalidError
		if err != nil {
			if !errors.As(err, &known) {
				t.Fatalf("%v is not an InvalidError", err)
			}
			return
		}
		if len(got.Sequences) == 0 {
			t.Fatal("no sequence and no error")
		}
		if c := Compare(got, got); !c.Compatible || c.Relation != RelationSame || c.OrderDiffers {
			t.Fatalf("a file does not fit itself: %+v", c)
		}
	})
}
