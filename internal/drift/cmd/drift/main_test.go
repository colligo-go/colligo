package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/secret"
	"github.com/colligo-go/colligo/transport"
)

const fixtures = "../../../../source/ena/testdata"

type live struct {
	mutate func(accession string, body []byte) []byte
	err    error
}

func (l live) Get(_ context.Context, endpoint secret.Endpoint, _ *transport.ByteRange) (*transport.Response, error) {
	if l.err != nil {
		return nil, l.err
	}
	target, err := url.Parse(endpoint.Reveal())
	if err != nil {
		return nil, err
	}
	accession := target.Query().Get("accession")
	if _, search, found := strings.Cut(target.Query().Get("query"), `_alias="`); found {
		accession, _, _ = strings.Cut(search, `"`)
	}
	body, err := os.ReadFile(filepath.Join(fixtures, accession+".tsv"))
	if err != nil {
		body, err = os.ReadFile(filepath.Join(fixtures, "ERR0000001-not-found.tsv"))
		if err != nil {
			return nil, err
		}
	}
	if l.mutate != nil {
		body = l.mutate(accession, body)
	}
	return &transport.Response{Status: 200, ContentType: "text/plain", ContentLength: int64(len(body)), Body: io.NopCloser(bytes.NewReader(body))}, nil
}

