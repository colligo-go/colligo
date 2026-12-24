package verifier

import (
	"strings"

	"github.com/colligo-go/colligo/facts"
	"github.com/colligo-go/colligo/format"
	"github.com/colligo-go/colligo/lockfile"
	"github.com/colligo-go/colligo/secret"
)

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
	if found != nil && found.Seqcol != nil {
		e.Seqcol = found.Seqcol.Digest
	}
	return e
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
