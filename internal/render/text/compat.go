package text

import (
	"fmt"
	"io"
	"strings"

	"github.com/colligo-go/colligo/internal/compat"
	"github.com/colligo-go/colligo/internal/printable"
	"github.com/colligo-go/colligo/internal/render/format"
	"github.com/colligo-go/colligo/internal/render/theme"
	"github.com/colligo-go/colligo/internal/verifier"
)

const shownSequences = 5

type compatView struct {
	report verifier.CompatReport
	opts   Options
	theme  theme.Theme
}

// Compat writes how the coordinate systems of the files compare. A difference
// names its first sequences, or all of them with Verbose.
func Compat(w io.Writer, r verifier.CompatReport, o Options) error {
	v := &compatView{report: r, opts: o, theme: o.Theme}
	parts := [][]string{v.verdict()}
	if !o.Quiet {
		parts = append(parts, v.answers(), v.checked(), v.footer())
	}
	return Write(w, v.theme, parts...)
}

func (v *compatView) counts() map[string]int {
	counts := map[string]int{}
	for _, f := range v.report.Files {
		counts[f.Status]++
	}
	return counts
}

func (v *compatView) verdict() []string {
	counts, t := v.counts(), v.theme
	head, role, sentence := t.Verified+" COMPATIBLE", theme.Good, ""
	reference := v.report.Reference()
	switch {
	case counts[verifier.StatusUnreadable] > 0:
		head, role = t.Failed+" FAILED", theme.Bad
		sentence = format.Plural(counts[verifier.StatusUnreadable], "file", "files") + " could not be read"
	case counts[verifier.StatusIncompatible] > 0:
		head, role = t.Failed+" NOT COMPATIBLE", theme.Bad
		sentence = fmt.Sprintf("%s not on the coordinates of %s", format.Plural(counts[verifier.StatusIncompatible], "file is", "files are"), reference.Name.Base())
	case counts[verifier.StatusInvalid] > 0:
		head, role = t.Failed+" FAILED", theme.Bad
		sentence = format.Plural(counts[verifier.StatusInvalid], "file has", "files have") + " no coordinates to compare"
	default:
		sentence = fmt.Sprintf("%s the coordinates of %s", format.Plural(counts[verifier.StatusCompatible], "file fits", "files fit"), reference.Name.Base())
	}
	if role == theme.Bad {
		sentence = t.Apply(theme.Strong, sentence)
	}
	return []string{fmt.Sprintf("%s  %s  %s", t.Apply(role, head), sentence, t.Apply(theme.Dim, fmt.Sprintf("exit %d", v.opts.ExitCode)))}
}

func (v *compatView) answers() []string {
	var lines []string
	for i, f := range v.report.Files {
		if i > 0 {
			lines = append(lines, "")
		}
		lines = append(lines, v.answer(f)...)
	}
	return lines
}

func (v *compatView) answer(f *verifier.Coordinates) []string {
	t := v.theme
	symbol, role := t.Verified, theme.Good
	if f.Status != verifier.StatusCompatible && f.Status != verifier.StatusReference {
		symbol, role = t.Failed, theme.Bad
	}
	lines := []string{t.Apply(role, symbol+" "+f.Name.Base().String()) + t.Apply(theme.Dim, "  "+f.Status)}
	type row struct{ label, value string }
	var rows []row
	add := func(label, value string) { rows = append(rows, row{label, value}) }
	if f.Format != "" {
		holds := fmt.Sprintf("%s, %s", strings.ToUpper(f.Format), format.Plural(f.Sequences, "sequence", "sequences"))
		if name, ok := map[string]string{"ucsc": "named as chr1", "ensembl": "named as 1", "mixed": "some named as chr1, some as 1"}[f.Convention]; ok {
			holds += ", " + name
		}
		add("holds", holds)
	}
	if f.CoordDigest != "" {
		add("coordinates", f.CoordDigest)
	}
	if c := f.Comparison; c != nil {
		v.differences(*c, f, add)
	}
	if f.Reason != "" {
		add("problem", printable.Text(f.Reason))
	}
	width := 0
	for _, r := range rows {
		width = max(width, format.Width(r.label))
	}
	for _, r := range rows {
		lines = append(lines, labelledText(t, v.opts.Width, "  ", r.label, width, r.value)...)
	}
	return lines
}

