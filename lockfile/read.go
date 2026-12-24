package lockfile

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/secret"
)

const (
	header  = "colligo-lock "
	maxLine = 64 << 10
)

var rootHex = regexp.MustCompile(`^[0-9a-f]{64}$`)

// FormatError is a colligo.lock with a line that is not understood. Nothing
// of the lock is used: that line may pin a file nobody would check.
type FormatError struct {
	Line   int
	Reason string
}

func (e *FormatError) Error() string {
	return fmt.Sprintf("colligo.lock line %d: %s", e.Line, e.Reason)
}

// Read reads the colligo.lock at name.
func Read(name secret.Name) ([]Entry, error) {
	f, err := fsaccess.Open(name.Raw)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	defer f.Close()
	lines := bufio.NewReaderSize(f, maxLine)
	var entries []Entry
	lineOf := map[string]int{}
	for n := 1; ; n++ {
		line, err := lines.ReadSlice('\n')
		full := errors.Is(err, bufio.ErrBufferFull)
		switch {
		case err != nil && err != io.EOF && !full:
			return nil, err
		case n == 1 && !bytes.HasPrefix(line, []byte(header)):
			return nil, &FormatError{Line: n, Reason: "the file is not a colligo.lock, which starts with " + versionLine}
		case full:
			return nil, &FormatError{Line: n, Reason: "the line is longer than any that colligo writes"}
		case err == io.EOF && len(line) == 0:
			return entries, nil
		case err == io.EOF:
			return nil, &FormatError{Line: n, Reason: "the lock was cut: its last line has no line break"}
		}
		text := strings.TrimSuffix(strings.TrimSuffix(string(line), "\n"), "\r")
		if n == 1 {
			if text != versionLine {
				return nil, &FormatError{Line: n, Reason: fmt.Sprintf("the lock is of version %s, and this colligo reads version %d", strings.TrimPrefix(text, header), SchemaVersion)}
			}
			continue
		}
		e, err := entryOf(text)
		if err != nil {
			return nil, &FormatError{Line: n, Reason: err.Error()}
		}
		if first, repeated := lineOf[e.Name.String()]; repeated {
			return nil, &FormatError{Line: n, Reason: fmt.Sprintf("%s is on line %d too", e.Name, first)}
		}
		lineOf[e.Name.String()] = n
		entries = append(entries, e)
	}
}

func entryOf(line string) (Entry, error) {
	e, err := parseEntry(line)
	if err == nil {
		return e, nil
	}
	for _, marker := range []string{"<<<<<<<", "|||||||", "=======", ">>>>>>>"} {
		if strings.HasPrefix(line, marker) {
			return Entry{}, errors.New("a merge conflict is not resolved; run colligo lock on the files again")
		}
	}
	return Entry{}, err
}

func parseEntry(line string) (Entry, error) {
	if line == "" {
		return Entry{}, errors.New("the line is empty")
	}
	raw, rest, err := cutName(line)
	if err != nil {
		return Entry{}, err
	}
	if problem := NameProblem(raw); problem != "" {
		return Entry{}, errors.New(problem)
	}
	e := Entry{Name: secret.NewName(raw)}
	seen := map[string]bool{}
	for _, field := range strings.Split(rest, " ") {
		label, value, ok := strings.Cut(field, "=")
		if !ok || value == "" {
			return Entry{}, fmt.Errorf("%q is not a field with its value, such as size=1843", field)
		}
		if seen[label] {
			return Entry{}, fmt.Errorf("%s is there twice", label)
		}
		seen[label] = true
		if err := e.set(label, value); err != nil {
			return Entry{}, err
		}
	}
	if !seen["blake3"] || !seen["size"] {
		return Entry{}, errors.New("the line has no blake3= or no size=, and pins nothing without them")
	}
	return e, nil
}

func cutName(line string) (raw, rest string, err error) {
	if !strings.HasPrefix(line, `"`) {
		raw, rest, _ = strings.Cut(line, " ")
		return raw, rest, nil
	}
	quoted, err := strconv.QuotedPrefix(line)
	if err != nil {
		return "", "", errors.New("the quote of the name does not close")
	}
	if raw, err = strconv.Unquote(quoted); err != nil {
		return "", "", errors.New("the quoted name cannot be read")
	}
	rest, ok := strings.CutPrefix(line[len(quoted):], " ")
	if !ok {
		return "", "", errors.New("no field follows the quote of the name")
	}
	return raw, rest, nil
}

// NameProblem says why raw cannot name a file in a document that another
// machine reads, empty when it can: it has to be relative, to stay inside its
// folder and to be in its shortest form.
func NameProblem(raw string) string {
	native := filepath.FromSlash(raw)
	switch {
	case raw == "" || raw == ".":
		return "the name of the file is empty"
	case path.IsAbs(raw) || filepath.IsAbs(native):
		return "the name is absolute, and files are named relative to one folder"
	case !filepath.IsLocal(native):
		return "the name leads outside the folder it is relative to"
	case path.Clean(raw) != raw:
		return fmt.Sprintf("the name is not in its shortest form, %q", path.Clean(raw))
	}
	return ""
}

func (e *Entry) set(label, value string) error {
	switch label {
	case "blake3":
		if !rootHex.MatchString(value) {
			return errors.New("blake3 takes 64 lower-case hexadecimal digits")
		}
		e.BLAKE3 = value
	case "size", "reads", "bases":
		n, err := strconv.ParseInt(value, 10, 64)
		if err != nil || n < 0 {
			return fmt.Errorf("%s takes a whole number, not %q", label, value)
		}
		switch label {
		case "size":
			e.Size = n
		case "reads":
			e.Reads = &n
		default:
			e.Bases = &n
		}
	case "format":
		e.Format = value
	case "release":
		e.Release = value
	case "seqcol":
		e.Seqcol = value
	case "coord":
		e.Coord = value
	default:
		return fmt.Errorf("this colligo does not know the field %q, so it cannot check it", label)
	}
	return nil
}
