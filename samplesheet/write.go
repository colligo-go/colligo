package samplesheet

import (
	"encoding/csv"
	"fmt"
	"io"

	"github.com/colligo-go/colligo/secret"
)

const strandednessAuto = "auto"

// Entry is one line to write: a sample and its one or two FASTQ files.
// Fastq2 is nil for a single-end sample.
type Entry struct {
	Sample string
	Fastq1 secret.Name
	Fastq2 *secret.Name
}

// WriteRnaseq writes an nf-core/rnaseq samplesheet: sample, fastq_1,
// fastq_2 and strandedness, the last always auto, since nothing a source
// declares says how the library was stranded. Paths are written as the
// names print them, so a restricted name would come out opaque, never raw;
// a name that a CSV field cannot hold as one value (a line break) is refused.
// A sample name must have no spaces, as Parse requires.
func WriteRnaseq(w io.Writer, entries []Entry) error {
	out := csv.NewWriter(w)
	if err := out.Write([]string{columnSample, columnFastq1, columnFastq2, columnStrandedness}); err != nil {
		return err
	}
	for i, e := range entries {
		if !sampleName.MatchString(e.Sample) {
			return fmt.Errorf("samplesheet entry %d: the sample name is empty or has spaces", i+1)
		}
		second := ""
		if e.Fastq2 != nil {
			second = e.Fastq2.String()
		}
		for _, field := range []string{e.Fastq1.String(), second} {
			if containsLineBreak(field) {
				return fmt.Errorf("samplesheet entry %d: a file name holds a line break", i+1)
			}
		}
		if e.Fastq1.String() == "" {
			return fmt.Errorf("samplesheet entry %d: fastq_1 is empty", i+1)
		}
		if err := out.Write([]string{e.Sample, e.Fastq1.String(), second, strandednessAuto}); err != nil {
			return err
		}
	}
	out.Flush()
	return out.Error()
}

func containsLineBreak(s string) bool {
	for _, r := range s {
		if r == '\n' || r == '\r' {
			return true
		}
	}
	return false
}
