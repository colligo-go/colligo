// Package verifier evaluates assertions over facts, with the defence
// precedence of RELIABILITY.md §5, and renders the result. It never touches
// a database: it is the light door.
package verifier

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/colligo-go/colligo/internal/diagnoses"
	"github.com/colligo-go/colligo/internal/facts"
	"github.com/colligo-go/colligo/internal/format"
	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/internal/lockfile"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
)

// Expected is what a file is held to. Lock is its line of a colligo.lock,
// which is compared before anything else.
type Expected struct {
	MD5    string
	SHA256 string
	BSDSum string
	BLAKE3 string
	Size   *int64
	Reads  *int64
	Bases  *int64
	Lock   *lockfile.Entry
}

func AssertionIDs() []string {
	return []string{
		diagnoses.ReadFailed, diagnoses.ChangedDuringRead, diagnoses.HTMLBody, diagnoses.MagicMismatch,
		diagnoses.ChecksumMismatch, diagnoses.SizeMismatch, diagnoses.StructureInvalid, diagnoses.SequenceNameRepeated, diagnoses.BGZFEOFMissing, diagnoses.FinalNewlineMissing,
		diagnoses.FormatUnknown, diagnoses.FormatDeclared, diagnoses.InputPartial, diagnoses.InputSRA, diagnoses.InputAlignment, diagnoses.InputArchive, diagnoses.CountMismatch,
		diagnoses.PairCount, diagnoses.PairIDs, diagnoses.PairOrder, diagnoses.PairSameReads, diagnoses.PairSameMate, diagnoses.PairMissing, diagnoses.MateCollapsed,
		diagnoses.ExtensionMismatch, diagnoses.TrailingBlankLines,
		diagnoses.SheetRemotePath, diagnoses.SheetSharedFile, diagnoses.SheetDuplicateRow, diagnoses.SheetMatesSwapped,
		diagnoses.LockMismatch, diagnoses.LockFieldMismatch,
		diagnoses.SourceStatus, diagnoses.SourceArchived, diagnoses.SourceRunReplaced, diagnoses.SourceRunsSetAside, diagnoses.SourceAccessionUnlisted,
		diagnoses.SourceFileMissing, diagnoses.SourceFileUnlisted, diagnoses.SourceFileAmbiguous,
		diagnoses.ReadCountUnexplained, diagnoses.LayoutMismatch, diagnoses.SourceRowRejected, diagnoses.SourceFieldEmpty, diagnoses.SourceRunFailed, diagnoses.LibraryMismatch,
		diagnoses.BarcodeReadMissing, diagnoses.ChemistryMismatch,
	}
}

func newAssertion(id string, passed bool, v diagnoses.Values) model.Assertion {
	entry, ok := diagnoses.Lookup(id)
	if !ok {
		panic("assertion without catalogue entry: " + id)
	}
	a := model.Assertion{ID: id, Mode: entry.Mode, Severity: entry.Severity, Passed: passed, Declared: v.Declared, Observed: v.Observed}
	if !passed {
		a.Observation, a.Cause, a.Action = entry.Describe(v)
	}
	return a
}

func skipped(ids []string, by string) []model.Assertion {
	out := make([]model.Assertion, 0, len(ids))
	for _, id := range ids {
		entry, _ := diagnoses.Lookup(id)
		out = append(out, model.Assertion{ID: id, Mode: entry.Mode, Severity: entry.Severity, Skipped: true, SkippedBy: by})
	}
	return out
}

func failedAtOrAbove(as []model.Assertion, floor model.Severity) string {
	for _, a := range as {
		if !a.Passed && !a.Skipped && a.Severity.Rank() >= floor.Rank() {
			return a.ID
		}
	}
	return ""
}

const partialSuffix = ".part"

type stage struct {
	ids []string
	run func() []model.Assertion
}

