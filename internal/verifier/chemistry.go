package verifier

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/colligo-go/colligo/internal/diagnoses"
	"github.com/colligo-go/colligo/internal/facts"
	"github.com/colligo-go/colligo/internal/format"
	"github.com/colligo-go/colligo/internal/library"
	"github.com/colligo-go/colligo/model"
)

const (
	UMINotShown   = "umi_not_shown"
	NoBarcodeFact = "no_barcode_fact"

	cellBarcode = 16
)

// BarcodeRead is which file of a run of 10x has the cell barcodes: its read 1.
// ok is false when the source does not list both reads of the run.
func BarcodeRead(s model.Sample) (file int, ok bool) {
	mates := [3]int{-1, -1, -1}
	for j, a := range s.Artifacts {
		if _, mate, named := format.PairKey(a.Name); named {
			mates[mate] = j
		}
	}
	return mates[1], mates[1] >= 0 && mates[2] >= 0
}

func barcodeReadAssertion(chemistry string, s model.Sample) model.Assertion {
	if len(s.Artifacts) == 0 {
		return skipped([]string{diagnoses.BarcodeReadMissing}, NoFilesListed)[0]
	}
	listed := make([]string, len(s.Artifacts))
	for j, a := range s.Artifacts {
		listed[j] = a.Name.String()
	}
	_, both := BarcodeRead(s)
	return newAssertion(diagnoses.BarcodeReadMissing, both, diagnoses.Values{
		Declared: chemistry, Observed: "only " + strings.Join(listed, ", "), Detail: s.Accession})
}

func chemistryOfRun(chemistry string, s model.Sample, linked []*FileReport) model.Assertion {
	j, both := BarcodeRead(s)
	why := ""
	switch {
	case !both:
		why = diagnoses.BarcodeReadMissing
	case linked[j] == nil:
		why = diagnoses.SourceFileMissing
	default:
		why = failedAtOrAbove(linked[j].Assertions, model.Blocking)
	}
	if why != "" {
		return chemistryUntold(chemistry, why)
	}
	return chemistryAssertion(chemistry, s.Accession, linked[j].Result)
}

func chemistryUntold(chemistry, why string) model.Assertion {
	a := skipped([]string{diagnoses.ChemistryMismatch}, why)[0]
	a.Declared = chemistry
	return a
}

type tailFact struct {
	Reads int64 `json:"reads"`
	T     int64 `json:"t"`
}

type barcodeFact struct {
	AfterUMI10 tailFact `json:"after_umi_10"`
	AfterUMI12 tailFact `json:"after_umi_12"`
}

func chemistryAssertion(chemistry, accession string, read1 facts.Result) model.Assertion {
	rec, _ := recordsOf(read1)
	f, ok := read1.Fact("barcode")
	var after barcodeFact
	if !ok || json.Unmarshal(f.Value, &after) != nil {
		return chemistryUntold(chemistry, NoBarcodeFact)
	}
	declared, shown, length := library.UMI(chemistry), after.umi(rec.Records), rec.medianLength()
	values := diagnoses.Values{Declared: chemistry, Observed: fmt.Sprintf("a UMI of %d bases", shown), Detail: accession}
	switch {
	case length < cellBarcode+declared:
		values.Observed = fmt.Sprintf("%d bases, too few for a barcode of %d and a UMI of %d", length, cellBarcode, declared)
		return newAssertion(diagnoses.ChemistryMismatch, false, values)
	case shown == 0:
		return chemistryUntold(chemistry, UMINotShown)
	case shown != declared:
		kits := library.WithUMI(shown)
		last := len(kits) - 1
		values.Observed += fmt.Sprintf(", as %s and %s have, and not of %d", strings.Join(kits[:last], ", "), kits[last], declared)
	}
	return newAssertion(diagnoses.ChemistryMismatch, shown == declared, values)
}

func (b barcodeFact) umi(reads int64) int {
	switch {
	case 2*b.AfterUMI10.Reads < reads || b.AfterUMI10.isT():
		return 10
	case 2*b.AfterUMI12.Reads < reads || b.AfterUMI12.isT():
		return 12
	}
	return 0
}

func (t tailFact) isT() bool { return 5*t.T >= t.Reads }

func (r recordsFact) medianLength() int {
	var seen int64
	for _, length := range slices.Sorted(maps.Keys(r.Lengths)) {
		if seen += r.Lengths[length]; 2*seen > r.Records-r.Overflow {
			return length
		}
	}
	return 0
}
