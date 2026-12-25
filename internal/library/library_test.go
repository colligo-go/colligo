package library

import (
	"slices"
	"testing"

	"github.com/colligo-go/colligo/model"
)

func TestATypeIsContradictedOnlyByWhatTheSourceNames(t *testing.T) {
	for _, tc := range []struct {
		strategy, material string
		contradicted       []string
	}{
		{"RNA-Seq", "TRANSCRIPTOMIC", []string{"chipseq", "tabular", "reference", "structure"}},
		{"rna-seq", "transcriptomic", []string{"chipseq", "tabular", "reference", "structure"}},
		{"ssRNA-seq", "TRANSCRIPTOMIC", []string{"chipseq", "tabular", "reference", "structure"}},
		{"RNA-Seq", "GENOMIC", []string{"chipseq", "tabular", "reference", "structure"}},
		{"RNA-Seq", "TRANSCRIPTOMIC SINGLE CELL", []string{"rnaseq", "chipseq", "tabular", "reference", "structure"}},
		{"snRNA-seq", "TRANSCRIPTOMIC", []string{"rnaseq", "chipseq", "tabular", "reference", "structure"}},
		{"miRNA-Seq", "TRANSCRIPTOMIC", []string{"rnaseq", "singlecell", "chipseq", "tabular", "reference", "structure"}},
		{"ATAC-seq", "GENOMIC SINGLE CELL", []string{"rnaseq", "singlecell", "chipseq", "tabular", "reference", "structure"}},
		{"ChIP-Seq", "GENOMIC", []string{"rnaseq", "singlecell", "tabular", "reference", "structure"}},
		{"OTHER", "TRANSCRIPTOMIC", []string{"chipseq", "tabular", "reference", "structure"}},
		{"OTHER", "TRANSCRIPTOMIC SINGLE CELL", []string{"rnaseq", "chipseq", "tabular", "reference", "structure"}},
		{"OTHER", "GENOMIC", []string{"rnaseq", "singlecell", "tabular", "reference", "structure"}},
		{"OTHER", "GENOMIC SINGLE CELL", []string{"rnaseq", "singlecell", "tabular", "reference", "structure"}},
		{"OTHER", "OTHER", []string{"tabular", "reference", "structure"}},
		{"", "GENOMIC", []string{"rnaseq", "singlecell", "tabular", "reference", "structure"}},
		{"RNA-Seq", "", []string{"chipseq", "tabular", "reference", "structure"}},
		{"", "", nil},
	} {
		var got []string
		for _, typ := range Types() {
			if Contradicts(typ, model.Sample{LibraryStrategy: tc.strategy, LibrarySource: tc.material}) {
				got = append(got, typ)
			}
		}
		slices.Sort(got)
		slices.Sort(tc.contradicted)
		if !slices.Equal(got, tc.contradicted) {
			t.Errorf("%q of %q contradicts %v, want %v", tc.strategy, tc.material, got, tc.contradicted)
		}
	}
	if Contradicts("", model.Sample{LibraryStrategy: "Hi-C", LibrarySource: "GENOMIC"}) {
		t.Error("a study that declares no type is contradicted")
	}
}

func TestTheTypesAreTheOnesOfTheDesign(t *testing.T) {
	if got, want := Types(), []string{"rnaseq", "singlecell", "tabular", "reference", "structure", "chipseq", "generic"}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}