func (v *compatView) differences(c compat.Comparison, f *verifier.Coordinates, add func(label, value string)) {
	reference := v.report.Reference().Name.Base()
	if len(c.Conflicts) > 0 {
		var parts []string
		for _, q := range c.Conflicts {
			parts = append(parts, fmt.Sprintf("%s is %d here and %d there", printable.Text(q.Label), q.Length, q.Reference))
		}
		add("lengths", fmt.Sprintf("%s in common with another length, so another assembly: %s", format.Plural(len(c.Conflicts), "sequence", "sequences"), v.some(parts, "; ")))
	}
	if len(c.OnlyInFile) > 0 {
		add("only here", v.sequences(c.OnlyInFile))
	}
	if len(c.OnlyInReference) > 0 && (!c.Compatible || v.opts.Verbose) {
		add("only there", v.sequences(c.OnlyInReference))
	}
	if c.Renamed > 0 {
		add("names", fmt.Sprintf("%d of them would match with chr put on or taken off: one file follows UCSC and GENCODE (chr1), the other Ensembl (1). Colligo never renames: take both files from one source", c.Renamed))
	}
	if c.OrderDiffers && c.Compatible {
		add("note", fmt.Sprintf("the sequences come in another order than in %s, which some tools refuse", reference))
	}
}

func (v *compatView) sequences(names []string) string {
	shown := make([]string, len(names))
	for i, n := range names {
		shown[i] = printable.Text(n)
	}
	return format.Plural(len(names), "sequence", "sequences") + ": " + v.some(shown, ", ")
}

func (v *compatView) some(items []string, separator string) string {
	if v.opts.Verbose || len(items) <= shownSequences {
		return strings.Join(items, separator)
	}
	return strings.Join(items[:shownSequences], separator) + fmt.Sprintf(" and %d more", len(items)-shownSequences)
}

func (v *compatView) checked() []string {
	if v.counts()[verifier.StatusCompatible]+v.counts()[verifier.StatusIncompatible] == 0 {
		return nil
	}
	compared, headers, unmeasured := 0, 0, 0
	for _, f := range v.report.Files {
		if f.HeaderOnly {
			headers++
		}
		if f.Comparison == nil {
			continue
		}
		compared++
		if f.Comparison.Unmeasured > 0 {
			unmeasured++
		}
	}
	t := v.theme
	lines := []string{t.Apply(theme.Strong, "Checked")}
	lines = append(lines, bullet(t, v.opts.Width, t.Apply(theme.Good, t.Verified), fmt.Sprintf("names of the sequences, and the lengths that both files give, of %s against %s", format.Plural(compared, "file", "files"), v.report.Reference().Name.Base()))...)
	lines = append(lines, "", t.Apply(theme.Strong, "Not checked"))
	not := []string{"the bases: two files on the same coordinates may still differ in sequence, which colligo identify tells of a FASTA"}
	if unmeasured > 0 {
		not = append(not, "every length of "+format.Plural(unmeasured, "file", "files")+": where a file only names a sequence, another assembly with the same names is not seen")
	}
	if headers > 0 {
		not = append(not, "the content of "+format.Plural(headers, "file", "files")+", of which only the header was read")
	}
	for _, n := range not {
		lines = append(lines, bullet(t, v.opts.Width, t.Apply(theme.Dim, t.NotChecked), n)...)
	}
	return lines
}

func (v *compatView) footer() []string {
	counts := v.counts()
	parts := []string{format.Plural(len(v.report.Files), "file", "files")}
	for _, status := range []string{verifier.StatusCompatible, verifier.StatusIncompatible, verifier.StatusInvalid, verifier.StatusUnreadable} {
		if counts[status] > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", counts[status], status))
		}
	}
	summary := strings.Join(parts, ", ")
	if v.report.Elapsed > 0 {
		summary += " · " + format.Duration(v.report.Elapsed)
	}
	return dimmedText(v.theme, v.opts.Width, summary)
}
