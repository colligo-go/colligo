package text

import (
	"fmt"
	"io"
	"strings"

	"github.com/colligo-go/colligo/internal/manifest"
	"github.com/colligo-go/colligo/internal/render/format"
	"github.com/colligo-go/colligo/internal/render/theme"
)

type attestView struct {
	manifest.Attestation
	opts  Options
	theme theme.Theme
}

func Attest(w io.Writer, a manifest.Attestation, o Options) error {
	v := attestView{Attestation: a, opts: o, theme: o.Theme}
	blocks := [][]string{v.verdict()}
	if !o.Quiet {
		blocks = append(blocks, v.files(), v.checked(), v.footer())
	}
	return Write(w, v.theme, blocks...)
}

func (v attestView) verdict() []string {
	t := v.theme
	total := len(v.Files)
	wrong := total - v.Counts()[manifest.Conforming]
	head, role, count, not := t.Verified+" CONFORMS", theme.Good, total, ""
	files := format.Plural(total, "file", "files")
	if wrong > 0 {
		head, role, count, not = t.Failed+" DOES NOT CONFORM", theme.Bad, wrong, "not "
		files = fmt.Sprintf("%d of %s", wrong, files)
	}
	verb := "are"
	if count == 1 {
		verb = "is"
	}
	sentence := fmt.Sprintf("%s of the study %s %s %swhat its manifest lists", files, v.Manifest.StudyID, verb, not)
	if total == 0 {
		head, role = t.Failed+" NOTHING ATTESTED", theme.Bad
		sentence = fmt.Sprintf("the manifest of the study %s lists no file", v.Manifest.StudyID)
	}
	if role == theme.Bad {
		sentence = t.Apply(theme.Strong, sentence)
	}
	return []string{fmt.Sprintf("%s  %s  %s", t.Apply(role, head), sentence, t.Apply(theme.Dim, fmt.Sprintf("exit %d", v.opts.ExitCode)))}
}

func (v attestView) files() []string {
	var lines []string
	for _, f := range v.Files {
		mark, said := v.theme.Apply(theme.Bad, v.theme.Failed), f.Reason
		if f.State == manifest.Conforming {
			if !v.opts.Verbose {
				continue
			}
			mark, said = v.theme.Apply(theme.Good, v.theme.Verified), format.Size(*f.File.Size)
		}
		lines = append(lines, fmt.Sprintf("  %s %s  %s: %s", mark, f.File.Name, stateWords(f.State), said))
	}
	return lines
}

func stateWords(s manifest.State) string { return strings.ReplaceAll(string(s), "_", " ") }

func (v attestView) checked() []string {
	t, counts := v.theme, v.Counts()
	var lines []string
	if read := counts[manifest.Conforming] + counts[manifest.Diverging]; read > 0 {
		c := line(counts[manifest.Conforming], read, "file", "files", "the bytes of %s are the ones the manifest gives", "the bytes against the ones the manifest gives")
		mark := t.Apply(theme.Good, t.Verified)
		if !c.ok {
			mark = t.Apply(theme.Bad, t.Failed)
		}
		lines = append(append(lines, t.Apply(theme.Strong, "Checked")), bullet(t, v.opts.Width, mark, c.text)...)
		lines = append(lines, "")
	}
	lines = append(lines, t.Apply(theme.Strong, "Not checked"))
	not := []string{"files the manifest does not list: colligo does not look for them"}
	if out := v.leftOut(); out != "" {
		not = append(not, out)
	}
	if short := v.incomplete(); short != "" {
		not = append(not, short)
	}
	if doubted := v.doubted(); doubted != "" {
		not = append(not, doubted)
	}
	not = append(not, v.uncompared()...)
	if signalled := v.signalled(); signalled != "" {
		not = append(not, signalled)
	}
	for _, n := range not {
		lines = append(lines, bullet(t, v.opts.Width, t.Apply(theme.Dim, t.NotChecked), n)...)
	}
	return lines
}

