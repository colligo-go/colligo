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
