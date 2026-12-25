package text

import (
	"fmt"
	"strings"

	"github.com/colligo-go/colligo/internal/diagnoses"
	"github.com/colligo-go/colligo/internal/render/format"
	"github.com/colligo-go/colligo/internal/render/theme"
	"github.com/colligo-go/colligo/internal/verifier"
	"github.com/colligo-go/colligo/model"
)

type verdict struct {
	symbol   string
	word     string
	role     theme.Role
	sentence string
}

func verdictBlock(v *view) []string {
	d := v.verdict()
	head := v.theme.Apply(d.role, d.symbol+" "+d.word)
	sentence := d.sentence
	if d.role == theme.Bad {
		sentence = v.theme.Apply(theme.Strong, sentence)
	}
	return []string{fmt.Sprintf("%s  %s  %s", head, sentence, v.theme.Apply(theme.Dim, v.exitNote()))}
}

func (v *view) exitNote() string {
	if v.opts.Permissive && v.worst().Rank() >= model.Blocking.Rank() && v.opts.ExitCode == verifier.ExitOK {
		return "exit 0 (--permissive)"
	}
	if v.opts.ExitCode != verifier.ExitOK && v.report.ExitCode(v.opts.Permissive) == verifier.ExitOK {
		return fmt.Sprintf("exit %d (for what is marked %s above)", v.opts.ExitCode, v.theme.Failed)
	}
	return fmt.Sprintf("exit %d", v.opts.ExitCode)
}

func (v *view) verdict() verdict {
	t := v.theme
	r := v.report
	worst := v.worst()
	switch {
	case worst.Rank() >= model.Blocking.Rank():
		return verdict{t.Failed, "FAILED", theme.Bad, v.failureSentence()}
	case r.NothingChecked():
		return verdict{t.Failed, "NOTHING CHECKED", theme.Bad, "no data file was found, so nothing is verified"}
	case r.Quick:
		return verdict{t.Advisory, "QUICK", theme.Warn, format.Plural(len(r.Files), "file", "files") + " read in part: a quick check is never verified"}
	case worst == model.Advisory:
		return verdict{t.Advisory, "ADVISORY", theme.Warn, v.successSentence() + fmt.Sprintf(", with %s", format.Plural(v.advisoryCount(), "note", "notes"))}
	case v.hasGaps():
		return verdict{t.Advisory, "VERIFIED", theme.Warn, v.successSentence() + ", with gaps: see Not checked"}
	}
	return verdict{t.Verified, "VERIFIED", theme.Good, v.successSentence()}
}

func (v *view) advisoryCount() int {
	count := 0
	groups := append([]*issueGroup{}, v.general...)
	for _, rv := range v.runs {
		groups = append(groups, rv.issues...)
	}
	for _, g := range groups {
		if g.severity == model.Advisory {
			count++
		}
	}
	return count
}

func (v *view) hasGaps() bool {
	if len(v.skippedBy(diagnoses.PairSameReads, verifier.NoReadOrder))+len(v.skippedBy(diagnoses.PairSameReads, verifier.MateRepeated))+len(v.skippedBy(diagnoses.LockFieldMismatch, verifier.NotDerived))+len(v.skippedBy(diagnoses.ChecksumMismatch, verifier.NotListed)) > 0 {
		return true
	}
	for _, rv := range v.runs {
		for _, a := range rv.run.Assertions {
			if a.Skipped && (a.SkippedBy == verifier.NotDeclared || a.SkippedBy == verifier.NoFilesListed || a.SkippedBy == verifier.NoPair) {
				return true
			}
		}
	}
	return false
}

func (v *view) sourceLabel() string {
	return strings.ToUpper(v.report.Source.ID)
}

func (v *view) successSentence() string {
	r := v.report
	switch {
	case r.Source != nil && len(r.Source.Runs) > 0:
		return v.runsSentence()
	case r.FromSamplesheet:
		return "samplesheet: " + passing(len(r.Files))
	case r.FromLock && len(r.Files) == 1:
		return "lock: 1 file is the one it pins"
	case r.FromLock:
		return fmt.Sprintf("lock: %s are the ones it pins", format.Plural(len(r.Files), "file", "files"))
	case r.FromMD5List:
		named, _ := v.tally(diagnoses.ChecksumMismatch)
		return fmt.Sprintf("list: %s the MD5 it gives", format.Plural(named, "file has", "files have"))
	}
	return passing(len(r.Files))
}

