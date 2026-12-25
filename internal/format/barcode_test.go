package format

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
)

func reads(end string, sequences ...string) string {
	var b strings.Builder
	for i, seq := range sequences {
		fmt.Fprintf(&b, "@r%d%s%s%s+%s%s%s", i, end, seq, end, end, strings.Repeat("I", len(seq)), end)
	}
	return b.String()
}

func TestTheBarcodeFactCountsWhereTheThymineAfterTheUMIBegins(t *testing.T) {
	const barcodeAndUMI = "ACGACGACGACGACGAGCAGCAGCAG"
	for name, tc := range map[string]struct {
		after10, after12 tail
		sequences        []string
	}{
		"a UMI of 10 and nothing after it": {tail{}, tail{}, []string{barcodeAndUMI}},
		"one base after it":                {tail{}, tail{}, []string{barcodeAndUMI + "T"}},
		"two bases after it":               {tail{4, 1}, tail{}, []string{barcodeAndUMI + "TT", barcodeAndUMI + "TA", barcodeAndUMI + "AT", barcodeAndUMI + "CG"}},
		"four bases after it":              {tail{1, 1}, tail{}, []string{barcodeAndUMI + "TTTT"}},
		"five bases after it":              {tail{1, 1}, tail{1, 0}, []string{barcodeAndUMI + "TTTTT"}},
		"a UMI of 12 and three bases":      {tail{5, 0}, tail{5, 1}, []string{barcodeAndUMI + "GCTTT", barcodeAndUMI + "GCATT", barcodeAndUMI + "GCTAT", barcodeAndUMI + "GCTTA", barcodeAndUMI + "GCAAA"}},
		"half of the end of a UMI is T":    {tail{2, 0}, tail{2, 2}, []string{barcodeAndUMI + "TATTTAA", barcodeAndUMI + "GTTTTAA"}},
		"small letters":                    {tail{2, 1}, tail{1, 1}, []string{strings.ToLower(barcodeAndUMI + "TT"), strings.ToLower(barcodeAndUMI + "GCTTT")}},
		"no call":                          {tail{1, 0}, tail{1, 0}, []string{barcodeAndUMI + "NNNNN"}},
	} {
		for _, end := range []string{"\n", "\r\n"} {
			for _, chunk := range []int{1, 29, 4096} {
				var got barcodeValue
				if err := json.Unmarshal(extract(t, fastqValidator{}, reads(end, tc.sequences...), chunk)["barcode"], &got); err != nil {
					t.Fatalf("%s: %v", name, err)
				}
				if want := (barcodeValue{AfterUMI10: tc.after10, AfterUMI12: tc.after12}); got != want {
					t.Errorf("%s, line end %q, chunks of %d: %+v, want %+v", name, end, chunk, got, want)
				}
			}
		}
	}
}

func TestTheBarcodeFactCountsEveryRead(t *testing.T) {
	const count = ComparedReads + 1
	sequences := slices.Repeat([]string{"ACGACGACGACGACGAGCAGCAGCAGTT"}, count)
	var got barcodeValue
	if err := json.Unmarshal(extract(t, fastqValidator{}, reads("\n", sequences...), 4096)["barcode"], &got); err != nil {
		t.Fatal(err)
	}
	if got.AfterUMI10 != (tail{count, count}) {
		t.Errorf("%+v, and the file has %d reads", got, count)
	}
}

func TestAnInvalidFileHasNoBarcodeFact(t *testing.T) {
	if got, ok := extract(t, fastqValidator{}, "@r\nACGT\n+\nIII\n", 4096)["barcode"]; ok {
		t.Errorf("an invalid FASTQ gave %s", got)
	}
}
