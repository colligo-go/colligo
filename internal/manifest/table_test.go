package manifest

import (
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/colligo-go/colligo/secret"
)

func described(t *testing.T) Manifest {
	t.Helper()
	url, err := secret.NewEndpoint("https://example.org/genome.fa.gz?key=1")
	if err != nil {
		t.Fatal(err)
	}
	size, reads, bases := int64(1<<40), int64(0), int64(12)
	m := New("demo", time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC))
	m.Files = []File{
		{ID: "g", Name: secret.NewName("ref/genome.fa.gz"), Source: "gencode", Experiment: "GENCODE 45", Sample: "GENCODE 45", URL: url, Size: &size, Format: "fasta/gzip", BLAKE3Root: "aa", MD5: "bb", SHA256: "cc",
			CustodyState: "verified", VerifiedFraction: 1, SourceChecksum: "weak", LastVerifiedAt: "2026-12-26T09:00:00.000Z"},
		{ID: "r", Name: secret.NewName("a \"b\",\tc;d.fastq"), Source: "ena", Experiment: "PRJ1", Sample: "S1", Size: &bases, Reads: &reads, Bases: &bases, BLAKE3Root: "dd",
			CustodyState: "invalid", VerifiedFraction: 2. / 3, Signals: []Signal{{Signal: "suspect", Source: "scribo"}, {Signal: "identity_mismatch", Source: "scribo/sex"}}},
		{ID: "x", Name: secret.NewName("made/index"), Source: "lab", Experiment: "MADE", Sample: "star", CustodyState: "unverified"},
	}
	m.References = []Reference{{ID: "g", Kind: "fasta", Assembly: "GRCh38", Release: "GENCODE 45", ReleaseConfidence: "confirmed", ChromosomeNaming: "ucsc"}}
	m.Derived = []Derived{{ID: "x", Builder: "STAR", BuilderVersion: "2.7.11b", Parents: []Parent{{ID: "g", BLAKE3Root: "aa"}, {ID: "gone", BLAKE3Root: "ee"}}}}
	m.Incomplete = []Shortfall{{Experiment: "PRJ1", Reason: "a file failed a check"}}
	m.LeftOut = []LeftOut{{Experiment: "PRJ1", Run: "S9", Reason: "suppressed"}}
	return m
}

func TestATableSaysTheSameOfEachFileInEveryFormat(t *testing.T) {
	want := [][]string{
		strings.Fields("experiment sample name format size reads bases custody_state last_verified_at verified_fraction source_checksum signals incomplete source url md5 sha256 blake3_root assembly release release_confidence chromosome_naming derived_from builder builder_version"),
		{"GENCODE 45", "GENCODE 45", "ref/genome.fa.gz", "fasta/gzip", "1099511627776", "", "", "verified", "2026-12-26T09:00:00.000Z", "1", "weak", "", "", "gencode", "https://example.org/genome.fa.gz", "bb", "cc", "aa", "GRCh38", "GENCODE 45", "confirmed", "ucsc", "", "", ""},
		{"PRJ1", "S1", "a \"b\",\tc;d.fastq", "", "12", "0", "12", "invalid", "", "0.6666666666666666", "", "suspect:scribo;identity_mismatch:scribo/sex", "a file failed a check", "ena", "", "", "", "dd", "", "", "", "", "", "", ""},
		{"MADE", "star", "made/index", "", "", "", "", "unverified", "", "0", "", "", "", "lab", "", "", "", "", "", "", "", "", "ref/genome.fa.gz;blake3:ee", "STAR", "2.7.11b"},
	}
	m := described(t)
	for kind, comma := range map[string]rune{TSV: '\t', CSV: ','} {
		text, err := m.table(kind)
		if err != nil {
			t.Fatal(err)
		}
		table := csv.NewReader(bytes.NewReader(text))
		table.Comma = comma
		if got, err := table.ReadAll(); err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %q (%v)\nwant %q", kind, got, err, want)
		}
	}
	text, err := m.table(JSON)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		SchemaVersion int               `json:"schema_version"`
		StudyID       string            `json:"study_id"`
		Files         []json.RawMessage `json:"files"`
	}
	if err := json.Unmarshal(text, &doc); err != nil || doc.SchemaVersion != 1 || doc.StudyID != "demo" || len(doc.Files) != 3 {
		t.Fatalf("%v\n%s", err, text)
	}
	if !bytes.Contains(text, []byte(`"signals": []`)) || !bytes.Contains(text, []byte(`"derived_from": []`)) {
		t.Errorf("a list with nothing is not a list:\n%s", text)
	}
	for i, file := range doc.Files {
		keys := json.NewDecoder(bytes.NewReader(file))
		keys.UseNumber()
		var names, cells []string
		if _, err := keys.Token(); err != nil {
			t.Fatal(err)
		}
		for keys.More() {
			name, err := keys.Token()
			if err != nil {
				t.Fatal(err)
			}
			var value any
			if err := keys.Decode(&value); err != nil {
				t.Fatal(err)
			}
			names, cells = append(names, name.(string)), append(cells, cellOf(value))
		}
		if !slices.Equal(names, want[0]) || !slices.Equal(cells, want[i+1]) {
			t.Errorf("json, file %d: %q\n%q\nwant %q", i, names, cells, want[i+1])
		}
	}
}

