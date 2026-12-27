package config

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

type kind int

const (
	kindString kind = iota + 1
	kindInt
	kindBool
	kindStrings
)

func (k kind) String() string {
	switch k {
	case kindString:
		return "a string"
	case kindInt:
		return "an integer"
	case kindBool:
		return "true or false"
	default:
		return "an array of strings"
	}
}

type value struct {
	kind kind
	text string
	num  int64
	flag bool
	list []string
	line int
}

type table struct {
	header string
	line   int
	keys   map[string]value
}

type document struct {
	tables map[string]*table
	order  []string
}

// SyntaxError is a configuration that is not in the subset of TOML that
// Colligo reads (SPEC §14), with the line where it stops being so.
type SyntaxError struct {
	Line   int
	Reason string
}

func (e *SyntaxError) Error() string {
	return fmt.Sprintf("configuration line %d: %s", e.Line, e.Reason)
}

type parser struct {
	src  string
	pos  int
	line int
}

func parseDocument(src []byte) (*document, error) {
	if !utf8.Valid(src) {
		return nil, &SyntaxError{Line: firstInvalidLine(src), Reason: "not UTF-8"}
	}
	p := &parser{src: strings.TrimPrefix(string(src), "\ufeff"), line: 1}
	doc := &document{tables: map[string]*table{}}
	var current *table
	for {
		p.skipBlank()
		if p.pos >= len(p.src) {
			return doc, nil
		}
		if p.src[p.pos] == '[' {
			t, err := p.header()
			if err != nil {
				return nil, err
			}
			if earlier, ok := doc.tables[t.header]; ok {
				return nil, &SyntaxError{Line: t.line, Reason: fmt.Sprintf("section [%s] already appeared on line %d", t.header, earlier.line)}
			}
			doc.tables[t.header] = t
			doc.order = append(doc.order, t.header)
			current = t
			continue
		}
		line := p.line
		key, err := p.bareKey()
		if err != nil {
			return nil, err
		}
		p.skipSpaces()
		if !p.consume('=') {
			return nil, p.fail("expected key = value")
		}
		p.skipSpaces()
		v, err := p.value()
		if err != nil {
			return nil, err
		}
		v.line = line
		if err := p.endOfLine(); err != nil {
			return nil, err
		}
		if current == nil {
			return nil, &SyntaxError{Line: line, Reason: fmt.Sprintf("key %s is outside a section", key)}
		}
		if earlier, ok := current.keys[key]; ok {
			return nil, &SyntaxError{Line: line, Reason: fmt.Sprintf("key %s already set on line %d", key, earlier.line)}
		}
		current.keys[key] = v
	}
}

func firstInvalidLine(src []byte) int {
	line := 1
	for len(src) > 0 {
		r, size := utf8.DecodeRune(src)
		if r == utf8.RuneError && size <= 1 {
			return line
		}
		if r == '\n' {
			line++
		}
		src = src[size:]
	}
	return line
}

func (p *parser) fail(format string, args ...any) error {
	return &SyntaxError{Line: p.line, Reason: fmt.Sprintf(format, args...)}
}

func (p *parser) consume(c byte) bool {
	if p.pos < len(p.src) && p.src[p.pos] == c {
		p.pos++
		return true
	}
	return false
}

func (p *parser) skipSpaces() {
	for p.pos < len(p.src) && (p.src[p.pos] == ' ' || p.src[p.pos] == '\t') {
		p.pos++
	}
}

func (p *parser) skipComment() {
	if p.pos < len(p.src) && p.src[p.pos] == '#' {
		for p.pos < len(p.src) && p.src[p.pos] != '\n' {
			p.pos++
		}
	}
}

func (p *parser) newline() bool {
	if strings.HasPrefix(p.src[p.pos:], "\r\n") {
		p.pos += 2
	} else if !p.consume('\n') {
		return false
	}
	p.line++
	return true
}

func (p *parser) skipBlank() {
	for {
		p.skipSpaces()
		p.skipComment()
		if !p.newline() {
			return
		}
	}
}