func (v *view) runsSentence() string {
	runs := v.report.Source.Runs
	empty := 0
	for _, run := range runs {
		if len(run.Files) == 0 {
			empty++
		}
	}
	label := v.sourceLabel()
	switch {
	case len(runs) == 1 && empty == 0:
		return fmt.Sprintf("%s matches %s", runs[0].Accession, label)
	case len(runs) == 1:
		return fmt.Sprintf("%s lists no file for %s", label, runs[0].Accession)
	case empty == 0:
		return fmt.Sprintf("all %d runs of %s match %s", len(runs), v.report.Source.Accession, label)
	case empty == len(runs):
		return fmt.Sprintf("%s lists no file for any of the %d runs of %s", label, len(runs), v.report.Source.Accession)
	}
	verb := "list"
	if empty == 1 {
		verb = "lists"
	}
	return fmt.Sprintf("%d of %d runs of %s match %s; %d %s no file", len(runs)-empty, len(runs), v.report.Source.Accession, label, empty, verb)
}

func (v *view) failureSentence() string {
	r := v.report
	if v.onlyUnreadable() {
		n := 0
		for _, f := range r.Files {
			if f.Status == verifier.StatusUnreadable {
				n++
			}
		}
		return format.Plural(n, "file", "files") + " could not be read: nothing is verified for " + pronoun(n)
	}
	bySource := r.Source != nil && (!r.FromSamplesheet || v.sourceComparisonFailed())
	switch {
	case bySource && len(r.Source.Runs) == 1:
		return fmt.Sprintf("%s does not match %s: do not use these files", r.Source.Runs[0].Accession, v.sourceLabel())
	case bySource && len(r.Source.Runs) > 1:
		bad := 0
		for _, rv := range v.runs {
			if rv.worst().Rank() >= model.Blocking.Rank() {
				bad++
			}
		}
		return fmt.Sprintf("%d of %d runs of %s do not match %s: do not use their files", bad, len(r.Source.Runs), r.Source.Accession, v.sourceLabel())
	case bySource:
		return fmt.Sprintf("%s does not match %s: do not use these files", r.Source.Accession, v.sourceLabel())
	}
	bad := 0
	for _, f := range r.Files {
		if f.Status == verifier.StatusInvalid || f.Status == verifier.StatusUnreadable {
			bad++
		}
	}
	prefix := ""
	switch {
	case r.FromSamplesheet:
		prefix = "samplesheet: "
	case r.FromLock:
		prefix = "lock: "
	case r.FromMD5List:
		prefix = "list: "
	}
	return fmt.Sprintf("%s%d of %s failed a check", prefix, bad, format.Plural(len(r.Files), "file", "files"))
}

func (v *view) sourceComparisonFailed() bool {
	blocks := func(as []model.Assertion) bool {
		for _, a := range as {
			if failed(a) && a.Severity.Rank() >= model.Blocking.Rank() {
				return true
			}
		}
		return false
	}
	if blocks(v.report.Source.Assertions) {
		return true
	}
	for _, run := range v.report.Source.Runs {
		if blocks(run.Assertions) {
			return true
		}
	}
	return false
}

func (v *view) onlyUnreadable() bool {
	seen := false
	groups := append([]*issueGroup{}, v.general...)
	for _, rv := range v.runs {
		groups = append(groups, rv.issues...)
	}
	for _, g := range groups {
		if g.severity.Rank() < model.Blocking.Rank() {
			continue
		}
		if g.id != diagnoses.ReadFailed {
			return false
		}
		seen = true
	}
	return seen && v.report.Source == nil
}

func passing(files int) string {
	if files == 1 {
		return "1 file passes every check run"
	}
	return fmt.Sprintf("%s pass every check run", format.Plural(files, "file", "files"))
}
