package format

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/rand"
	"strings"
	"testing"
)

func TestALetterThatIsNoBaseOrQualityIsDamageAtItsByte(t *testing.T) {
	long := strings.Repeat("A", 3*maxKeptLine)
	for _, tc := range []struct {
		name, data, reason string
	}{
		{"every IUPAC code", "@r\nACGTUNRYSWKMBDHV.\n+\nIIIIIIIIIIIIIIIII\n", ""},
		{"lower case", "@r\nacgtunryswkmbdhv\n+\nIIIIIIIIIIIIIIII\n", ""},
		{"colour space", "@r\nT0123.\n+\n!IIIII\n", ""},
		{"the ends of the quality scale", "@r\nACGT\n+\n!~!~\n", ""},
		{"Windows line endings", "@r\r\nACGT\r\n+\r\nIIII\r\n", ""},
		{"a long read", "@r\n" + long + "\n+\n" + long + "\n", ""},

		{"a letter of no base", "@r\nACGT\n+\nIIII\n@s\nACET\n+\nIIII\n", "the sequence line holds 'E'@20"},
		{"a zero byte", "@r\nAC\x00T\n+\nIIII\n", "the sequence line holds '\\x00'@5"},
		{"a space", "@r\nAC T\n+\nIIII\n", "the sequence line holds ' '@5"},
		{"a gap", "@r\nAC-T\n+\nIIII\n", "the sequence line holds '-'@5"},
		{"a carriage return inside the line", "@r\nA\rGT\n+\nIIII\n", "the sequence line holds '\\r'@4"},
		{"two carriage returns at the end", "@r\nACG\r\r\n+\nIIII\n", "the sequence line holds '\\r'@6"},
		{"a space in the quality", "@r\nACGT\n+\nII I\n", "the quality line holds ' '@12"},
		{"a byte above the scale", "@r\nACGT\n+\nII\x7fI\n", "the quality line holds '\\x7f'@12"},
		{"past what is kept of a long line", "@r\n" + long + "E\n+\n" + long + "I\n", fmt.Sprintf("the sequence line holds 'E'@%d", 3+len(long))},
	} {
		for _, chunk := range []int{1, 7, 4096, 1 << 20} {
			if len(tc.data) > 1<<16 && chunk == 1 {
				continue
			}
			s := structureOf(t, extract(t, fastqValidator{}, tc.data, chunk))
			got := ""
			if !s.Valid {
				got = fmt.Sprintf("%s@%d", s.Reason, s.Offset)
			}
			if got != tc.reason {
				t.Errorf("%s, chunk %d: %q, want %q", tc.name, chunk, got, tc.reason)
			}
		}
	}
}

func TestEightBytesAtOnceAgreeWithOneAtATime(t *testing.T) {
	for _, k := range []struct {
		name   string
		plain  byte
		marked *[256]bool
		index  func([]byte) int
	}{{"sequence", 'A', &notABase, indexNotABase}, {"quality", '~', &notAQuality, indexNotAQuality}} {
		for c := range 256 {
			for at := range 19 {
				line := bytes.Repeat([]byte{k.plain}, 19)
				line[at] = byte(c)
				want := -1
				if k.marked[c] {
					want = at
				}
				if got := k.index(line); got != want {
					t.Fatalf("%s: byte %#x at %d: index %d, want %d", k.name, c, at, got, want)
				}
			}
		}
	}
	rng := rand.New(rand.NewSource(2))
	for range 20_000 {
		line := make([]byte, rng.Intn(40))
		for i := range line {
			line[i] = "ACGTN"[rng.Intn(5)]
			if rng.Intn(20) == 0 {
				line[i] = byte(rng.Intn(256))
			}
		}
		if got, want := indexNotABase(line), indexMarked(line, &notABase); got != want {
			t.Fatalf("%q: index %d, want %d", line, got, want)
		}
	}
	two := []byte("ACGTACGT ACGT-ACGTACGT")
	if got := indexNotABase(two); got != 8 {
		t.Errorf("the first of two: %d, want 8", got)
	}
}

func readEndsFact(t *testing.T, data string) readEndsValue {
	t.Helper()
	var ends readEndsValue
	if err := json.Unmarshal(extract(t, fastqValidator{}, data, 7)["read_ends"], &ends); err != nil {
		t.Fatal(err)
	}
	return ends
}

func TestTheMateIsTheOneEveryReadSays(t *testing.T) {
	for _, tc := range []struct {
		name    string
		headers []string
		want    int
	}{
		{"suffix of the name", []string{"@A.1/2", "@A.2/2"}, 2},
		{"Casava comment", []string{"@M:1:FC:1:1:1:9 1:N:0:ACGT", "@M:1:FC:1:1:2:9 1:Y:0:ACGT"}, 1},
		{"archive rewrite", []string{"@SRR9.1 1/2", "@SRR9.2 2/2"}, 2},
		{"original name kept by the archive", []string{"@ERR1.1 IL4_855:1:1:38:46/1"}, 1},
		{"fastq-dump --readids", []string{"@SRR9.1.2 HWI"}, 2},
		{"tab before the comment", []string{"@A.1\t2:N:0:1"}, 2},
		{"no sign of it", []string{"@SRR9.1 1 length=4"}, 0},
		{"a comment that only looks like one", []string{"@A.1 1:30:FC"}, 0},
		{"interleaved mates", []string{"@A.1/1", "@A.1/2"}, 0},
		{"one read that does not say", []string{"@A.1/1", "@A.2", "@A.3/1"}, 0},
	} {
		if got := readEndsFact(t, records(tc.headers...)).Mate; got != tc.want {
			t.Errorf("%s: mate %d, want %d", tc.name, got, tc.want)
		}
	}
}

func TestTheReadsAreComparedBySequenceAndNotByName(t *testing.T) {
	mate := func(name string, sequences ...string) string {
		var b strings.Builder
		for i, s := range sequences {
			fmt.Fprintf(&b, "@%s.%d\n%s\n+\n%s\n", name, i, s, strings.Repeat("I", len(s)))
		}
		return b.String()
	}
	one := readEndsFact(t, mate("a", "ACGT", "GGTT")).Reads
	if one == "" || one != readEndsFact(t, mate("b", "ACGT", "GGTT")).Reads {
		t.Errorf("the same sequences under other names: %q", one)
	}
	for name, other := range map[string]string{
		"another sequence": mate("a", "ACGT", "GGTA"),
		"another order":    mate("a", "GGTT", "ACGT"),
		"another split":    mate("a", "ACG", "TGGTT"),
	} {
		if one == readEndsFact(t, other).Reads {
			t.Errorf("%s gives the same digest", name)
		}
	}
	if got := readEndsFact(t, mate("a", "NNNN", "nn..")).Reads; got != "" {
		t.Errorf("reads without one base called prove nothing, got %q", got)
	}
	many := make([]string, ComparedReads+1)
	for i := range many {
		many[i] = "ACGT"
	}
	first := readEndsFact(t, mate("a", many...)).Reads
	many[ComparedReads] = "TTTT"
	if first != readEndsFact(t, mate("a", many...)).Reads {
		t.Errorf("a read after the first %d changes the digest", ComparedReads)
	}
}
