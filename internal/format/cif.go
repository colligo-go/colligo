package format

import (
	"bytes"
	"fmt"
	"strings"
	"time"

	"github.com/colligo-go/colligo/internal/identity"
	"github.com/colligo-go/colligo/model"
)

type cifValidator struct{}

func (cifValidator) Format() string      { return ContentCIF }
func (cifValidator) Version() string     { return "cif-1" }
func (cifValidator) MagicPrefix() []byte { return nil }
func (cifValidator) Compressed() bool    { return false }
func (v cifValidator) NewExtractor() Extractor {
	return rejectBOM(ContentCIF, v.Version(), newCIFExtractor())
}

const structureModel = "Structure model"

type cifField int

const (
	noField cifField = iota
	entryID
	revisedContent
	majorRevision
	minorRevision
	revisionDate
	cifFields
)

var cifFieldOf = map[string]cifField{
	"_entry.id": entryID,
	"_pdbx_audit_revision_history.data_content_type": revisedContent,
	"_pdbx_audit_revision_history.major_revision":    majorRevision,
	"_pdbx_audit_revision_history.minor_revision":    minorRevision,
	"_pdbx_audit_revision_history.revision_date":     revisionDate,
}

type cifLoop struct {
	open    bool
	atoms   bool
	columns int64
	values  int64
	watched bool
	column  [cifFields]int64
}

type cifExtractor struct {
	lines      lineReader
	inBlock    bool
	inFrame    bool
	inText     bool
	awaiting   bool
	hasItems   bool
	loops      int64
	separated  int64
	afterBreak bool
	atBreak    bool
	ended      bool
	at         int64
	field      cifField
	loop       cifLoop
	row        [cifFields]string
	entry      identity.Entry
	atoms      int64
	bad        *problem
}

func newCIFExtractor() *cifExtractor {
	c := &cifExtractor{}
	c.lines.handle = c.line
	return c
}

func (c *cifExtractor) Write(p []byte) (int, error) {
	if c.bad == nil {
		c.lines.write(p)
	}
	return len(p), nil
}

func (c *cifExtractor) fail(format string, args ...any) {
	if c.bad == nil {
		c.bad = &problem{reason: fmt.Sprintf(format, args...), offset: c.at}
	}
}

func (c *cifExtractor) line(line []byte, length int, offset int64) {
	cut := length > len(line)
	switch {
	case c.bad != nil:
		return
	case c.inText:
		if length == 0 || line[0] != ';' {
			return
		}
		c.inText, line = false, line[1:]
	case length > 0 && line[0] == ';':
		c.at, c.atBreak, c.ended = offset, false, false
		c.value(nil)
		c.inText = true
		return
	}
	line = bytes.TrimSpace(line)
	if len(line) == 0 && !cut {
		return
	}
	c.at, c.afterBreak = offset, c.atBreak
	c.atBreak, c.ended = len(bytes.Trim(line, "#")) == 0, bytes.HasPrefix(line, []byte{'#'})
	if cut {
		c.fail("line is longer than %d bytes", maxKeptLine)
	}
	c.tokens(line)
}

func (c *cifExtractor) tokens(line []byte) {
	for i := 0; i < len(line) && c.bad == nil; {
		start := i
		switch quote := line[i]; {
		case isBlank(quote):
			i++
		case quote == '#':
			return
		case quote == '\'' || quote == '"':
			for i++; i < len(line) && (line[i] != quote || i+1 < len(line) && !isBlank(line[i+1])); {
				i++
			}
			if i == len(line) {
				c.fail("a quoted value does not end on its line")
				return
			}
			c.value(line[start+1 : i])
			i++
		default:
			for i < len(line) && !isBlank(line[i]) {
				i++
			}
			c.word(line[start:i])
		}
	}
}

func isBlank(b byte) bool { return b == ' ' || b == '\t' }

func (c *cifExtractor) word(word []byte) {
	if word[0] == '_' {
		c.tag(word)
		return
	}
	switch cifKeyword(word) {
	case "data_":
		c.settle()
		c.inBlock = true
	case "save_":
		c.settle()
		c.inFrame = len(word) > len("save_")
	case "loop_":
		c.settle()
		c.loop = cifLoop{open: true}
		if c.loops++; c.afterBreak {
			c.separated++
		}
	default:
		c.value(word)
	}
}

