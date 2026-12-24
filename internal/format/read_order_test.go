package format

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"lukechampine.com/blake3"
)

func readOrderOf(t *testing.T, facts map[string]json.RawMessage) string {
	t.Helper()
	raw, ok := facts["read_order"]
	if !ok {
		t.Fatal("no read_order fact")
	}
	var v readOrderValue
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	return v.BLAKE3
}

func records(headers ...string) string {
	var b strings.Builder
	for _, h := range headers {
		fmt.Fprintf(&b, "%s\nACGT\n+\nIIII\n", h)
	}
	return b.String()
}

func TestReadOrderIsTheBLAKE3OfTheNormalisedIDs(t *testing.T) {
	facts := extract(t, fastqValidator{}, records("@A.1/1 x", "@A.2/1", "@SRR1.3.1"), 4096)
	sum := blake3.Sum256([]byte("A.1\nA.2\nSRR1.3\n"))
	if got, want := readOrderOf(t, facts), hex.EncodeToString(sum[:]); got != want {
		t.Fatalf("read_order = %s, want %s", got, want)
	}
}

func TestReadOrderAgreesBetweenMatesOfEveryHeaderForm(t *testing.T) {
	forms := map[string][2]string{
		"slash suffix":          {"@P.%d/1", "@P.%d/2"},
		"Casava comment":        {"@M:1:FC:1:1101:%d:9 1:N:0:ACGT", "@M:1:FC:1:1101:%d:9 2:N:0:ACGT"},
		"archive rewrite":       {"@SRR9.%d 1/1", "@SRR9.%d 1/2"},
		"fastq-dump --readids":  {"@SRR9.%d.1 HWI/1", "@SRR9.%d.2 HWI/2"},
		"tab before comment":    {"@P.%d\t1", "@P.%d\t2"},
		"carriage return":       {"@P.%d/1\r", "@P.%d/2\r"},
		"no suffix, no comment": {"@P.%d", "@P.%d"},
	}
	for name, form := range forms {
		t.Run(name, func(t *testing.T) {
			var h1, h2 []string
			for i := 1; i <= 50; i++ {
				h1 = append(h1, fmt.Sprintf(form[0], i))
				h2 = append(h2, fmt.Sprintf(form[1], i))
			}
			a := readOrderOf(t, extract(t, fastqValidator{}, records(h1...), 4096))
			b := readOrderOf(t, extract(t, fastqValidator{}, records(h2...), 33))
			if a != b {
				t.Fatalf("mates disagree: %s and %s", a, b)
			}
		})
	}
}

func TestReadOrderChangesWhenMiddleReadsSwap(t *testing.T) {
	var ordered, swapped []string
	for i := 1; i <= 10; i++ {
		ordered = append(ordered, fmt.Sprintf("@R.%d/1", i))
	}
	swapped = append(swapped, ordered...)
	swapped[4], swapped[5] = swapped[5], swapped[4]
	a := extract(t, fastqValidator{}, records(ordered...), 4096)
	b := extract(t, fastqValidator{}, records(swapped...), 4096)
	if string(a["read_ends"]) != string(b["read_ends"]) || string(a["records"]) != string(b["records"]) {
		t.Fatal("the swap changed the ends or the counts; the test no longer isolates the order")
	}
	if readOrderOf(t, a) == readOrderOf(t, b) {
		t.Fatal("swapping two middle reads left read_order unchanged")
	}
}

func TestReadOrderSeparatesIDsSoConcatenationsDiffer(t *testing.T) {
	a := readOrderOf(t, extract(t, fastqValidator{}, records("@AB", "@C"), 4096))
	b := readOrderOf(t, extract(t, fastqValidator{}, records("@A", "@BC"), 4096))
	if a == b {
		t.Fatal("AB,C and A,BC have the same read_order")
	}
}

func TestReadOrderIDLongerThanTheBuffer(t *testing.T) {
	long := strings.Repeat("L", orderBufferSize+100)
	headers := []string{"@first", "@" + long, "@last"}
	for _, chunk := range []int{1 << 20, 997} {
		facts := extract(t, fastqValidator{}, records(headers...), chunk)
		sum := blake3.Sum256([]byte("first\n" + long + "\nlast\n"))
		if got, want := readOrderOf(t, facts), hex.EncodeToString(sum[:]); got != want {
			t.Fatalf("chunk %d: read_order = %s, want %s", chunk, got, want)
		}
	}
}

func TestReadOrderAcrossManyBufferFlushes(t *testing.T) {
	var headers []string
	var want strings.Builder
	for i := 0; i < 5000; i++ {
		headers = append(headers, fmt.Sprintf("@SRR1.%d/2", i))
		fmt.Fprintf(&want, "SRR1.%d\n", i)
	}
	sum := blake3.Sum256([]byte(want.String()))
	for _, chunk := range []int{1, 4096, 1 << 20} {
		if got := readOrderOf(t, extract(t, fastqValidator{}, records(headers...), chunk)); got != hex.EncodeToString(sum[:]) {
			t.Fatalf("chunk %d: read_order differs from the digest of the joined IDs", chunk)
		}
	}
}

func TestReadOrderAbsentFromAnInvalidFile(t *testing.T) {
	facts := extract(t, fastqValidator{}, "@r\nACGT\n+\nIII\n", 4096)
	if _, ok := facts["read_order"]; ok {
		t.Fatal("an invalid FASTQ produced read_order")
	}
}
