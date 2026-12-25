// Package md5sum reads the list of MD5 that comes with a download: the one that
// md5sum writes, or the one that an archive publishes beside its files.
package md5sum

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/secret"
)

const (
	maxLine       = 1 << 20
	byteOrderMark = "\uFEFF"
)

var entryLine = regexp.MustCompile(`^([0-9a-fA-F]{32})[ \t]+\*?(.+)$`)

// Entry is a line of a list: the MD5 it gives, and the file on this disk that
// it names.
type Entry struct {
	Line int
	Name secret.Name
	MD5  string
}

// Error is a list that cannot be used. No line of it is: the one that is not
// understood may be of a file that nobody would check.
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

// Read reads the list at name, whose files are in the folder root. A path that
// begins with / and is not there is of the server that wrote the list: its file
// is the one at the longest end of that path in root.
func Read(name, root secret.Name) ([]Entry, error) {
	f, err := fsaccess.Open(name.Raw)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return parse(f, root)
}

func parse(r io.Reader, root secret.Name) ([]Entry, error) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(nil, maxLine)
	var entries []Entry
	at := map[fsaccess.Key]int{}
	line := 1
	for ; scanner.Scan(); line++ {
		text := strings.TrimPrefix(scanner.Text(), byteOrderMark)
		if strings.TrimSpace(text) == "" || strings.HasPrefix(text, "#") {
			continue
		}
		m := entryLine.FindStringSubmatch(text)
		if m == nil {
			return nil, &Error{Line: line, Reason: "it is not an MD5, of 32 hexadecimal digits, and the name of a file"}
		}
		e := Entry{Line: line, Name: locate(root, m[2]), MD5: strings.ToLower(m[1])}
		key := fsaccess.KeyOf(e.Name.Raw)
		i, repeated := at[key]
		switch {
		case !repeated:
			at[key] = len(entries)
			entries = append(entries, e)
		case entries[i].MD5 != e.MD5:
			return nil, &Error{Line: line, Reason: fmt.Sprintf("%s is on line %d too, with another MD5", e.Name, entries[i].Line)}
		}
	}
	switch err := scanner.Err(); {
	case errors.Is(err, bufio.ErrTooLong):
		return nil, &Error{Line: line, Reason: "it is longer than the line of any list"}
	case err != nil:
		return nil, err
	case len(entries) == 0:
		return nil, &Error{Reason: "it names no file"}
	}
	return entries, nil
}

func locate(root secret.Name, listed string) secret.Name {
	beside := root.Join(secret.NewName(filepath.FromSlash(listed)))
	if !path.IsAbs(listed) && !filepath.IsAbs(listed) {
		return beside
	}
	if whole := secret.NewName(filepath.Clean(listed)); isThere(whole) {
		return whole
	}
	for rest := path.Clean(listed); rest != ""; {
		rest = strings.TrimPrefix(rest, "/")
		if end := root.Join(secret.NewName(filepath.FromSlash(rest))); isThere(end) {
			return end
		}
		_, rest, _ = strings.Cut(rest, "/")
	}
	return beside
}

func isThere(name secret.Name) bool {
	_, err := fsaccess.Stat(name.Raw)
	return err == nil
}