func (v attestView) leftOut() string {
	if len(v.Manifest.LeftOut) == 0 {
		return ""
	}
	said := make([]string, len(v.Manifest.LeftOut))
	for i, l := range v.Manifest.LeftOut {
		said[i] = fmt.Sprintf("%s (%s)", l.Subject(), l.Reason)
	}
	return "what the study goes without: " + strings.Join(said, ", ")
}

func (v attestView) incomplete() string {
	if len(v.Manifest.Incomplete) == 0 {
		return ""
	}
	said := make([]string, len(v.Manifest.Incomplete))
	for i, s := range v.Manifest.Incomplete {
		said[i] = fmt.Sprintf("%s (%s)", s.Experiment, s.Reason)
	}
	return "the rest of the study, which was not complete when it wrote the manifest: " + strings.Join(said, ", ")
}

func (v attestView) doubted() string {
	counts := map[string]int{}
	var states []string
	total := 0
	for _, f := range v.Files {
		state := f.File.CustodyState
		if f.State != manifest.Conforming || state == "verified" {
			continue
		}
		if counts[state] == 0 {
			states = append(states, state)
		}
		counts[state]++
		total++
	}
	if total == 0 {
		return ""
	}
	parts := make([]string, len(states))
	for i, state := range states {
		parts[i] = fmt.Sprintf("%d %s", counts[state], state)
	}
	return fmt.Sprintf("what the study itself did not hold as verified when it wrote the manifest: %s", strings.Join(parts, ", "))
}

func (v attestView) uncompared() []string {
	counts := map[string]int{}
	for _, f := range v.Files {
		if f.State == manifest.Conforming {
			counts[f.File.SourceChecksum]++
		}
	}
	var out []string
	switch n := counts[manifest.NoChecksum]; {
	case n == 1:
		out = append(out, "what 1 file was when it left its source: the source publishes no checksum for it, so it is the file that the study downloaded, and nothing published says that it arrived whole")
	case n > 1:
		out = append(out, fmt.Sprintf("what %d files were when they left their source: the source publishes no checksum for them, so they are the files that the study downloaded, and nothing published says that they arrived whole", n))
	}
	switch n := counts[manifest.WeakChecksum]; {
	case n == 1:
		out = append(out, "what 1 file was when it left its source, but for a sum of 16 bits: the source publishes no other checksum for it, and 1 damaged file in 65,536 would match it too")
	case n > 1:
		out = append(out, fmt.Sprintf("what %d files were when they left their source, but for a sum of 16 bits each: the source publishes no other checksum for them, and 1 damaged file in 65,536 would match it too", n))
	}
	return out
}

func (v attestView) signalled() string {
	counts := map[manifest.Signal]int{}
	var signals []manifest.Signal
	for _, f := range v.Files {
		if f.State != manifest.Conforming {
			continue
		}
		for _, s := range f.File.Signals {
			if counts[s] == 0 {
				signals = append(signals, s)
			}
			counts[s]++
		}
	}
	if len(signals) == 0 {
		return ""
	}
	parts := make([]string, len(signals))
	for i, s := range signals {
		parts[i] = fmt.Sprintf("%d %s (%s)", counts[s], strings.ReplaceAll(s.Signal, "_", " "), s.Source)
	}
	return "what the study learned of its files after the pipeline, which no read of them can tell: " + strings.Join(parts, ", ")
}

func (v attestView) footer() []string {
	counts := v.Counts()
	var states []string
	for _, state := range manifest.States {
		if counts[state] > 0 {
			states = append(states, fmt.Sprintf("%d %s", counts[state], stateWords(state)))
		}
	}
	files := format.Plural(len(v.Files), "file", "files")
	if len(states) > 0 {
		files += ": " + strings.Join(states, ", ")
	}
	parts := []string{files, format.Size(v.BytesRead) + " read", "manifest of " + v.Manifest.CreatedAt}
	if v.Elapsed > 0 {
		parts = append(parts, format.Duration(v.Elapsed))
	}
	return dimmedText(v.theme, v.opts.Width, strings.Join(parts, " · "))
}
