package text

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/colligo-go/colligo/internal/diagnoses"
	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/internal/render/format"
	"github.com/colligo-go/colligo/internal/render/theme"
	"github.com/colligo-go/colligo/internal/verifier"
	"github.com/colligo-go/colligo/model"
)

var (
	runAccession = regexp.MustCompile(`^([EDS]RR[0-9]+)`)
	encodeFile   = regexp.MustCompile(`^ENCFF[0-9]{3}[A-Z]{3}`)
)

var friendly = map[string]string{
	diagnoses.CountMismatch:        "base count",
	diagnoses.ReadCountUnexplained: "read count",
	diagnoses.LayoutMismatch:       "library layout",
	diagnoses.SourceStatus:         "run status",
}

type checkedLine struct {
	ok   bool
	text string
}

func checkedBlock(v *view) []string {
	checked, notChecked := v.checkedLines(), v.notCheckedLines()
	var lines []string
	if len(checked) > 0 {
		lines = append(lines, v.theme.Apply(theme.Strong, "Checked"))
		for _, c := range checked {
			mark := v.theme.Apply(theme.Good, v.theme.Verified)
			if !c.ok {
				mark = v.theme.Apply(theme.Bad, v.theme.Failed)
			}
			lines = append(lines, v.bulleted(mark, c.text)...)
		}
	}
	if len(notChecked) > 0 {
		if len(lines) > 0 {
			lines = append(lines, "")
		}
		lines = append(lines, v.theme.Apply(theme.Strong, "Not checked"))
		for _, n := range notChecked {
			lines = append(lines, v.bulleted(v.theme.Apply(theme.Dim, v.theme.NotChecked), n)...)
		}
	}
	return lines
}

func (v *view) tally(ids ...string) (evaluated, passed int) {
	return tallyOf(v.report.Files, ids...)
}

func tallyOf(files []*verifier.FileReport, ids ...string) (evaluated, passed int) {
	for _, f := range files {
		seen, ok := false, true
		for _, a := range f.Assertions {
			for _, id := range ids {
				if a.ID == id && !a.Skipped {
					seen, ok = true, ok && a.Passed
				}
			}
		}
		if seen {
			evaluated++
			if ok {
				passed++
			}
		}
	}
	return evaluated, passed
}

func (v *view) tallyRuns(id string) (evaluated, passed int) {
	for _, rv := range v.runs {
		for _, a := range rv.run.Assertions {
			if a.ID == id && !a.Skipped {
				evaluated++
				if a.Passed {
					passed++
				}
			}
		}
	}
	return evaluated, passed
}

func line(passed, evaluated int, singular, plural, whenAll, otherwise string) checkedLine {
	count := format.Plural(evaluated, singular, plural)
	if passed == evaluated {
		return checkedLine{true, fmt.Sprintf(whenAll, count)}
	}
	return checkedLine{false, fmt.Sprintf("%s: %d of %s pass", otherwise, passed, count)}
}