// Evaluate computes the assertions of one file, in precedence order; a failure
// skips the checks below it. A declared format that no extractor reads, such as
// bam, leaves the content unchecked: FormatUnknown skipped by NoExtractor.
func Evaluate(name secret.Name, res facts.Result, exp Expected, declared string, withHashes bool) []model.Assertion {
	wantContainer, wantContent := format.FromName(name)
	if format.Known(declared) {
		if v, _ := format.Lookup(declared); v.Compressed() {
			wantContainer = declared
		} else {
			wantContent = declared
		}
	}
	var out []model.Assertion
	if fsaccess.HasSuffix(name.Raw, partialSuffix) {
		out = append(out, newAssertion(diagnoses.InputPartial, false, diagnoses.Values{Declared: "a finished download", Observed: partialSuffix}))
	}
	if exp.Lock != nil {
		out = append(out, lockedBytes(*exp.Lock, res))
	}
	integrity := integrityStage(res, exp, withHashes)
	stages := []stage{
		{ids: []string{diagnoses.HTMLBody, diagnoses.MagicMismatch}, run: func() []model.Assertion {
			return magicStage(res, wantContainer, declared, wholeFileConfirmedBy(slices.Concat(out, integrity)))
		}},
		{ids: []string{diagnoses.ChecksumMismatch, diagnoses.SizeMismatch}, run: func() []model.Assertion { return integrity }},
		{ids: []string{diagnoses.StructureInvalid, diagnoses.SequenceNameRepeated, diagnoses.BGZFEOFMissing, diagnoses.FinalNewlineMissing, diagnoses.TrailingBlankLines}, run: func() []model.Assertion {
			return structureStage(name, res, declared, wholeFileConfirmedBy(out))
		}},
		{ids: []string{diagnoses.FormatUnknown, diagnoses.FormatDeclared}, run: func() []model.Assertion { return formatStage(res, declared) }},
		{ids: []string{diagnoses.CountMismatch}, run: func() []model.Assertion { return countStage(res, exp) }},
		{ids: []string{diagnoses.ExtensionMismatch}, run: func() []model.Assertion { return extensionStage(res, wantContainer, wantContent) }},
	}
	for _, st := range stages {
		if by := failedAtOrAbove(out, model.Blocking); by != "" {
			out = append(out, skipped(st.ids, by)...)
			continue
		}
		out = append(out, st.run()...)
	}
	return out
}

func magicStage(res facts.Result, wantContainer, declared, confirmedBy string) []model.Assertion {
	if res.Content == format.ContentHTML && declared != format.ContentHTML {
		return []model.Assertion{newAssertion(diagnoses.HTMLBody, false, diagnoses.Values{Declared: wantContainer, Observed: "html"})}
	}
	out := []model.Assertion{newAssertion(diagnoses.HTMLBody, true, diagnoses.Values{Declared: "data", Observed: "data"})}
	if wantContainer == format.ContainerNone {
		return out
	}
	observed, passed := res.Container, true
	if res.Container == format.ContainerNone {
		observed, passed = "no gzip magic bytes (1f 8b) at the start", false
		if confirmedBy != diagnoses.SizeMismatch {
			observed, passed = settled(observed, confirmedBy)
		}
	}
	return append(out, newAssertion(diagnoses.MagicMismatch, passed, diagnoses.Values{Declared: wantContainer, Observed: observed}))
}

func integrityStage(res facts.Result, exp Expected, withHashes bool) []model.Assertion {
	var out []model.Assertion
	check := func(algorithm, want, got string) {
		if want == "" {
			return
		}
		want = strings.ToLower(want)
		out = append(out, newAssertion(diagnoses.ChecksumMismatch, want == got, diagnoses.Values{Declared: want, Observed: got, Detail: algorithm}))
	}
	if withHashes {
		check("MD5", exp.MD5, res.MD5Hex())
		check("SHA-256", exp.SHA256, res.SHA256Hex())
		check("BSD sum", exp.BSDSum, res.BSDSum())
		check("BLAKE3", exp.BLAKE3, res.RootHex())
	}
	if exp.Size != nil {
		out = append(out, newAssertion(diagnoses.SizeMismatch, *exp.Size == res.Size, diagnoses.Values{
			Declared: fmt.Sprint(*exp.Size), Observed: fmt.Sprint(res.Size)}))
	}
	return out
}

