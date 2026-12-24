package printable_test

import (
	"testing"

	"github.com/colligo-go/colligo/internal/printable"
)

func TestOnlyWhatPrintsAsItselfReachesTheTerminal(t *testing.T) {
	const red, reset = "\x1b[31m", "\x1b[0m"
	for _, c := range []struct {
		label, text string
		keep        []string
		want        string
	}{
		{"an ordinary name", "amostra_é_1 (cópia).fastq.gz", nil, "amostra_é_1 (cópia).fastq.gz"},
		{"it erases the line", "a\r\x1b[2Kb", nil, `a\r\x1b[2Kb`},
		{"it starts another line", "a\n✓ VERIFIED", nil, `a\n✓ VERIFIED`},
		{"a control character of 8 bits", "a\u009b2Kb", nil, `a\u009b2Kb`},
		{"it turns the text around", "a\u202egz.qtsaf", nil, `a\u202egz.qtsaf`},
		{"not UTF-8", "caf\xe9.fastq", nil, `caf\xe9.fastq`},
		{"the character that stands for one", "a\ufffd\tb", nil, "a\ufffd\\tb"},
		{"the colours of the report stay", red + "✗ a\x1b[8mb" + reset, []string{red, reset}, red + `✗ a\x1b[8mb` + reset},
		{"nothing", "", nil, "broken on purpose"},
	} {
		if got := printable.Text(c.text, c.keep...); got != c.want {
			t.Errorf("%s: %q, want %q", c.label, got, c.want)
		}
	}
}