func (v *view) checkedLines() []checkedLine {
	var lines []checkedLine
	if v.report.Quick {
		return lines
	}
	if n, ok := v.tally(diagnoses.LockMismatch); n > 0 {
		lines = append(lines, line(ok, n, "file", "files", "the bytes of %s are the ones the lock pins", "the bytes against the ones the lock pins"))
	}
	if n, ok := v.tally(diagnoses.LockFieldMismatch); n > 0 {
		lines = append(lines, line(ok, n, "file", "files", "what the lock says of %s is what the content says", "what the lock says against what the content says"))
	}
	if n, ok := tallyOf(v.withContentRead(), diagnoses.StructureInvalid); n > 0 {
		lines = append(lines, line(ok, n, "file", "files", "format and structure of %s", "format and structure"))
	}
	if n, ok := v.tally(diagnoses.ChecksumMismatch, diagnoses.SizeMismatch); n > 0 {
		whenAll, otherwise := "checksum and size of %s match the declared values", "checksum and size against the declared values"
		switch {
		case v.report.Source != nil:
			whenAll = "MD5 and size of %s match what " + v.sourceLabel() + " published"
			otherwise = "MD5 and size against what " + v.sourceLabel() + " published"
		case v.report.FromMD5List:
			whenAll, otherwise = "the MD5 of %s is the one that the list gives", "the MD5 against the one that the list gives"
		}
		lines = append(lines, line(ok, n, "file", "files", whenAll, otherwise))
	}
	if n, ok := v.tally(diagnoses.PairCount, diagnoses.PairIDs, diagnoses.PairOrder, diagnoses.PairSameReads); n > 0 {
		agree := "read count, read names and read order, and hold different reads"
		switch {
		case len(v.skippedBy(diagnoses.PairOrder, verifier.NoReadOrder)) > 0:
			agree = "read count and read names"
		case len(v.skippedBy(diagnoses.PairSameReads, verifier.NoReadOrder)) > 0:
			agree = "read count, read names and read order"
		}
		lines = append(lines, line(ok, n, "file", "files", "the mates among %s agree in "+agree, "the mates agree in "+agree))
	}
	if v.report.Source != nil {
		label := v.sourceLabel()
		if n, ok := v.tallyRuns(diagnoses.SourceStatus); n > 0 {
			lines = append(lines, line(ok, n, "run", "runs", label+" lists %s as public", label+" lists the run as public"))
		}
		if n, ok := v.tallyRuns(diagnoses.CountMismatch); n > 0 {
			counted := v.countedOfRuns()
			lines = append(lines, line(ok, n, "run", "runs", "the "+counted+" of %s match what "+label+" declares", counted+" against what "+label+" declares"))
		}
		if n, ok := v.tallyRuns(diagnoses.ReadCountUnexplained); n > 0 {
			lines = append(lines, line(ok, n, "run", "runs", "the read count of %s matches a reading seen in real runs", "read count against the readings seen in real runs"))
		}
	}
	return lines
}

func (v *view) countedOfRuns() string {
	for _, rv := range v.runs {
		if rv.run.Declared.BaseCount != nil {
			return "bases"
		}
	}
	return "reads"
}

func (v *view) notCheckedLines() []string {
	var lines []string
	r := v.report
	if r.Source == nil && !r.FromSamplesheet {
		lines = append(lines, "comparison with a source: not made; Colligo queries the network only when asked")
		lines = append(lines, v.sourceHints()...)
	}
	if r.FromLock {
		lines = append(lines, "files the lock does not list: colligo does not look for them")
	}
	if r.FromMD5List {
		unnamed := v.skippedBy(diagnoses.ChecksumMismatch, verifier.NotListed)
		if len(unnamed) > 0 {
			lines = append(lines, "the MD5 of "+namesOf(unnamed)+": the list does not name "+pronoun(len(unnamed)))
		}
		switch {
		case r.ListedElsewhere > 0:
			lines = append(lines, format.Plural(r.ListedElsewhere, "other file", "other files")+" of the list: not among the files given to colligo")
		case len(unnamed) == 0:
			lines = append(lines, "files the list does not name: colligo does not look for them")
		}
	}
	if n := len(v.skippedBy(diagnoses.FormatUnknown, verifier.NoExtractor)); n > 0 {
		lines = append(lines, fmt.Sprintf("the content of %s: colligo does not read the format, so only the hashes are taken", format.Plural(n, "file", "files")))
	}
	if n := len(v.skippedBy(diagnoses.LockFieldMismatch, verifier.NotDerived)); n > 0 {
		lines = append(lines, fmt.Sprintf("%s of %s: the lock says it, and this colligo cannot tell it from the content", strings.Join(v.labelsNotDerived(), ", "), format.Plural(n, "file", "files")))
	}
	if r.Source == nil && r.FromSamplesheet {
		lines = append(lines, "comparison with a source: not made; a samplesheet declares which files belong together, not their content")
	}
	if r.Quick {
		lines = append(lines, "the content: a quick check reads only the start, the tail and the magic bytes")
	}
	extracted := 0
	for _, rv := range v.runs {
		for j, rf := range rv.run.Files {
			if rf.Local == nil || rv.files[j] == nil || rf.LinkedBy != verifier.LinkedByName {
				continue
			}
			local := fsaccess.KeyOf(rf.Local.Base().Raw)
			if local != fsaccess.KeyOf(rf.Name.Base().Raw) && local != fsaccess.KeyOf(rf.SourceName.Raw) {
				extracted++
			}
		}
	}
	if n := len(v.skippedBy(diagnoses.PairOrder, verifier.NoReadOrder)); n > 0 {
		lines = append(lines, fmt.Sprintf("the order of the reads in %s: not compared, the facts come from an extractor older than fastq-5", format.Plural(n, "mate", "mates")))
	} else if n := len(v.skippedBy(diagnoses.PairSameReads, verifier.NoReadOrder)); n > 0 {
		lines = append(lines, fmt.Sprintf("whether %s hold different reads: not compared, the facts come from an extractor older than fastq-6", format.Plural(n, "mate", "mates")))
	}
	if copies := v.skippedBy(diagnoses.PairOrder, verifier.MateRepeated); len(copies) > 0 {
		lines = append(lines, fmt.Sprintf("whether the mates match in %s: a mate is there in more than one copy, so no pair is certain; keep or name one copy of each", namesOf(copies)))
	}
	if extracted > 0 {
		lines = append(lines, fmt.Sprintf("MD5 and size of %s: not the published .gz, so they cannot match its MD5", format.Plural(extracted, "extracted file", "extracted files")))
	}
	for _, rv := range v.runs {
		for _, a := range rv.run.Assertions {
			if !a.Skipped {
				continue
			}
			what := friendly[a.ID]
			if what == "" {
				what = a.ID
			}
			switch a.SkippedBy {
			case verifier.NotDeclared:
				lines = append(lines, fmt.Sprintf("%s of run %s: %s does not declare it", what, rv.run.Accession, v.sourceLabel()))
			case verifier.NoFilesListed:
				lines = append(lines, fmt.Sprintf("%s of run %s: %s lists no file for the run", what, rv.run.Accession, v.sourceLabel()))
			case verifier.NoPair:
				lines = append(lines, fmt.Sprintf("%s of run %s: %s declares it paired, and its files form no confirmed pair", what, rv.run.Accession, v.sourceLabel()))
			default:
				lines = append(lines, fmt.Sprintf("%s of run %s: skipped, because %s failed", what, rv.run.Accession, a.SkippedBy))
			}
		}
	}
	return lines
}

