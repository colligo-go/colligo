// Package text writes the report a person reads. It is built from blocks,
// each a function of the report, so a block can change from lines to a table,
// move, appear or go without touching the others.
package text

import (
	"io"
	"strings"

	"github.com/colligo-go/colligo/internal/render/theme"
	"github.com/colligo-go/colligo/internal/verifier"
)

type block func(v *view) []string

func Check(w io.Writer, r verifier.Report, o Options) error {
	v := newView(r, o)
	blocks := []block{verdictBlock, inputBlock}
	if !o.Quiet {
		blocks = append(blocks, summaryBlock, detailsBlock, passedBlock, checkedBlock, todoBlock, skippedBlock, footerBlock, explainBlock)
	}
	return write(w, v, blocks)
}

func write(w io.Writer, v *view, blocks []block) error {
	var parts [][]string
	for _, b := range blocks {
		parts = append(parts, b(v))
	}
	return Write(w, v.theme, parts...)
}

// Write writes blocks of lines with a blank line between them. Every line of
// a text report goes through it, so that nothing in a name or in a value can
// act on the terminal.
func Write(w io.Writer, t theme.Theme, blocks ...[]string) error {
	var parts []string
	for _, lines := range blocks {
		if len(lines) == 0 {
			continue
		}
		safe := make([]string, len(lines))
		for i, line := range lines {
			safe[i] = t.Printable(line)
		}
		parts = append(parts, strings.Join(safe, "\n"))
	}
	_, err := io.WriteString(w, strings.Join(parts, "\n\n")+"\n")
	return err
}