func execute(t *testing.T, dir string, source transport.Transport) (int, string, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := ofENA.compare(dir, source, &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestUnchangedSourceIsClean(t *testing.T) {
	code, out, _ := execute(t, fixtures, live{})
	if code != exitClean || strings.Contains(out, "DRIFT") {
		t.Errorf("code %d\n%s", code, out)
	}
	if strings.Count(out, "ok ") != 9 {
		t.Errorf("every fixture should be reported:\n%s", out)
	}
}

func TestRenamedColumnIsReportedWithoutValues(t *testing.T) {
	source := live{mutate: func(accession string, body []byte) []byte {
		if accession != "DRR021374" {
			return body
		}
		return bytes.Replace(body, []byte("base_count"), []byte("total_bases"), 1)
	}}
	code, out, _ := execute(t, fixtures, source)
	if code != exitDrift {
		t.Fatalf("code %d\n%s", code, out)
	}
	for _, want := range []string{"DRIFT  DRR021374.tsv", "column disappeared: base_count", "column appeared: total_bases", "1 of 9"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q:\n%s", want, out)
		}
	}
	for _, value := range []string{"3454158", "8f8e57d7be5e2ad58b836563fe99457e", "ftp.sra.ebi.ac.uk"} {
		if strings.Contains(out, value) {
			t.Errorf("a value reached the report: %s", value)
		}
	}
}

func TestCountBecomingTextIsReported(t *testing.T) {
	source := live{mutate: func(accession string, body []byte) []byte {
		if accession != "ERR12477684" {
			return body
		}
		return bytes.Replace(body, []byte("\t3524\t"), []byte("\t3.5e3\t"), 1)
	}}
	code, out, _ := execute(t, fixtures, source)
	if code != exitDrift || !strings.Contains(out, "column read_count: cell classes were [integer], are now [word]") {
		t.Errorf("code %d\n%s", code, out)
	}
}

func TestHTMLInPlaceOfTheTableIsDrift(t *testing.T) {
	source := live{mutate: func(string, []byte) []byte { return []byte("<html><body>maintenance</body></html>\n") }}
	code, out, _ := execute(t, fixtures, source)
	if code != exitDrift || !strings.Contains(out, "table: tabular was true, is now false") {
		t.Errorf("code %d\n%s", code, out)
	}
}

func TestAnOutageIsNotDrift(t *testing.T) {
	code, out, errOut := execute(t, fixtures, live{err: &transport.RetryExhaustedError{Attempts: 4, Err: errors.New("503")}})
	if code != exitFailure || strings.Contains(out, "DRIFT") || !strings.Contains(errOut, "not drift") {
		t.Errorf("code %d\nout %s\nerr %s", code, out, errOut)
	}
}

type asCSV struct{ live }

func (a asCSV) Get(ctx context.Context, endpoint secret.Endpoint, rng *transport.ByteRange) (*transport.Response, error) {
	resp, err := a.live.Get(ctx, endpoint, rng)
	if resp != nil {
		resp.ContentType = "text/csv"
	}
	return resp, err
}

func TestAnotherMediaTypeIsDrift(t *testing.T) {
	code, out, _ := execute(t, fixtures, asCSV{})
	if code != exitDrift || !strings.Contains(out, "http: content type was text/plain, is now text/csv") {
		t.Errorf("code %d\n%s", code, out)
	}
}

func TestTamperedFixtureStopsTheJob(t *testing.T) {
	dir := t.TempDir()
	entries, err := os.ReadDir(fixtures)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		data, err := os.ReadFile(filepath.Join(fixtures, entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if entry.Name() == "DRR021374.tsv" {
			data = append(data, '\n', 'x')
		}
		if err := os.WriteFile(filepath.Join(dir, entry.Name()), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	code, _, errOut := execute(t, dir, live{})
	if code != exitFailure || !strings.Contains(errOut, "does not match the sha256") {
		t.Errorf("code %d\n%s", code, errOut)
	}
}

func TestEmptyDirectoryStopsTheJob(t *testing.T) {
	code, _, errOut := execute(t, t.TempDir(), live{})
	if code != exitFailure || !strings.Contains(errOut, "no recorded response") {
		t.Errorf("code %d\n%s", code, errOut)
	}
}

func TestAnAnswerOfNoAccessionStopsTheJob(t *testing.T) {
	dir := t.TempDir()
	for name, content := range map[string]string{"x.tsv": "", "x.tsv.meta.json": `{"url": "https://www.ebi.ac.uk/ena/portal/api/search?query=1"}`} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	code, _, errOut := execute(t, dir, live{})
	if code != exitFailure || !strings.Contains(errOut, "x.tsv: neither the recorded url nor the meta file has an accession") {
		t.Errorf("code %d\n%s", code, errOut)
	}
}

func replaceIn(target, old, replacement string) func(string, []byte) []byte {
	return func(accession string, body []byte) []byte {
		if accession != target {
			return body
		}
		return bytes.Replace(body, []byte(old), []byte(replacement), 1)
	}
}

func TestAStatusChangeIsDriftAndNamesTheValues(t *testing.T) {
	code, out, _ := execute(t, fixtures, live{mutate: replaceIn("DRR021374", "\tpublic", "\tsuppressed")})
	if code != exitDrift || !strings.Contains(out, "run DRR021374: status was public, is now suppressed") {
		t.Fatalf("code %d\n%s", code, out)
	}
}

func TestAChangedValueIsDrift(t *testing.T) {
	for name, mutate := range map[string]func(string, []byte) []byte{
		"base_count":                           replaceIn("DRR021374", "\t3454158\t", "\t3454157\t"),
		"md5":                                  replaceIn("DRR021374", "8f8e57d7be5e2ad58b836563fe99457e", "0f8e57d7be5e2ad58b836563fe99457e"),
		"sample of GEO was empty, is now GSM1": replaceIn("DRR021374", "\tDRX019527\t", "\tGSM1\t"),
		"library_strategy was AMPLICON, is now WGS":      replaceIn("DRR021374", "\tAMPLICON\t", "\tWGS\t"),
		"library_source was METAGENOMIC, is now GENOMIC": replaceIn("DRR021374", "\tMETAGENOMIC", "\tGENOMIC"),
	} {
		code, out, _ := execute(t, fixtures, live{mutate: mutate})
		if code != exitDrift || !strings.Contains(out, "DRIFT  DRR021374.tsv") || !strings.Contains(out, name) {
			t.Errorf("%s: code %d\n%s", name, code, out)
		}
	}
}

func swapFirstTwoColumns(_ string, body []byte) []byte {
	var lines []string
	for _, line := range strings.Split(strings.TrimRight(string(body), "\n"), "\n") {
		cells := strings.Split(line, "\t")
		if len(cells) > 1 {
			cells[0], cells[1] = cells[1], cells[0]
		}
		lines = append(lines, strings.Join(cells, "\t"))
	}
	return []byte(strings.Join(lines, "\n") + "\n")
}

func addColumn(_ string, body []byte) []byte {
	var lines []string
	for i, line := range strings.Split(strings.TrimRight(string(body), "\n"), "\n") {
		extra := "x"
		if i == 0 {
			extra = "unused_field"
		}
		lines = append(lines, line+"\t"+extra)
	}
	return []byte(strings.Join(lines, "\n") + "\n")
}

func TestReorderedOrExtraColumnsAreNotesNotDrift(t *testing.T) {
	for name, mutate := range map[string]func(string, []byte) []byte{"reordered": swapFirstTwoColumns, "extra column": addColumn} {
		code, out, _ := execute(t, fixtures, live{mutate: mutate})
		if code != exitClean || strings.Contains(out, "DRIFT") || !strings.Contains(out, "note: column") {
			t.Errorf("%s: code %d, want 0 with a note\n%s", name, code, out)
		}
	}
}
