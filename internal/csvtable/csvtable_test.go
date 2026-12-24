package csvtable

import (
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
)

func TestRowsAreNumberedAsAnEditorShowsThem(t *testing.T) {
	table, err := Open(strings.NewReader("\xEF\xBB\xBFpath, sample\n\n a.bam ,S1\n\"b\nb.bam\",S2\nc.bam,S3\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got := table.Columns(); !slices.Equal(got, []string{"path", "sample"}) {
		t.Fatalf("columns %q", got)
	}
	for _, want := range []struct {
		line int
		path string
	}{{3, "a.bam"}, {4, "b\nb.bam"}, {6, "c.bam"}} {
		row, err := table.Next()
		if err != nil || row.Line != want.line || row.Field("path") != want.path || row.Field("md5") != "" {
			t.Fatalf("row %+v (%v), want line %d with %q", row, err, want.line, want.path)
		}
	}
	if _, err := table.Next(); !errors.Is(err, io.EOF) {
		t.Fatalf("after the last row: %v", err)
	}
}

func TestAFileThatIsNoTableSaysWhereAndWhy(t *testing.T) {
	for name, tc := range map[string]struct {
		data string
		line int
		want string
	}{
		"empty":           {"", 0, "the file is empty"},
		"spreadsheet":     {"PK\x03\x04\x00\x00\x00\x00", 0, "this is a spreadsheet"},
		"old spreadsheet": {"\xD0\xCF\x11\xE0\xA1\xB1\x1A\xE1", 0, "this is a spreadsheet"},
		"column twice":    {"path,sample, path\n", 1, `"path" appears twice`},
		"missing field":   {"path,sample\na.bam,S1\nb.bam\n", 3, "malformed CSV"},
		"open quote":      {"path,sample\n\"a.bam,S1\n", 2, "malformed CSV"},
	} {
		table, err := Open(strings.NewReader(tc.data))
		for err == nil {
			_, err = table.Next()
		}
		var bad *Error
		if !errors.As(err, &bad) || bad.Line != tc.line || !strings.Contains(bad.Error(), tc.want) || strings.Contains(bad.Error(), "a.bam") {
			t.Errorf("%s: %v", name, err)
		}
	}
}
