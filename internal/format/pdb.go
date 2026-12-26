package format

import (
	"bytes"
	"fmt"
	"time"

	"github.com/colligo-go/colligo/internal/identity"
	"github.com/colligo-go/colligo/model"
)

type pdbValidator struct{}

func (pdbValidator) Format() string      { return ContentPDB }
func (pdbValidator) Version() string     { return "pdb-1" }
func (pdbValidator) MagicPrefix() []byte { return nil }
func (pdbValidator) Compressed() bool    { return false }
func (v pdbValidator) NewExtractor() Extractor {
	return rejectBOM(ContentPDB, v.Version(), newPDBExtractor())
}

type pdbExtractor struct {
	lines   lineReader
	entry   identity.Entry
	atoms   int64
	revised bool
	inModel bool
	last    string
	lastAt  int64
	bad     *problem
}

func newPDBExtractor() *pdbExtractor {
	p := &pdbExtractor{}
	p.lines.handle = p.line
	return p
}

func (p *pdbExtractor) Write(b []byte) (int, error) {
	if p.bad == nil {
		p.lines.write(b)
	}
	return len(b), nil
}

func (p *pdbExtractor) line(line []byte, length int, offset int64) {
	if p.bad != nil {
		return
	}
	if length > len(line) {
		p.bad = &problem{reason: fmt.Sprintf("line is longer than %d bytes", maxKeptLine), offset: offset}
		return
	}
	record := pdbRecord(line)
	if record == "" {
		return
	}
	p.last, p.lastAt = record, offset
	switch record {
	case "ATOM", "HETATM":
		if !hasCoordinates(line) {
			p.bad = &problem{reason: "an atom has no coordinates in columns 31 to 54", offset: offset}
		}
		p.atoms++
	case "MODEL":
		p.inModel = true
	case "ENDMDL":
		p.inModel = false
	case "HEADER":
		p.entry.ID = columns(line, 63, 66)
	case "REVDAT":
		if !p.revised {
			p.revised, p.entry.Date = true, dateIn("02-Jan-06", columns(line, 14, 22))
		}
	}
}

func pdbRecord(line []byte) string {
	name, _, _ := bytes.Cut(line[:min(len(line), 6)], []byte{' '})
	return string(name)
}

func columns(line []byte, first, last int) string {
	if len(line) < first {
		return ""
	}
	return string(bytes.TrimSpace(line[first-1 : min(len(line), last)]))
}

func hasCoordinates(line []byte) bool {
	return len(line) >= 54 && isDecimal(line[30:38]) && isDecimal(line[38:46]) && isDecimal(line[46:54])
}

func isDecimal(field []byte) bool {
	field = bytes.TrimSpace(field)
	if len(field) > 0 && (field[0] == '-' || field[0] == '+') {
		field = field[1:]
	}
	digits, points := 0, 0
	for _, b := range field {
		switch {
		case b >= '0' && b <= '9':
			digits++
		case b == '.':
			points++
		default:
			return false
		}
	}
	return digits > 0 && points <= 1
}

func dateIn(layout, text string) string {
	date, err := time.Parse(layout, text)
	if err != nil {
		return ""
	}
	return date.Format(time.DateOnly)
}

func (p *pdbExtractor) Finish() ([]model.Fact, error) {
	noFinalNewline := p.bad == nil && p.lines.unfinished()
	if noFinalNewline {
		p.lines.finish()
	}
	ended := p.last == "END"
	switch {
	case p.bad != nil:
	case p.atoms == 0:
		p.bad = &problem{reason: "no atoms", offset: 0}
	case !ended && (p.revised || p.inModel):
		p.bad = &problem{reason: "the last record is not END", offset: p.lastAt}
	}
	return entryFacts(pdbValidator{}, p.bad, noFinalNewline, ended, p.atoms, p.entry)
}