func (p *parser) endOfLine() error {
	p.skipSpaces()
	p.skipComment()
	if p.pos >= len(p.src) || p.newline() {
		return nil
	}
	return p.fail("unexpected text at the end of the line")
}

func bareKeyByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-'
}

func (p *parser) bareKey() (string, error) {
	start := p.pos
	for p.pos < len(p.src) && bareKeyByte(p.src[p.pos]) {
		p.pos++
	}
	if p.pos == start {
		return "", p.fail("expected key = value, with no quotes around the key")
	}
	if p.pos < len(p.src) && p.src[p.pos] == '.' {
		return "", p.fail("dotted keys are not supported: write a section")
	}
	return p.src[start:p.pos], nil
}

func (p *parser) header() (*table, error) {
	line := p.line
	p.pos++
	if p.consume('[') {
		return nil, p.fail("arrays of tables ([[...]]) are not supported")
	}
	p.skipSpaces()
	var parts []string
	for {
		name := p.bareKeyPart
		if slices.Equal(parts, []string{"experiments"}) && strings.HasPrefix(p.src[p.pos:], `"`) {
			name = p.accessionInQuotes
		}
		part, err := name()
		if err != nil {
			return nil, err
		}
		parts = append(parts, part)
		p.skipSpaces()
		if p.consume(']') {
			break
		}
		if !p.consume('.') {
			return nil, p.fail("expected ] or . in a section header")
		}
		p.skipSpaces()
	}
	if len(parts) > 2 {
		return nil, p.fail("section [%s] is nested too deep: a name with a dot goes in quotes, as in [experiments.\"4.0\"]", strings.Join(parts, "."))
	}
	if err := p.endOfLine(); err != nil {
		return nil, err
	}
	return &table{header: strings.Join(parts, "."), line: line, keys: map[string]value{}}, nil
}

func (p *parser) accessionInQuotes() (string, error) {
	accession, err := p.basicString()
	if err == nil && (!strings.Contains(accession, ".") || slices.ContainsFunc([]byte(accession), func(c byte) bool { return c != '.' && !bareKeyByte(c) })) {
		err = p.fail("only an accession with a dot goes in quotes in a section header, as in [experiments.\"4.0\"]")
	}
	return accession, err
}

func (p *parser) bareKeyPart() (string, error) {
	start := p.pos
	for p.pos < len(p.src) && bareKeyByte(p.src[p.pos]) {
		p.pos++
	}
	if p.pos == start {
		return "", p.fail("expected a bare name in a section header")
	}
	return p.src[start:p.pos], nil
}

func (p *parser) value() (value, error) {
	if p.pos >= len(p.src) {
		return value{}, p.fail("expected a value")
	}
	switch c := p.src[p.pos]; {
	case c == '"':
		s, err := p.basicString()
		return value{kind: kindString, text: s}, err
	case c == '\'':
		s, err := p.literalString()
		return value{kind: kindString, text: s}, err
	case c == '[':
		list, err := p.array()
		return value{kind: kindStrings, list: list}, err
	case strings.HasPrefix(p.src[p.pos:], "true"):
		p.pos += 4
		return value{kind: kindBool, flag: true}, p.wordEnd()
	case strings.HasPrefix(p.src[p.pos:], "false"):
		p.pos += 5
		return value{kind: kindBool}, p.wordEnd()
	case c == '-' || c == '+' || c >= '0' && c <= '9':
		n, err := p.integer()
		return value{kind: kindInt, num: n}, err
	}
	return value{}, p.unsupported()
}

func (p *parser) unsupported() error {
	return p.fail("unsupported value: only strings in quotes, decimal integers, true, false and arrays of strings")
}

func (p *parser) wordEnd() error {
	if p.pos < len(p.src) && bareKeyByte(p.src[p.pos]) {
		return p.unsupported()
	}
	return nil
}

