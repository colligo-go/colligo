package doctor

import (
	"context"
	"fmt"
	"io"
	"regexp"
	"runtime"
	"strings"

	"github.com/colligo-go/colligo/internal/buildinfo"
	"github.com/colligo-go/colligo/internal/store"
	"github.com/colligo-go/colligo/model"
)

// RedactedVersion is the version of the format that Redacted writes.
const RedactedVersion = 1

const lastFailures = 20

var recordedWord = regexp.MustCompile(`^[a-z0-9_]{1,48}$`)

// Redacted is a report of a problem of colligo that names nothing of the study
// (CONFIDENTIALITY.md §5.12): each line has a fixed name, and a value that is a
// number or one of a few words.
type Redacted struct{ Lines [][2]string }

// Class is a source by the ID that a report may show, and its classification.
type Class struct{ ID, Classification string }

// Redact gathers what the report has. Configuration is the hash of the
// configuration, which a restricted study withholds: whoever guesses its
// accessions could confirm them with it.
func Redact(ctx context.Context, o Options, examined Report, configuration string, sources []Class) (Redacted, error) {
	class := store.Public
	if o.Restricted {
		class, configuration = store.Restricted, "withheld"
	}
	r := Redacted{Lines: [][2]string{
		{"version", buildinfo.Version()},
		{"commit", buildinfo.GitSHA()},
		{"go", runtime.Version()},
		{"system", runtime.GOOS + "/" + runtime.GOARCH},
		{"study", class},
		{"configuration", configuration},
	}}
	for _, s := range sources {
		r.add("source "+s.ID, s.Classification)
	}
	if o.Study != nil {
		if err := r.study(ctx, o.Study); err != nil {
			return Redacted{}, err
		}
	}
	for _, c := range examined.Checks {
		r.add("check "+c.ID, string(c.State))
	}
	return r, nil
}

func (r *Redacted) add(line, value string) { r.Lines = append(r.Lines, [2]string{line, value}) }

func (r *Redacted) study(ctx context.Context, st *store.Store) error {
	version, settings, err := st.Engine(ctx)
	if err != nil {
		return err
	}
	r.add("sqlite", version)
	r.add("filesystem", st.Filesystem().Type)
	for _, s := range settings {
		r.add("pragma "+s.Pragma, s.Value)
	}
	held, err := st.Tally(ctx)
	if err != nil {
		return err
	}
	for _, status := range model.Statuses() {
		r.add("files "+string(status), fmt.Sprint(held[status]))
	}
	failures, err := st.Failures(ctx, lastFailures)
	if err != nil {
		return err
	}
	for i, f := range failures {
		r.add(fmt.Sprintf("failure %d", i+1), describe(f))
	}
	return nil
}

func describe(f store.Failure) string {
	said := []string{word(f.Step), word(f.What)}
	if f.Severity != "" {
		said = append(said, word(f.Severity))
	}
	if f.Message != "" {
		said = append(said, Kind(f.Message))
	}
	return strings.Join(said, ", ")
}

func word(recorded string) string {
	if !recordedWord.MatchString(recorded) {
		return "other"
	}
	return recorded
}

// Write writes a line for each value, always in the same order, so that the
// reports of two machines can be compared line by line.
func (r Redacted) Write(w io.Writer) error {
	var text strings.Builder
	fmt.Fprintf(&text, "colligo redact-report, format %d\n", RedactedVersion)
	for _, l := range r.Lines {
		fmt.Fprintf(&text, "%s: %s\n", l[0], l[1])
	}
	_, err := io.WriteString(w, text.String())
	return err
}
