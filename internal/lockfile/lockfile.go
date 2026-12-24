// Package lockfile reads and writes colligo.lock: one line for each file an
// analysis pins, kept in version control beside the analysis (SPEC §13).
package lockfile

import (
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/colligo-go/colligo/secret"
)

const (
	SchemaVersion = 1
	FileName      = "colligo.lock"
)

var versionLine = fmt.Sprintf("%s%d", header, SchemaVersion)

// Entry is what a lock pins of one file. Name is relative to the lock. Reads
// and Bases are nil when the file has no FASTQ records; Release, Seqcol and
// Coord are empty without a confirmed identity.
type Entry struct {
	Name    secret.Name
	BLAKE3  string
	Size    int64
	Format  string
	Reads   *int64
	Bases   *int64
	Release string
	Seqcol  string
	Coord   string
}

// Field is something a lock says of a file beside its bytes.
type Field struct {
	Label string
	Value string
}

func (f Field) String() string { return f.Label + "=" + f.Value }

// Fields returns what is known, in the order it is written.
func (e Entry) Fields() []Field {
	return slices.DeleteFunc([]Field{
		{"format", e.Format},
		{"reads", countText(e.Reads)},
		{"bases", countText(e.Bases)},
		{"release", e.Release},
		{"seqcol", e.Seqcol},
		{"coord", e.Coord},
	}, func(f Field) bool { return f.Value == "" })
}

// Write writes colligo.lock: a version line, then one line per entry sorted
// by name. It holds no timestamp, so two locks of the same files are the same
// bytes. A name a field could not hold is written quoted.
func Write(w io.Writer, entries []Entry) error {
	sorted := slices.Clone(entries)
	slices.SortStableFunc(sorted, func(a, b Entry) int { return strings.Compare(a.Name.String(), b.Name.String()) })
	var b strings.Builder
	b.WriteString(versionLine + "\n")
	for i, e := range sorted {
		if i > 0 && e.Name.String() == sorted[i-1].Name.String() {
			return fmt.Errorf("colligo.lock: %s appears twice", e.Name)
		}
		line, err := e.line()
		if err != nil {
			return fmt.Errorf("colligo.lock: %w", err)
		}
		b.WriteString(line + "\n")
	}
	_, err := io.WriteString(w, b.String())
	return err
}

func (e Entry) line() (string, error) {
	if problem := NameProblem(e.Name.String()); problem != "" {
		return "", fmt.Errorf("%s: %s", e.Name, problem)
	}
	if !rootHex.MatchString(e.BLAKE3) || e.Size < 0 {
		return "", fmt.Errorf("%s has no BLAKE3 root or a negative size", e.Name)
	}
	line := fmt.Sprintf("%s blake3=%s size=%d", quotedName(e.Name), e.BLAKE3, e.Size)
	for _, f := range e.Fields() {
		if strings.ContainsAny(f.Value, " \t\n\r=\"\\") {
			return "", fmt.Errorf("the %s of %s cannot be written as one field", f.Label, e.Name)
		}
		line += " " + f.String()
	}
	return line, nil
}

func countText(n *int64) string {
	if n == nil {
		return ""
	}
	return strconv.FormatInt(*n, 10)
}

func quotedName(n secret.Name) string {
	text := n.String()
	for _, r := range text {
		if r == ' ' || r == '"' || r == '\\' || r == '=' || r == utf8.RuneError || !strconv.IsPrint(r) {
			return strconv.Quote(text)
		}
	}
	return text
}