func (p *parser) integer() (int64, error) {
	start := p.pos
	if p.src[p.pos] == '-' || p.src[p.pos] == '+' {
		p.pos++
	}
	digits := p.pos
	for p.pos < len(p.src) && p.src[p.pos] >= '0' && p.src[p.pos] <= '9' {
		p.pos++
	}
	text := p.src[start:p.pos]
	switch {
	case p.pos == digits:
		return 0, p.unsupported()
	case p.pos-digits > 1 && p.src[digits] == '0':
		return 0, p.fail("the integer has a leading zero")
	case p.pos < len(p.src) && (bareKeyByte(p.src[p.pos]) || p.src[p.pos] == '.'):
		return 0, p.unsupported()
	}
	n, err := strconv.ParseInt(text, 10, 64)
	if err != nil {
		return 0, p.fail("the integer is out of range")
	}
	return n, nil
}

func (p *parser) basicString() (string, error) {
	if strings.HasPrefix(p.src[p.pos:], `"""`) {
		return "", p.fail("multi-line strings are not supported")
	}
	p.pos++
	var b strings.Builder
	for {
		if p.pos >= len(p.src) || p.src[p.pos] == '\n' || p.src[p.pos] == '\r' {
			return "", p.fail("string is not closed on its line")
		}
		r, size := utf8.DecodeRuneInString(p.src[p.pos:])
		switch {
		case r == '"':
			p.pos++
			return b.String(), nil
		case r == '\\':
			p.pos++
			if err := p.escape(&b); err != nil {
				return "", err
			}
			continue
		case r < 0x20 && r != '\t' || r == 0x7f:
			return "", p.fail("control character %U in a string", r)
		}
		b.WriteRune(r)
		p.pos += size
	}
}

func (p *parser) escape(b *strings.Builder) error {
	if p.pos >= len(p.src) {
		return p.fail("string is not closed on its line")
	}
	c := p.src[p.pos]
	p.pos++
	switch c {
	case '"', '\\':
		b.WriteByte(c)
	case 'n':
		b.WriteByte('\n')
	case 't':
		b.WriteByte('\t')
	case 'r':
		b.WriteByte('\r')
	case 'b':
		b.WriteByte('\b')
	case 'f':
		b.WriteByte('\f')
	case 'u', 'U':
		size := 4
		if c == 'U' {
			size = 8
		}
		if p.pos+size > len(p.src) {
			return p.fail("short \\%c escape", c)
		}
		n, err := strconv.ParseUint(p.src[p.pos:p.pos+size], 16, 32)
		if err != nil || !utf8.ValidRune(rune(n)) {
			return p.fail("invalid \\%c escape", c)
		}
		b.WriteRune(rune(n))
		p.pos += size
	default:
		return p.fail("unknown escape: write a backslash twice")
	}
	return nil
}

func (p *parser) literalString() (string, error) {
	if strings.HasPrefix(p.src[p.pos:], "'''") {
		return "", p.fail("multi-line strings are not supported")
	}
	p.pos++
	start := p.pos
	for p.pos < len(p.src) {
		r, size := utf8.DecodeRuneInString(p.src[p.pos:])
		switch {
		case r == '\'':
			s := p.src[start:p.pos]
			p.pos++
			return s, nil
		case r == '\n' || r == '\r':
			return "", p.fail("string is not closed on its line")
		case r < 0x20 && r != '\t' || r == 0x7f:
			return "", p.fail("control character %U in a string", r)
		}
		p.pos += size
	}
	return "", p.fail("string is not closed on its line")
}

func (p *parser) array() ([]string, error) {
	p.pos++
	list := []string{}
	for {
		p.skipBlank()
		if p.consume(']') {
			return list, nil
		}
		if p.pos >= len(p.src) {
			return nil, p.fail("array is not closed")
		}
		var s string
		var err error
		switch p.src[p.pos] {
		case '"':
			s, err = p.basicString()
		case '\'':
			s, err = p.literalString()
		default:
			return nil, p.fail("unsupported array element: only strings in quotes")
		}
		if err != nil {
			return nil, err
		}
		list = append(list, s)
		p.skipBlank()
		if p.consume(']') {
			return list, nil
		}
		if !p.consume(',') {
			return nil, p.fail("expected , or ] in an array")
		}
	}
}
