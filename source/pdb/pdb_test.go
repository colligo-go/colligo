package pdb

import (
	"context"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
	"github.com/colligo-go/colligo/source"
	"github.com/colligo-go/colligo/sourcetest"
	"github.com/colligo-go/colligo/transport"
)

type server struct {
	bodies   map[string]string
	requests []string
}

func (s *server) Get(_ context.Context, endpoint secret.Endpoint, asked *transport.ByteRange) (*transport.Response, error) {
	at := strings.TrimPrefix(endpoint.String(), metadataURL+"/")
	s.requests = append(s.requests, at)
	body, ok := s.bodies[at]
	switch {
	case !ok || asked != nil:
		return nil, &transport.NotFoundError{Endpoint: endpoint, Status: 404}
	case body == "":
		return nil, errors.New("connection refused")
	}
	return &transport.Response{Status: 200, ContentType: "application/json", ContentLength: int64(len(body)), Body: io.NopCloser(strings.NewReader(body))}, nil
}

func recorded(t *testing.T, name string) string {
	t.Helper()
	body, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func refusedAs(t *testing.T, about string, err error, kind model.SourceErrorKind) {
	t.Helper()
	var failed *model.SourceError
	if !errors.As(err, &failed) || failed.Kind != kind || failed.Source != "pdb" {
		t.Errorf("%s: %v, want %s", about, err, kind)
	}
}

func TestAnEntryIsTheFileOfItsLastRevision(t *testing.T) {
	at := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	const file = "pdb_00001crn_xyz_v1-5.cif.gz"
	for _, accession := range []string{"1CRN", "1crn", " pdb_00001crn "} {
		net := &server{bodies: map[string]string{"core/entry/1CRN": recorded(t, "1CRN.entry.json")}}
		adapter := New(WithTransport(net), WithClock(func() time.Time { return at }))
		fetched, err := adapter.Fetch(context.Background(), accession)
		if err != nil {
			t.Fatalf("%q: %v", accession, err)
		}
		s, a := fetched.Samples[0], fetched.Samples[0].Artifacts[0]
		if fetched.Experiment != (model.Experiment{ID: "1CRN", Source: "pdb"}) || s.Accession != "1CRN" || s.ExperimentID != "1CRN" || s.Layout != "REFERENCE" || s.SourceStatus != "public" || len(s.Artifacts) != 1 {
			t.Errorf("%q: experiment %+v, sample %+v", accession, fetched.Experiment, s)
		}
		if a.URL.String() != "https://files-versioned.wwpdb.org/pdb_versioned/data/entries/cr/pdb_00001crn/"+file || a.Name.String() != file || a.Format != "cif" || a.MD5 != "" || a.Size != 0 {
			t.Errorf("%q: artifact %+v", accession, a)
		}
		if entry, ok := adapter.Entry(fetched, a.Name); !ok || entry != (source.Entry{ID: "1CRN", Revision: "1.5"}) {
			t.Errorf("%q: entry %+v (%v)", accession, entry, ok)
		}
		if len(fetched.Raw) != 1 || !fetched.Raw[0].FetchedAt.Equal(at) || len(net.requests) != 1 {
			t.Errorf("%q: %d answers of %q", accession, len(fetched.Raw), net.requests)
		}
	}
	if entry, ok := New().Entry(source.Fetched{}, secret.NewName("4hhb.cif.gz")); ok {
		t.Errorf("a name without a revision was read as %+v", entry)
	}
}

func TestAnAnswerWithoutTheRevisionOfTheEntryIsRefusedAndKept(t *testing.T) {
	entry := recorded(t, "1CRN.entry.json")
	for about, c := range map[string]struct {
		body string
		kind model.SourceErrorKind
	}{
		"a page":            {"<!DOCTYPE html>\n<html></html>\n", model.SourceNotTabular},
		"another entry":     {strings.ReplaceAll(entry, `"rcsb_id":"1CRN"`, `"rcsb_id":"4HHB"`), model.SourceMissingColumn},
		"no entry":          {strings.ReplaceAll(entry, `"rcsb_id":"1CRN"`, `"rcsb_id":""`), model.SourceMissingColumn},
		"no major revision": {strings.Replace(entry, `"major_revision":1,"minor_revision":5,"revision_date"`, `"minor_revision":5,"revision_date"`, 1), model.SourceMissingColumn},
		"no minor revision": {strings.Replace(entry, `"minor_revision":5,"revision_date"`, `"revision_date"`, 1), model.SourceMissingColumn},
		"a negative one":    {strings.Replace(entry, `"minor_revision":5,"revision_date"`, `"minor_revision":-5,"revision_date"`, 1), model.SourceMissingColumn},
	} {
		if c.body == entry {
			t.Fatalf("%s: the recorded answer has no such field", about)
		}
		fetched, err := New(WithTransport(&server{bodies: map[string]string{"core/entry/1CRN": c.body}})).Fetch(context.Background(), "1CRN")
		refusedAs(t, about, err, c.kind)
		if len(fetched.Raw) != 1 || len(fetched.Samples) != 0 {
			t.Errorf("%s: %d answers kept, samples %+v", about, len(fetched.Raw), fetched.Samples)
		}
	}
	_, err := New(WithTransport(&server{})).Fetch(context.Background(), "crambin")
	refusedAs(t, "a name", err, model.SourceInvalidAccession)
	_, err = New().Fetch(context.Background(), "1CRN")
	refusedAs(t, "without a transport", err, model.SourceNoTransport)
	_, _, err = New().Withdrawn(context.Background(), []string{"1CRN"})
	refusedAs(t, "without a transport", err, model.SourceNoTransport)
}

func TestTheArchiveSaysWhatBecameOfAnEntry(t *testing.T) {
	const holding = `{"rcsb_repository_holdings_combined":{"status":"`
	net := &server{bodies: map[string]string{
		"holdings/status/1HHB": recorded(t, "1HHB.status.json"),
		"holdings/status/4HHB": recorded(t, "4HHB.status.json"),
		"holdings/status/1DU8": holding + `REMOVED","status_code":"OBS"}}`,
		"holdings/status/2AOL": holding + `REMOVED","status_code":"TRSF"}}`,
		"holdings/status/27AL": holding + `UNRELEASED","status_code":"HPUB"}}`,
		"holdings/status/9XYZ": holding + `REMOVED","status_code":"OBS","id_code_replaced_by_latest":"<b>"}}`,
	}}
	asked := []string{"4HHB", "1HHB", "1hhb", "1HHB", "1DU8", "2AOL", "27AL", "9XYZ", "3ABC", "SRR0000001"}
	words, raw, err := New(WithTransport(net)).Withdrawn(context.Background(), asked)
	want := map[string]string{"1HHB": "obsolete, replaced by 4HHB", "1hhb": "obsolete, replaced by 4HHB", "1DU8": "obsolete", "2AOL": "transferred to another archive", "9XYZ": "obsolete"}
	if err != nil || !maps.Equal(words, want) || len(raw) != 7 || len(net.requests) != 8 {
		t.Errorf("words %q, %d answers of %q (%v)", words, len(raw), net.requests, err)
	}

	for body, kind := range map[string]model.SourceErrorKind{"": model.SourceUnavailable, "{}": model.SourceNotTabular, "<html>": model.SourceNotTabular} {
		net.bodies["holdings/status/1ZZZ"] = body
		words, _, err = New(WithTransport(net)).Withdrawn(context.Background(), []string{"1ZZZ", "1HHB"})
		refusedAs(t, "the answer "+body, err, kind)
		if words["1HHB"] == "" {
			t.Errorf("the word found before the answer %q is lost", body)
		}
	}
}

func TestAnEntryIsReadInItsForms(t *testing.T) {
	for text, want := range map[string]string{"4HHB": "4HHB", "4hhb": "4HHB", "pdb_00004hhb": "4HHB", "PDB_00004HHB": "4HHB", " 1a2B ": "1A2B"} {
		if got, ok := ParseEntry(text); !ok || got != want {
			t.Errorf("ParseEntry(%q) = %q, %v", text, got, ok)
		}
	}
	for _, bad := range []string{"", "4HH", "4HHBB", "0HHB", "AHHB", "pdb_10004hhb", "pdb_4hhb", "../4", "4HHB/..", "4HH%"} {
		if got, ok := ParseEntry(bad); ok {
			t.Errorf("ParseEntry(%q) = %q", bad, got)
		}
	}
}

func TestTheAdapterPassesTheConformanceSuite(t *testing.T) {
	sourcetest.Run(t, sourcetest.Case{
		New:         func(tr transport.Transport) source.Source { return New(WithTransport(tr)) },
		Found:       "1CRN",
		FoundBody:   []byte(recorded(t, "1CRN.entry.json")),
		MadeFrom:    "1CRN",
		NotFound:    "9ZZZ",
		ContentType: "application/json",
		Sentinel:    "Hendrickson, W.A.",
	})
}