type structureFact struct {
	Format         string `json:"format"`
	Valid          bool   `json:"valid"`
	Reason         string `json:"reason"`
	Offset         int64  `json:"offset"`
	Blank          int64  `json:"trailing_blank_lines"`
	NoFinalNewline bool   `json:"no_final_newline,omitempty"`
	Ended          bool   `json:"ended,omitempty"`
	EOFBlock       *bool  `json:"eof_block,omitempty"`
}

func (s *structureFact) endsWhole() bool {
	return s != nil && (s.EOFBlock == nil || *s.EOFBlock)
}

func (s *structureFact) verdict(whole bool) (valid bool, observed string) {
	switch {
	case !s.Valid:
		return false, fmt.Sprintf("%s (at byte %d)", s.Reason, s.Offset)
	case s.NoFinalNewline && !s.Ended && s.Format != format.ContentFastq && !whole:
		return false, "the last line has no line break, as in a file cut short"
	}
	return true, "valid"
}

func structureFacts(res facts.Result) (container, content *structureFact) {
	for _, f := range res.Facts {
		if f.Kind != "structure" {
			continue
		}
		var s structureFact
		if json.Unmarshal(f.Value, &s) != nil {
			continue
		}
		if v, ok := format.Lookup(s.Format); ok && v.Compressed() {
			container = &s
		} else {
			content = &s
		}
	}
	return container, content
}

func wholeFileConfirmedBy(as []model.Assertion) string {
	for _, a := range as {
		if a.Passed && !a.Skipped && (a.ID == diagnoses.ChecksumMismatch || a.ID == diagnoses.SizeMismatch || a.ID == diagnoses.LockMismatch) {
			return a.ID
		}
	}
	return ""
}

func settled(observed, confirmedBy string) (string, bool) {
	switch confirmedBy {
	case diagnoses.ChecksumMismatch:
		return observed + "; the whole file matches its checksum", true
	case diagnoses.LockMismatch:
		return observed + "; the file is the one the lock pins", true
	case diagnoses.SizeMismatch:
		return observed + "; the file has the declared size", true
	}
	return observed, false
}

func eofBlockAssertion(present bool, confirmedBy string) model.Assertion {
	observed, passed := "present", true
	if !present {
		observed, passed = settled("absent", confirmedBy)
	}
	return newAssertion(diagnoses.BGZFEOFMissing, passed, diagnoses.Values{Declared: "end-of-file block", Observed: observed})
}

func quoted(from secret.Name, text string) string {
	if from.Restricted() && text != "" {
		return "[REDACTED]"
	}
	return text
}

func structureStage(file secret.Name, res facts.Result, declared, confirmedBy string) []model.Assertion {
	container, content := structureFacts(res)
	if format.Unread(declared) {
		content = nil
	}
	whole := confirmedBy != "" || container.endsWhole()
	var out []model.Assertion
	for _, s := range []*structureFact{container, content} {
		if s == nil {
			continue
		}
		valid, observed := s.verdict(whole)
		out = append(out, newAssertion(diagnoses.StructureInvalid, valid, diagnoses.Values{Declared: "valid", Observed: observed, Detail: s.Format}))
		if !valid {
			return out
		}
	}
	if content != nil && content.Format == format.ContentFasta {
		name := repeatedName(res)
		out = append(out, newAssertion(diagnoses.SequenceNameRepeated, name == "", diagnoses.Values{Declared: "each name once", Observed: quoted(file, name)}))
	}
	if container != nil && container.EOFBlock != nil {
		out = append(out, eofBlockAssertion(*container.EOFBlock, confirmedBy))
	}
	if content != nil && !content.Ended {
		observed := "present"
		if content.NoFinalNewline {
			observed = "absent"
		}
		out = append(out, newAssertion(diagnoses.FinalNewlineMissing, !content.NoFinalNewline, diagnoses.Values{Declared: "a line break at the end", Observed: observed}))
	}
	if content != nil && content.Format == format.ContentFastq {
		out = append(out, newAssertion(diagnoses.TrailingBlankLines, content.Blank == 0, diagnoses.Values{
			Declared: "0", Observed: fmt.Sprint(content.Blank)}))
	}
	return out
}

func repeatedName(res facts.Result) string {
	var names struct {
		Repeated string `json:"repeated"`
	}
	if f, ok := res.Fact("seq_names"); !ok || json.Unmarshal(f.Value, &names) != nil {
		return ""
	}
	return names.Repeated
}