func cellOf(value any) string {
	switch value := value.(type) {
	case nil:
		return ""
	case []any:
		parts := make([]string, len(value))
		for i, v := range value {
			parts[i] = cellOf(v)
		}
		return strings.Join(parts, ";")
	}
	return fmt.Sprint(value)
}

func TestTheSidecarOfATableSaysWhichStudyItIsOfAndWhatThatGoesWithout(t *testing.T) {
	m := described(t)
	name := filepath.Join(t.TempDir(), "files.tsv")
	if err := m.WriteTable(secret.NewName(name), TSV); err != nil {
		t.Fatal(err)
	}
	table, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(table)
	said, err := os.ReadFile(name + SidecarSuffix)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(said, &got); err != nil {
		t.Fatal(err)
	}
	delete(got, "tool")
	want := map[string]any{
		"schema_version": 1., "study_id": "demo", "classification": "public", "redacted": false, "created_at": "2026-12-26T10:00:00Z", "complete": false,
		"table":      map[string]any{"name": "files.tsv", "rows": 3., "sha256": hex.EncodeToString(sum[:])},
		"custody":    map[string]any{"verified": 1., "invalid": 1., "unverified": 1.},
		"incomplete": []any{map[string]any{"experiment": "PRJ1", "reason": "a file failed a check"}},
		"left_out":   []any{map[string]any{"experiment": "PRJ1", "run": "S9", "reason": "suppressed"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("it says %v\nwant %v", got, want)
	}
	m.Incomplete = []Shortfall{}
	if !m.sidecar(secret.NewName(name), nil).Complete {
		t.Error("every experiment is complete, and the sidecar says that the study is not")
	}
}

func TestATableReplacesOnlyWhatAnExportWrote(t *testing.T) {
	m := described(t)
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(name, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for what, c := range map[string]struct {
		before func(name string)
		says   string
	}{
		"nothing there":              {func(string) {}, ""},
		"an earlier export":          {func(name string) { m.WriteTable(secret.NewName(name), CSV) }, ""},
		"an export without its rows": {func(name string) { m.WriteTable(secret.NewName(name), CSV); os.Remove(name) }, ""},
		"a sheet of someone":         {func(name string) { write(name, "sample,condition\n") }, "files.csv is there and was not replaced: no .custody.json beside it says that colligo export wrote it"},
		"an export that was edited": {func(name string) {
			m.WriteTable(secret.NewName(name), CSV)
			write(name, "sample,condition\n")
		}, "files.csv is there and was not replaced: it changed since colligo export wrote it"},
		"another document beside":  {func(name string) { write(name+SidecarSuffix, "{\"schema_version\": 1}") }, "files.csv.custody.json is there and was not replaced: it is not one that colligo export wrote"},
		"something else beside it": {func(name string) { write(name+SidecarSuffix, "notes") }, "files.csv.custody.json is there and was not replaced: it is not one that colligo export wrote"},
	} {
		name := filepath.Join(t.TempDir(), "files.csv")
		c.before(name)
		before := folder(t, filepath.Dir(name))
		err := m.WriteTable(secret.NewName(name), CSV)
		after := folder(t, filepath.Dir(name))
		if c.says == "" {
			if err != nil || !strings.HasPrefix(after["files.csv"], "experiment,sample,name,") || len(after) != 2 {
				t.Errorf("%s: %v, and %d files", what, err, len(after))
			}
			continue
		}
		if err == nil || !strings.HasSuffix(err.Error(), c.says) || !reflect.DeepEqual(after, before) {
			t.Errorf("%s: %v, want %q", what, err, c.says)
		}
	}
}

func folder(t *testing.T, name string) map[string]string {
	t.Helper()
	entries, err := os.ReadDir(name)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		text, err := os.ReadFile(filepath.Join(name, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		out[e.Name()] = string(text)
	}
	return out
}

func TestATableIsNotLeftWithoutItsSidecar(t *testing.T) {
	m := described(t)
	name := filepath.Join(t.TempDir(), "files.tsv")
	if err := os.MkdirAll(filepath.Join(name+SidecarSuffix+".tmp", "in-the-way"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := m.WriteTable(secret.NewName(name), TSV); err == nil || !strings.Contains(err.Error(), "files.tsv.custody.json was not written, and a table is not left without it") {
		t.Fatalf("a sidecar that cannot be written: %v", err)
	}
	if left := folder(t, filepath.Dir(name)); len(left) != 0 {
		t.Errorf("it left %d files", len(left))
	}
	m.Files[1].Name = secret.NewName("caf\xe9.fastq")
	if err := m.WriteTable(secret.NewName(name), TSV); err == nil || !strings.Contains(err.Error(), "is not UTF-8") {
		t.Errorf("a name that a document cannot hold: %v", err)
	}
}
