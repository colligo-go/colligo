package samplesheet

import (
	"bytes"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/secret"
)

func TestWrittenSamplesheetIsReadBackAsTheSameRows(t *testing.T) {
	second := secret.NewName("/data/SRR1_2.fastq.gz")
	entries := []Entry{
		{Sample: "SRR1", Fastq1: secret.NewName("/data/SRR1_1.fastq.gz"), Fastq2: &second},
		{Sample: "SRR2", Fastq1: secret.NewName("/data/a,b.fastq.gz")},
	}
	var b bytes.Buffer
	if err := WriteRnaseq(&b, entries); err != nil {
		t.Fatal(err)
	}
	if want := "sample,fastq_1,fastq_2,strandedness\nSRR1,/data/SRR1_1.fastq.gz,/data/SRR1_2.fastq.gz,auto\nSRR2,\"/data/a,b.fastq.gz\",,auto\n"; b.String() != want {
		t.Fatalf("written:\n%s", b.String())
	}
	sheet, err := Parse(bytes.NewReader(b.Bytes()), secret.NewName("/data/samplesheet.csv"))
	if err != nil {
		t.Fatal(err)
	}
	if len(sheet.Rows) != 2 || sheet.Rows[0].Fastq2.Name() != second || sheet.Rows[1].Fastq1.Name().String() != "/data/a,b.fastq.gz" || sheet.Rows[1].Fastq2.Set() {
		t.Fatalf("read back %+v", sheet.Rows)
	}
}

func TestWriteRefusesWhatASamplesheetCannotHold(t *testing.T) {
	broken := secret.NewName("/data/a\nb.fastq.gz")
	for reason, e := range map[string]Entry{
		"empty or has spaces": {Sample: "S 1", Fastq1: secret.NewName("/x.fastq.gz")},
		"line break":          {Sample: "S1", Fastq1: secret.NewName("/x.fastq.gz"), Fastq2: &broken},
		"fastq_1 is empty":    {Sample: "S1"},
	} {
		err := WriteRnaseq(&bytes.Buffer{}, []Entry{e})
		if err == nil || !strings.Contains(err.Error(), reason) {
			t.Errorf("%s: %v", reason, err)
		}
	}
}

func TestReferencePrintsAsItsNameOrItsEndpoint(t *testing.T) {
	sheet, err := Parse(strings.NewReader("sample,fastq_1,fastq_2,strandedness\nS1,https://example.org/r1.fastq.gz?token=t,,auto\n"), secret.NewName("/data/samplesheet.csv"))
	if err != nil {
		t.Fatal(err)
	}
	row := sheet.Rows[0]
	if got := row.Fastq1.String(); got != row.Fastq1.Endpoint().String() || strings.Contains(got, "token=t") {
		t.Fatalf("remote reference prints %q", got)
	}
	if row.Fastq2.String() != "" || row.Fastq2.GoString() != "" {
		t.Fatalf("empty reference prints %q", row.Fastq2.String())
	}
}
