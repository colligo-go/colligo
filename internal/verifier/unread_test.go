package verifier

import (
	"bytes"
	"context"
	"testing"

	"github.com/colligo-go/colligo/internal/diagnoses"
	"github.com/colligo-go/colligo/internal/facts"
	"github.com/colligo-go/colligo/internal/format"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
)

func TestAFormatNoExtractorReadsIsNeverSaidToBeChecked(t *testing.T) {
	fastq := fastqText("SRR1", 20, "ACGTACGT")
	broken := append(bytes.Clone(fastq), "@SRR1.21\nACGT\n"...)
	vcf := gzipped(t, []byte("##fileformat=VCFv4.3\n#CHROM\tPOS\n"))
	for name, c := range map[string]struct {
		file, declared string
		data           []byte
		failed         string
	}{
		"an SRA archive":                           {"x.sra", "sra", []byte("NCBI.sra and the rest"), ""},
		"a BAM":                                    {"x.bam", "bam", bgzfOf(t, []byte("BAM\x01 and the rest")), ""},
		"a VCF in a gzip":                          {"x.vcf.gz", "vcf", vcf, ""},
		"a text colligo would take for a FASTQ":    {"x.txt", "txt", broken, ""},
		"a VCF in a gzip that was cut":             {"x.vcf.gz", "vcf", vcf[:len(vcf)-6], diagnoses.StructureInvalid},
		"an empty file":                            {"x.vcf", "vcf", nil, diagnoses.FormatUnknown},
		"a FASTQ declared as an SRA archive":       {"x.sra", "sra", fastq, diagnoses.FormatDeclared},
		"an unknown content declared as a BAM":     {"x.bam", "bam", []byte("nothing known"), diagnoses.FormatDeclared},
		"a web page in the place of a VCF":         {"x.vcf", "vcf", []byte("<!DOCTYPE html><html></html>"), diagnoses.HTMLBody},
		"a FASTQ with a format colligo does check": {"x.fastq", format.ContentFastq, broken, diagnoses.StructureInvalid},
	} {
		res, err := facts.Compute(context.Background(), bytes.NewReader(c.data), facts.Options{Format: format.Uncompressed(c.declared), ComputeHashes: true})
		if err != nil {
			t.Fatal(err)
		}
		said, got := false, ""
		for _, a := range Evaluate(secret.NewName(c.file), res, Expected{}, c.declared, true) {
			if !a.Passed && !a.Skipped && a.Severity.Rank() >= model.Blocking.Rank() {
				got += a.ID
			}
			said = said || a.ID == diagnoses.FormatUnknown && a.Skipped && a.SkippedBy == NoExtractor
		}
		if got != c.failed || said != (c.failed == "") {
			t.Errorf("%s: failed %q, want %q; said that the content was not checked: %v", name, got, c.failed, said)
		}
	}
}
