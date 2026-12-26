package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/secret"
	"github.com/colligo-go/colligo/transport"
)

const structures = "../../../../source/pdb/testdata"

type dataBank map[string]string

func (b dataBank) Get(_ context.Context, endpoint secret.Endpoint, _ *transport.ByteRange) (*transport.Response, error) {
	body, ok := b[strings.TrimPrefix(endpoint.String(), "https://data.rcsb.org/rest/v1/")]
	switch {
	case !ok:
		return nil, &transport.NotFoundError{Endpoint: endpoint, Status: 404}
	case body == "":
		return nil, errors.New("connection refused")
	}
	return &transport.Response{Status: 200, ContentType: "application/json", ContentLength: int64(len(body)), Body: io.NopCloser(strings.NewReader(body))}, nil
}

func theBank(t *testing.T) dataBank {
	t.Helper()
	b := dataBank{
		"holdings/status/1DU8": `{"rcsb_repository_holdings_combined":{"status":"REMOVED","status_code":"OBS"}}`,
		"holdings/status/2AOL": `{"rcsb_repository_holdings_combined":{"status":"REMOVED","status_code":"TRSF"}}`,
	}
	for at, file := range map[string]string{"core/entry/1CRN": "1CRN.entry.json", "holdings/status/1HHB": "1HHB.status.json", "holdings/status/4HHB": "4HHB.status.json"} {
		body, err := os.ReadFile(filepath.Join(structures, file))
		if err != nil {
			t.Fatal(err)
		}
		b[at] = string(body)
	}
	return b
}

func executePDB(b dataBank) (code int, out string) {
	var printed bytes.Buffer
	code = verdict(ofPDB.compare(structures, b, &printed, &printed), knownEntries.ask(b, &printed, &printed))
	return code, printed.String()
}

func TestTheRecordedEntryAndTheKnownOnesOfThePDBAreCompared(t *testing.T) {
	const entry, holding = "core/entry/1CRN", "holdings/status/1HHB"
	recorded := theBank(t)
	for name, c := range map[string]struct {
		at, was, is string
		code        int
		says        string
	}{
		"nothing changed":        {code: exitClean, says: "ok     1CRN.entry.json\n"},
		"a new revision":         {entry, `"minor_revision":5,"revision_date"`, `"minor_revision":6,"revision_date"`, exitClean, "ok     1CRN.entry.json\n"},
		"no revision":            {entry, `"minor_revision":5,"revision_date"`, `"revision_date"`, exitDrift, "adapter: result was ok, is now error:missing_column\n"},
		"the entry is not there": {entry, recorded[entry], "", exitFailure, "drift: 1CRN.entry.json: the source did not answer properly, this is not drift: "},
		"another in its place":   {holding, `"4HHB"`, `"2DN2"`, exitDrift, "DRIFT  1HHB, taken out of the PDB for another entry\n         word of the archives: was obsolete, replaced by 4HHB, is now obsolete, replaced by 2DN2\n"},
		"another word for it":    {holding, `"REMOVED"`, `"WITHDRAWN"`, exitDrift, "is now none\nok     1DU8, "},
		"the service is down":    {holding, recorded[holding], "", exitFailure, "drift: 1HHB: an archive did not answer properly, this is not drift: "},
	} {
		b := maps.Clone(recorded)
		if c.at != "" {
			if b[c.at] = strings.Replace(b[c.at], c.was, c.is, 1); b[c.at] == recorded[c.at] {
				t.Fatalf("%s: the recording has no %s", name, c.was)
			}
		}
		code, out := executePDB(b)
		if code != c.code || !strings.Contains(out, c.says) {
			t.Errorf("%s: code %d\n%s", name, code, out)
		}
		if c.at == holding && code == exitDrift && !strings.HasSuffix(out, "\n1 of 4 known entries are no longer what the archives said of them.\n") {
			t.Errorf("%s: the end of the report:\n%s", name, out)
		}
	}
}
