package manifest

import (
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"

	"github.com/colligo-go/colligo/format"
	"github.com/colligo-go/colligo/secret"
	"github.com/colligo-go/colligo/verifier"
)

const (
	LockSchemaVersion = 1
	LockFileName      = "colligo.lock"
)

// LockEntry is one line of colligo.lock (SPEC §13): what an analysis pins of
// one file. Name is relative to the lock. Reads and Bases are nil when the
// file has no FASTQ records counted; Release, Seqcol and Coord are empty
// when no identity was confirmed.
type LockEntry struct {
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

// LockEntryFor takes the entry of a file that was read in full from its
// report, under the name it has relative to the lock.
func LockEntryFor(name secret.Name, f *verifier.FileReport) LockEntry {
	return LockEntry{Name: name, BLAKE3: f.BLAKE3, Size: f.Size, Format: formatOf(f.Container, f.Content), Reads: f.Reads, Bases: f.Bases}
}

func formatOf(container, content string) string {
	switch {
	case content == "":
		return container
	case container == "" || container == format.ContainerNone:
		return content
	}
	return content + "/" + container
}

// WriteLock writes colligo.lock: a version line, then one line per entry
// sorted by name, each a name followed by key=value fields in a fixed order.
// It holds no timestamp, so two locks of the same files are the same bytes
// and a diff shows only what changed. A name that holds a space, a quote, a
// backslash, an equals sign or a control character is written quoted, as
// strconv.Quote does.
func WriteLock(w io.Writer, entries []LockEntry) error {
	sorted := append([]LockEntry(nil), entries...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Name.String() < sorted[j].Name.String() })
	var b strings.Builder
	fmt.Fprintf(&b, "colligo-lock %d\n", LockSchemaVersion)
	for i, e := range sorted {
		if i > 0 && e.Name.String() == sorted[i-1].Name.String() {
			return fmt.Errorf("colligo.lock: %s appears twice", e.Name)
		}
		if e.Name.String() == "" || len(e.BLAKE3) != 64 || e.Size < 0 {
			return fmt.Errorf("colligo.lock: entry %d has no name, no BLAKE3 root or a negative size", i+1)
		}
		b.WriteString(lockName(e.Name))
		fmt.Fprintf(&b, " blake3=%s size=%d", e.BLAKE3, e.Size)
		for _, field := range []struct{ label, value string }{
			{"format", e.Format},
			{"reads", countText(e.Reads)},
			{"bases", countText(e.Bases)},
			{"release", e.Release},
			{"seqcol", e.Seqcol},
			{"coord", e.Coord},
		} {
			if field.value == "" {
				continue
			}
			if strings.ContainsAny(field.value, " \t\n\r=\"\\") {
				return fmt.Errorf("colligo.lock: the %s of entry %d cannot be written as one field", field.label, i+1)
			}
			fmt.Fprintf(&b, " %s=%s", field.label, field.value)
		}
		b.WriteByte('\n')
	}
	_, err := io.WriteString(w, b.String())
	return err
}

func countText(n *int64) string {
	if n == nil {
		return ""
	}
	return strconv.FormatInt(*n, 10)
}

func lockName(n secret.Name) string {
	text := n.String()
	for _, r := range text {
		if r <= ' ' || r == '"' || r == '\\' || r == '=' || r == 0x7f {
			return strconv.Quote(text)
		}
	}
	return text
}
