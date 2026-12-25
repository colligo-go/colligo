// Package library holds the types that a study may give an experiment
// (DESIGN.md §4) and compares them with the libraries its source declares.
package library

import (
	"slices"
	"strings"

	"github.com/colligo-go/colligo/model"
)

const (
	rnaSeq     = "rnaseq"
	singleCell = "singlecell"
	tabular    = "tabular"
	reference  = "reference"
	structure  = "structure"
	chipSeq    = "chipseq"
	generic    = "generic"
)

// Types are the ones of DESIGN.md §4.
func Types() []string {
	return []string{rnaSeq, singleCell, tabular, reference, structure, chipSeq, generic}
}

var (
	umi10 = []string{"SC3Pv2", "SC5P-PE", "SC5P-R2"}
	umi12 = []string{"SC3Pv3", "SC3Pv4", "SC5P-PE-v3", "SC5P-R2-v3", "ARC-v1"}
)

// Chemistries are the kits of 10x that a study may declare, by the names of Cell
// Ranger. Read 1 of each begins with a cell barcode of 16 bases and a UMI.
func Chemistries() []string { return slices.Concat(umi10, umi12) }

// UMI is how many bases the UMI of a chemistry has.
func UMI(chemistry string) int {
	if slices.Contains(umi10, chemistry) {
		return 10
	}
	return 12
}

// WithUMI are the chemistries whose UMI has that many bases.
func WithUMI(bases int) []string {
	return slices.DeleteFunc(Chemistries(), func(c string) bool { return UMI(c) != bases })
}

// Contradicts reports whether the source of run calls it another kind of library
// than typ. A strategy that is OTHER, or not declared, names nothing, and only
// the material tells then.
func Contradicts(typ string, run model.Sample) bool {
	strategy, material := strings.ToLower(run.LibraryStrategy), strings.ToLower(run.LibrarySource)
	named := strategy != "" && strategy != "other"
	switch typ {
	case rnaSeq:
		if named && strategy != "rna-seq" && strategy != "ssrna-seq" || strings.HasSuffix(material, "single cell") {
			return true
		}
		return !named && material == "genomic"
	case singleCell:
		if named {
			return !slices.Contains([]string{"rna-seq", "ssrna-seq", "snrna-seq"}, strategy)
		}
		return strings.HasPrefix(material, "genomic")
	case chipSeq:
		if named {
			return strategy != "chip-seq"
		}
		return strings.HasPrefix(material, "transcriptomic")
	case tabular, reference, structure:
		return strategy != "" || material != ""
	}
	return false
}
