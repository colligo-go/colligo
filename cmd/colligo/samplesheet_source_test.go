package main

import (
	"strings"
	"testing"

	"github.com/colligo-go/colligo/internal/verifier"
)

func TestSamplesheetWithSourceQueriesTheSourceOnceForTheRunTheSheetNames(t *testing.T) {
	dir, net := oneRunFolder(t, "DRR021374")
	sheet := put(t, dir, "samples.csv", []byte("sample,fastq_1,fastq_2\nS,DRR021374_1.fastq,DRR021374_2.fastq\n"))
	code, out, errText := checkSource(t, net, "--samplesheet", sheet, "--source", "ena", "--json")
	if code != verifier.ExitOK {
		t.Fatalf("exit %d\n%s\n%s", code, out, errText)
	}
	if len(net.asked) != 1 || !strings.Contains(net.asked[0], "DRR021374") {
		t.Errorf("the source was asked %v, want one query for the run deduced from the samplesheet", net.asked)
	}
	doc := decodeSource(t, out)
	if doc.Source.Accession != "DRR021374" || len(doc.Files) != 2 {
		t.Errorf("source %q, %d files", doc.Source.Accession, len(doc.Files))
	}
}

func TestSamplesheetWithSourceMistakesAreUsageErrorsBeforeAnyQuery(t *testing.T) {
	dir, net := oneRunFolder(t, "DRR021374")
	good := put(t, dir, "good.csv", []byte("sample,fastq_1,fastq_2\nS,DRR021374_1.fastq,DRR021374_2.fastq\n"))
	bad := put(t, dir, "bad.csv", []byte("sample,fastq_one\nS,DRR021374_1.fastq\n"))
	other := put(t, dir, "other.csv", []byte("sample,fastq_1,fastq_2\nS,DRR021374_1.fastq,elsewhere_2.fastq\n"))
	for _, args := range [][]string{
		{"--samplesheet", bad, "--source", "ena:DRR021374"},
		{"--samplesheet", good, "--source", "geo:GSE1"},
		{"--samplesheet", good, "--source", "https://www.ncbi.nlm.nih.gov/sra/DRR021374"},
		{"--samplesheet", other, "--source", "ena"},
		{"--samplesheet", good, "--source", "ena:DRR021374", "--quick"},
	} {
		code, out, errText := checkSource(t, net, args...)
		if code != verifier.ExitUsage || out != "" || errText == "" {
			t.Errorf("%v: exit %d, stdout %q, stderr %q", args, code, out, errText)
		}
	}
	if len(net.asked) != 0 {
		t.Errorf("the source was queried before a usage error: %v", net.asked)
	}
}