func cifKeyword(word []byte) string {
	if len(word) < 5 || word[4] != '_' {
		return ""
	}
	switch keyword := strings.ToLower(string(word[:5])); {
	case keyword == "data_", keyword == "save_", keyword == "loop_" && len(word) == 5:
		return keyword
	}
	return ""
}

func (c *cifExtractor) tag(word []byte) {
	if !c.inBlock {
		c.fail("an item before the first data block")
	}
	c.hasItems = true
	field := cifFieldOf[strings.ToLower(sampled(word))]
	atom := bytes.EqualFold(word, []byte("_atom_site.id")) || bytes.EqualFold(word, []byte("_atom_site_label"))
	if c.loop.open && c.loop.values == 0 {
		c.loop.columns++
		c.loop.atoms = c.loop.atoms || atom
		if field != noField {
			c.loop.watched, c.loop.column[field] = true, c.loop.columns
		}
		return
	}
	c.settle()
	if atom {
		c.atoms++
	}
	c.awaiting, c.field = true, field
}

func (c *cifExtractor) value(value []byte) {
	switch {
	case c.awaiting:
		c.awaiting = false
		c.set(c.field, value)
	case c.loop.columns > 0:
		c.loop.values++
		if c.loop.watched {
			c.watch(value)
		}
	default:
		c.fail("a value that belongs to no item")
	}
}

func (c *cifExtractor) watch(value []byte) {
	column := (c.loop.values-1)%c.loop.columns + 1
	for field, at := range c.loop.column {
		if at == column {
			c.set(cifField(field), value)
		}
	}
	if column == c.loop.columns {
		c.revised()
	}
}

func (c *cifExtractor) set(field cifField, value []byte) {
	unknown := bytes.Equal(value, []byte("?")) || bytes.Equal(value, []byte("."))
	switch {
	case field == noField || unknown:
	case field == entryID && c.entry.ID == "":
		c.entry.ID = sampled(value)
	default:
		c.row[field] = sampled(value)
	}
}

func (c *cifExtractor) revised() {
	major, minor := c.row[majorRevision], c.row[minorRevision]
	if c.row[revisedContent] == structureModel && major != "" && minor != "" {
		c.entry.Revision = major + "." + minor
		c.entry.Date = dateIn(time.DateOnly, c.row[revisionDate])
	}
	c.row = [cifFields]string{}
}

func (c *cifExtractor) settle() {
	switch {
	case c.awaiting:
		c.fail("an item has no value")
	case c.loop.open && c.loop.columns == 0:
		c.fail("a loop has no columns")
	case c.loop.open && c.loop.values%c.loop.columns != 0:
		c.fail("the last row of a loop has %d values for %d columns", c.loop.values%c.loop.columns, c.loop.columns)
	case c.loop.atoms:
		c.atoms += c.loop.values / c.loop.columns
	}
	c.loop = cifLoop{}
}

func (c *cifExtractor) end() {
	switch {
	case c.inText:
		c.fail("a text field is not closed")
	case c.loop.columns > 0 && c.loop.values == 0:
		c.fail("the last loop has no rows")
	}
	c.settle()
	switch {
	case !c.hasItems:
		c.at = 0
		c.fail("no items")
	case c.inFrame:
		c.fail("the last save frame is not closed")
	case c.separates() && !c.ended:
		c.fail("the last line is not the # that ends the other categories of the file")
	}
	c.revised()
}

func (c *cifExtractor) separates() bool { return c.loops > 1 && c.separated == c.loops }

func (c *cifExtractor) Finish() ([]model.Fact, error) {
	noFinalNewline := c.bad == nil && c.lines.unfinished()
	if noFinalNewline {
		c.lines.finish()
	}
	if c.bad == nil {
		c.end()
	}
	return entryFacts(cifValidator{}, c.bad, noFinalNewline, c.separates(), c.atoms, c.entry)
}
