package verifier

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/colligo-go/colligo/internal/diagnoses"
	"github.com/colligo-go/colligo/internal/facts"
	"github.com/colligo-go/colligo/internal/format"
	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/internal/identity"
	"github.com/colligo-go/colligo/internal/lockfile"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
)

// CheckLock checks the files a lock pins, each read once: whether its bytes
// are the pinned ones, all that check looks at, and then whether what the lock
// says of it is what its content says. pinned holds the line of each of names.
func CheckLock(ctx context.Context, names []secret.Name, pinned []lockfile.Entry, opts Options) (Report, error) {
	expected := make([]Expected, len(names))
	for i := range pinned {
		expected[i].Lock = &pinned[i]
	}
	report, err := checkListed(ctx, names, expected, opts)
	report.FromLock = true
	return report, err
}

func checkListed(ctx context.Context, names []secret.Name, expected []Expected, opts Options) (report Report, err error) {
	start := time.Now()
	defer func() { report.Elapsed = time.Since(start) }()
	opts.Unread = true
	reports, err := checkFiles(ctx, names, opts, expected)
	if err != nil {
		return Report{}, err
	}
	EvaluatePairs(reports)
	return Report{Files: reports}, nil
}

// LockEntries returns the lines of a lock for the files that passed, whose
// names in the lock are names, in the order of Files.
func (r Report) LockEntries(names []secret.Name) []lockfile.Entry {
	var entries []lockfile.Entry
	for i, f := range r.Files {
		if f.Status == StatusVerified {
			entries = append(entries, LockEntry(names[i], f.Result, f.Identity))
		}
	}
	return entries
}

// LockEntry is what a lock pins of a file that was read in full, under the
// name it has in the lock. A release enters only when an official checksum
// confirms it, never when a header says so. found may be nil.
func LockEntry(name secret.Name, res facts.Result, found *Identification) lockfile.Entry {
	e := lockfile.Entry{Name: name, BLAKE3: res.RootHex(), Size: res.Size}
	container, content := structureFacts(res)
	var read []string
	for _, s := range []*structureFact{content, container} {
		if s != nil {
			read = append(read, s.Format)
		}
	}
	e.Format = strings.Join(read, "/")
	if rec, ok := recordsOf(res); ok && content != nil && content.Format == format.ContentFastq {
		e.Reads, e.Bases = &rec.Records, &rec.Bases
	}
	if found != nil && found.Checksum != nil {
		e.Release = LockRelease(found.Checksum.Label)
	}
	if seqcol, ok := CollectionOf(res); ok {
		e.Seqcol, e.Coord = seqcol.Digest, seqcol.CoordDigest
	}
	return e
}

// CollectionOf is the seqcol fact of a read that took one, when it has a digest.
func CollectionOf(res facts.Result) (identity.SeqcolValue, bool) {
	var value identity.SeqcolValue
	fact, ok := res.Fact(identity.FactKind)
	if !ok || json.Unmarshal(fact.Value, &value) != nil {
		return identity.SeqcolValue{}, false
	}
	return value, value.Digest != ""
}

// LockRelease is the release of a lock for the label of a table or of a
// study: gencode-44 for both "GENCODE human 44" and "GENCODE 44".
func LockRelease(label string) string {
	words := strings.Fields(label)
	if len(words) < 2 {
		return strings.ToLower(label)
	}
	return strings.ToLower(words[0]) + "-" + words[len(words)-1]
}

func lockedBytes(pinned lockfile.Entry, res facts.Result) model.Assertion {
	describe := func(root string, size int64) string { return fmt.Sprintf("blake3=%s size=%d", root, size) }
	return newAssertion(diagnoses.LockMismatch, pinned.BLAKE3 == res.RootHex() && pinned.Size == res.Size, diagnoses.Values{
		Declared: describe(pinned.BLAKE3, pinned.Size), Observed: describe(res.RootHex(), res.Size)})
}

func lockedFields(pinned, content lockfile.Entry, failed string) []model.Assertion {
	if failed != "" {
		return skipped([]string{diagnoses.LockFieldMismatch}, failed)
	}
	found := map[string]lockfile.Field{}
	for _, f := range content.Fields() {
		found[f.Label] = f
	}
	var same, says, holds, unknown []string
	for _, f := range pinned.Fields() {
		switch got, known := found[f.Label]; {
		case !known:
			unknown = append(unknown, f.String())
		case got != f:
			says, holds = append(says, f.String()), append(holds, got.String())
		default:
			same = append(same, f.String())
		}
	}
	var out []model.Assertion
	switch {
	case len(says) > 0:
		out = append(out, newAssertion(diagnoses.LockFieldMismatch, false, diagnoses.Values{Declared: strings.Join(says, " "), Observed: strings.Join(holds, " ")}))
	case len(same) > 0:
		out = append(out, newAssertion(diagnoses.LockFieldMismatch, true, diagnoses.Values{Declared: strings.Join(same, " "), Observed: strings.Join(same, " ")}))
	}
	if len(unknown) > 0 {
		left := skipped([]string{diagnoses.LockFieldMismatch}, NotDerived)
		left[0].Declared = strings.Join(unknown, " ")
		out = append(out, left...)
	}
	return out
}

func unreadContent(name secret.Name, res facts.Result) string {
	_, promised := format.FromName(name)
	_, _, recognised := commonMistake(res.Content)
	isPage := res.Content == format.ContentHTML && fsaccess.HasSuffix(name.Raw, ".html")
	if promised == "" && (recognised || isPage || res.Content == format.ContentUnknown) {
		return res.Content
	}
	return ""
}