func commonMistake(content string) (id, label string, mistaken bool) {
	switch content {
	case format.ContentSRA:
		return diagnoses.InputSRA, "SRA", true
	case format.ContentSAM:
		return diagnoses.InputAlignment, "SAM", true
	case format.ContentBAM:
		return diagnoses.InputAlignment, "BAM", true
	case format.ContentCRAM:
		return diagnoses.InputAlignment, "CRAM", true
	case format.ContentZIP:
		return diagnoses.InputArchive, "ZIP", true
	}
	return "", "", false
}

func unreadStage(res facts.Result, declared string) []model.Assertion {
	_, _, recognised := commonMistake(declared)
	switch {
	case res.Size == 0:
		return []model.Assertion{newAssertion(diagnoses.FormatUnknown, false, diagnoses.Values{Observed: "empty"})}
	case recognised && res.Content != declared:
		return []model.Assertion{newAssertion(diagnoses.FormatDeclared, false, diagnoses.Values{Declared: declared, Observed: res.Content})}
	}
	return skipped([]string{diagnoses.FormatUnknown}, NoExtractor)
}

func formatStage(res facts.Result, declared string) []model.Assertion {
	if format.Unread(declared) {
		return unreadStage(res, declared)
	}
	var out []model.Assertion
	if id, label, mistaken := commonMistake(res.Content); mistaken {
		out = append(out, newAssertion(id, false, diagnoses.Values{Observed: label}))
	} else if res.Content == format.ContentUnknown {
		out = append(out, newAssertion(diagnoses.FormatUnknown, false, diagnoses.Values{Observed: res.Content}))
	} else {
		out = append(out, newAssertion(diagnoses.FormatUnknown, true, diagnoses.Values{Observed: res.Content}))
	}
	if declared != "" && format.Known(declared) {
		v, _ := format.Lookup(declared)
		observed := res.Content
		if v.Compressed() {
			observed = res.Container
		}
		out = append(out, newAssertion(diagnoses.FormatDeclared, observed == declared, diagnoses.Values{Declared: declared, Observed: observed}))
	}
	return out
}

type recordsFact struct {
	Records  int64         `json:"records"`
	Bases    int64         `json:"bases"`
	Lengths  map[int]int64 `json:"length_histogram"`
	Overflow int64         `json:"length_overflow"`
}

func recordsOf(res facts.Result) (recordsFact, bool) {
	f, ok := res.Fact("records")
	if !ok {
		return recordsFact{}, false
	}
	var r recordsFact
	return r, json.Unmarshal(f.Value, &r) == nil
}

func countStage(res facts.Result, exp Expected) []model.Assertion {
	var out []model.Assertion
	rec, ok := recordsOf(res)
	check := func(label string, want *int64, got int64) {
		if want == nil {
			return
		}
		observed := fmt.Sprint(got)
		if !ok {
			observed = "0 (no records read)"
		}
		out = append(out, newAssertion(diagnoses.CountMismatch, ok && *want == got, diagnoses.Values{
			Declared: fmt.Sprint(*want), Observed: observed, Detail: label}))
	}
	check("reads", exp.Reads, rec.Records)
	check("bases", exp.Bases, rec.Bases)
	return out
}

func describe(container, content string) string {
	switch {
	case container == format.ContainerNone && content == "":
		return "not compressed"
	case content == "" || content == format.ContentUnknown:
		return container
	case container == format.ContainerNone:
		return content
	}
	return content + " in " + container
}

func extensionStage(res facts.Result, wantContainer, wantContent string) []model.Assertion {
	if wantContainer == format.ContainerNone && wantContent == "" {
		return nil
	}
	observedContent := res.Content
	if wantContent == "" {
		observedContent = ""
	}
	observedContainer := res.Container
	if wantContainer == format.ContainerGzip && observedContainer == format.ContainerBgzf {
		observedContainer = format.ContainerGzip
	}
	want := describe(wantContainer, wantContent)
	got := describe(observedContainer, observedContent)
	return []model.Assertion{newAssertion(diagnoses.ExtensionMismatch, want == got, diagnoses.Values{Declared: want, Observed: got})}
}
