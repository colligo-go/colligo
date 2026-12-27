package adopt

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"regexp"
	"strings"
	"unicode"

	"github.com/colligo-go/colligo/internal/format"
	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/internal/store"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
)

const (
	headBytes     = 64 << 10
	shownProblems = 20
)

var (
	sampleName = regexp.MustCompile(`^\S+$`)
	md5Digits  = regexp.MustCompile(`^[0-9a-fA-F]{32}$`)
)

// Problem is why a file cannot be adopted, or the whole request when it has no
// Name. Line is the line of the file in the list, 0 without one.
type Problem struct {
	Line   int
	Name   secret.Name
	Reason string
}

func (p Problem) String() string {
	switch {
	case p.Name == (secret.Name{}):
		return p.Reason
	case p.Line > 0:
		return fmt.Sprintf("line %d: %s: %s", p.Line, p.Name, p.Reason)
	}
	return fmt.Sprintf("%s: %s", p.Name, p.Reason)
}

// RefusedError is a set of files that cannot be adopted as it was given:
// nothing was recorded, not even the files without a problem.
type RefusedError struct {
	Problems []Problem
}

func (e *RefusedError) Error() string { return listed(e.Problems) }

func listed(problems []Problem) string {
	shown := problems[:min(len(problems), shownProblems)]
	lines := make([]string, len(shown))
	for i, p := range shown {
		lines[i] = p.String()
	}
	if more := len(problems) - len(shown); more > 0 {
		lines = append(lines, fmt.Sprintf("and %d more", more))
	}
	return strings.Join(lines, "\n")
}

func (*RefusedError) Severity() model.Severity { return model.Blocking }

type taken struct {
	File
	path     secret.Name
	inferred bool
	written  string
	recorded *store.FileRecord
}

// Check looks at a request before the study is opened, and names all that keeps
// its files from being adopted in a RefusedError. It reads the first bytes of
// a file whose format only its content tells.
func Check(db secret.Name, req Request) error {
	_, err := check(db, req)
	return err
}

func check(db secret.Name, req Request) ([]taken, error) {
	if req.Experiment != strings.TrimSpace(req.Experiment) || req.Experiment == "" || strings.ContainsFunc(req.Experiment, unicode.IsControl) {
		return nil, &RefusedError{Problems: []Problem{{Reason: "the name of an experiment cannot be empty, begin or end with a space, or hold a control character"}}}
	}
	files := req.Files
	out := make([]taken, len(files))
	var problems []Problem
	if req.Derivation != nil {
		problems = req.Derivation.problems(files)
	}
	seen := map[fsaccess.Key]int{}
	for i, f := range files {
		t, reason := look(db, f)
		key := fsaccess.KeyOf(f.Name.Raw)
		if first, twice := seen[key]; twice && reason == "" {
			reason = "it is given twice"
			if line := files[first].Line; line > 0 {
				reason = fmt.Sprintf("it is on line %d too", line)
			}
		} else if !twice {
			seen[key] = i
		}
		if reason != "" {
			problems = append(problems, Problem{Line: f.Line, Name: f.Name, Reason: reason})
		}
		out[i] = t
	}
	if len(problems) > 0 {
		return nil, &RefusedError{Problems: problems}
	}
	return out, nil
}

func look(db secret.Name, f File) (taken, string) {
	t := taken{File: f}
	t.MD5 = strings.ToLower(f.MD5)
	switch {
	case !sampleName.MatchString(f.Sample):
		return t, "its sample must be a name without spaces"
	case f.MD5 != "" && !md5Digits.MatchString(f.MD5):
		return t, "its MD5 must have 32 hex digits"
	}
	path, err := f.Name.Rel(db.Dir())
	if err != nil {
		return t, fmt.Sprintf("it is outside the folder of the study, %s, and a study only holds files inside it", db.Dir())
	}
	t.path = path
	info, err := fsaccess.Stat(f.Name.Raw)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return t, "no file is there"
	case err != nil:
		return t, err.Error()
	case info.IsDir():
		return t, "it is a folder; give the files in it"
	case !info.Mode().IsRegular():
		return t, "it is a pipe or a device, not a file"
	case colligoFile(db, f.Name):
		return t, "colligo writes it itself"
	case fsaccess.HasSuffix(f.Name.Raw, ".part"):
		return t, "its name ends in .part, as a download that did not finish; finish it first"
	case info.Size() == 0:
		return t, "it is empty"
	}
	t.written = store.BaselineOf(fsaccess.StampOf(info)).MTime
	return withFormat(t)
}

func colligoFile(db, name secret.Name) bool {
	if fsaccess.KeyOf(name.Raw) == fsaccess.KeyOf(db.Raw) {
		return true
	}
	for _, suffix := range []string{"-wal", "-shm", "-journal", "-mutex"} {
		if fsaccess.KeyOf(name.Raw) == fsaccess.KeyOf(db.WithSuffix(suffix).Raw) {
			return true
		}
	}
	return fsaccess.HasBase(name.Raw, fsaccess.LockFileName) || fsaccess.HasBase(name.Raw, fsaccess.CanaryFileName) || fsaccess.HasSuffix(name.Raw, ".colligo.json")
}

func withFormat(t taken) (taken, string) {
	if t.Format != "" {
		t.Format = strings.TrimPrefix(strings.ToLower(t.Format), ".")
		if _, content := format.FromName(secret.NewName("x." + t.Format)); content != "" {
			t.Format = content
		}
		return t, ""
	}
	t.inferred = true
	if _, content := format.FromName(t.Name); content != "" {
		t.Format = content
		return t, ""
	}
	file, err := fsaccess.Open(t.Name.Raw)
	if err != nil {
		return t, fmt.Sprintf("it cannot be opened: %v", err)
	}
	defer file.Close()
	head := make([]byte, headBytes)
	n, err := io.ReadFull(file, head)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) {
		return t, fmt.Sprintf("it cannot be read: %v", err)
	}
	switch _, content := format.Sniff(head[:n]); content {
	case format.ContentHTML:
		return t, "it is a web page, as a server sends in place of a file it does not give"
	case format.ContentUnknown:
		return t, "nothing says what it holds; give its format, such as vcf, and colligo keeps its hashes"
	default:
		t.Format = content
	}
	return t, ""
}
