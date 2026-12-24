// Package csvtable reads a CSV that a person made in a spreadsheet program:
// a header, then one line for each item, numbered as an editor shows them.
package csvtable

import (
	"bufio"
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
)

var (
	utf8BOM  = []byte{0xEF, 0xBB, 0xBF}
	zipMagic = []byte("PK\x03\x04")
	oleMagic = []byte{0xD0, 0xCF, 0x11, 0xE0, 0xA1, 0xB1, 0x1A, 0xE1}
)

// Error is a problem of the table. Line is 1-based, or 0 when the problem has
// none. It never carries the content of a field.
type Error struct {
	Line   int
	Reason string
}

func (e *Error) Error() string {
	if e.Line == 0 {
		return e.Reason
	}
	return fmt.Sprintf("line %d: %s", e.Line, e.Reason)
}

type Table struct {
	csv     *csv.Reader
	columns []string
}

// Row is one line below the header, which is line 1.
type Row struct {
	Line    int
	columns []string
	fields  []string
}

// Field is the value under a column, without the spaces around it, and empty
// when the table has no such column.
func (r Row) Field(column string) string {
	i := slices.Index(r.columns, column)
	if i < 0 {
		return ""
	}
	return strings.TrimSpace(r.fields[i])
}

// Open reads the header and nothing else, so a file that is no such table is
// refused by its first line.
func Open(r io.Reader) (*Table, error) {
	br := bufio.NewReader(r)
	if head, err := br.Peek(len(utf8BOM)); err == nil && bytes.Equal(head, utf8BOM) {
		if _, err := br.Discard(len(utf8BOM)); err != nil {
			return nil, err
		}
	}
	head, _ := br.Peek(len(oleMagic))
	if bytes.HasPrefix(head, zipMagic) || bytes.HasPrefix(head, oleMagic) {
		return nil, &Error{Reason: "this is a spreadsheet (.xlsx, .xls or .ods), not a CSV file: in your spreadsheet program choose Save As, CSV, and give that file"}
	}
	t := &Table{csv: csv.NewReader(br)}
	t.csv.TrimLeadingSpace = true
	header, err := t.csv.Read()
	if errors.Is(err, io.EOF) {
		return nil, &Error{Reason: "the file is empty"}
	}
	if err != nil {
		return nil, failure(err)
	}
	for _, h := range header {
		h = strings.TrimSpace(h)
		if slices.Contains(t.columns, h) {
			return nil, &Error{Line: 1, Reason: fmt.Sprintf("the column %q appears twice", h)}
		}
		t.columns = append(t.columns, h)
	}
	return t, nil
}

func (t *Table) Columns() []string { return slices.Clone(t.columns) }

// Next returns the next row, and io.EOF after the last one.
func (t *Table) Next() (Row, error) {
	fields, err := t.csv.Read()
	if errors.Is(err, io.EOF) {
		return Row{}, io.EOF
	}
	if err != nil {
		return Row{}, failure(err)
	}
	line, _ := t.csv.FieldPos(0)
	return Row{Line: line, columns: t.columns, fields: fields}, nil
}

func failure(err error) error {
	var parse *csv.ParseError
	if errors.As(err, &parse) {
		return &Error{Line: parse.StartLine, Reason: "malformed CSV: " + parse.Err.Error()}
	}
	return err
}