func (v *view) skippedBy(id, reason string) []string {
	var names []string
	for _, f := range v.report.Files {
		if _, skipped := skippedIn(f, id, reason); skipped {
			names = append(names, f.Name.Base().String())
		}
	}
	return names
}

func skippedIn(f *verifier.FileReport, id, reason string) (model.Assertion, bool) {
	for _, a := range f.Assertions {
		if a.ID == id && a.Skipped && a.SkippedBy == reason {
			return a, true
		}
	}
	return model.Assertion{}, false
}

func (v *view) withContentRead() []*verifier.FileReport {
	return slices.DeleteFunc(slices.Clone(v.report.Files), func(f *verifier.FileReport) bool {
		_, unread := skippedIn(f, diagnoses.FormatUnknown, verifier.NoExtractor)
		return unread
	})
}

func (v *view) labelsNotDerived() []string {
	var labels []string
	for _, f := range v.report.Files {
		a, _ := skippedIn(f, diagnoses.LockFieldMismatch, verifier.NotDerived)
		for _, field := range strings.Fields(a.Declared) {
			if label, _, _ := strings.Cut(field, "="); !slices.Contains(labels, label) {
				labels = append(labels, label)
			}
		}
	}
	return labels
}

func namesOf(names []string) string {
	const shown = 3
	if len(names) <= shown {
		return strings.Join(names, ", ")
	}
	return fmt.Sprintf("%s and %s", strings.Join(names[:shown], ", "), format.Plural(len(names)-shown, "other file", "other files"))
}

func pronoun(files int) string {
	if files == 1 {
		return "it"
	}
	return "them"
}

func (v *view) sourceHints() []string {
	var accessions, hints []string
	seen := map[string]bool{}
	ofEncode := false
	for _, f := range v.report.Files {
		name := f.Name.Base().String()
		ofEncode = ofEncode || encodeFile.MatchString(name)
		if m := runAccession.FindString(name); m != "" && !seen[m] {
			seen[m] = true
			accessions = append(accessions, m)
		}
	}
	switch len(accessions) {
	case 0:
	case 1:
		hints = append(hints, fmt.Sprintf("the names look like an ENA run: add --source ena:%s to compare the files with ENA", accessions[0]))
	default:
		hints = append(hints, fmt.Sprintf("the names look like %d ENA runs (%s): add --source ena:<accession> with their study to compare them with ENA", len(accessions), strings.Join(accessions[:min(3, len(accessions))], ", ")))
	}
	if ofEncode {
		hints = append(hints, "the names look like files of ENCODE: add --source encode:<experiment> to compare them with ENCODE; the page of each file there names its experiment")
	}
	return hints
}
