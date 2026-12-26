package dfam

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
	"github.com/colligo-go/colligo/source"
	"github.com/colligo-go/colligo/sourcetest"
	"github.com/colligo-go/colligo/transport"
)

const releases = "https://www.dfam.org/releases/"

type server struct {
	bodies   map[string]string
	err      error
	requests []string
	ranges   []*transport.ByteRange
}

func (s *server) Get(_ context.Context, endpoint secret.Endpoint, asked *transport.ByteRange) (*transport.Response, error) {
	at := strings.TrimPrefix(endpoint.String(), releases)
	s.requests, s.ranges = append(s.requests, at), append(s.ranges, asked)
	if s.err != nil {
		return nil, s.err
	}
	body, ok := s.bodies[at]
	if !ok {
		return nil, &transport.NotFoundError{Endpoint: endpoint, Status: 404}
	}
	return &transport.Response{Status: 206, ContentType: "application/octet-stream", ContentLength: int64(len(body)), Total: int64(len(body)), Body: io.NopCloser(strings.NewReader(body))}, nil
}

func recorded(t *testing.T, name string) string {
	t.Helper()
	body, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

const (
	profiles = "Dfam-curated_only-%d.hmm.gz"
	first    = "ce76eafdbdbbe9e98753d5144c3ab6a3"
	second   = "0123456789abcdef0123456789abcdef"
)

func everyFile(t *testing.T) *server {
	t.Helper()
	return &server{bodies: map[string]string{
		"Dfam_4.0/families/Dfam-RepeatMasker.lib.gz.md5":    recorded(t, "4.0_Dfam-RepeatMasker.lib.gz.md5"),
		"Dfam_4.0/families/RepeatPeps.lib.gz.md5":           recorded(t, "4.0_RepeatPeps.lib.gz.md5"),
		"Dfam_4.0/families/Dfam-curated_only-1.hmm.gz.md5":  first + "  Dfam-curated_only-1.hmm.gz\n",
		"Dfam_3.8/families/Dfam-RepeatMasker.lib.gz.md5sum": recorded(t, "3.8_Dfam-RepeatMasker.lib.gz.md5sum"),
		"Dfam_3.7/families/Dfam_curatedonly.embl.gz.md5sum": recorded(t, "3.7_Dfam_curatedonly.embl.gz.md5sum"),
		"Dfam_4.0/families/Dfam-curated_only-1.embl.gz.md5": "nothing here\n",
		"Dfam_3.9/families/Dfam-curated_only-1.embl.gz.md5": first + "  Dfam-curated_only-1.hmm.gz\n",
		"Dfam_3.9/families/Dfam-RepeatMasker.lib.gz.md5":    "<html></html>\n",
	}}
}

func TestEachFormOfAReleaseIsTheFileWithItsPublishedMD5(t *testing.T) {
	at := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	for accession, want := range map[string]struct {
		id, url, md5, format string
		asset                source.Asset
	}{
		"4.0":           {"Dfam 4.0", "Dfam_4.0/families/Dfam-RepeatMasker.lib.gz", "8095b88e8bb837b310f65d4114a3f91d", "fasta", source.Asset{Kind: "fasta", Release: "Dfam 4.0"}},
		"Dfam 3.8":      {"Dfam 3.8", "Dfam_3.8/families/Dfam-RepeatMasker.lib.gz", "3ba76b2ba7b3c8d70840a6d35320d233", "fasta", source.Asset{Kind: "fasta", Release: "Dfam 3.8"}},
		"4.0-Peptides":  {"Dfam 4.0-peptides", "Dfam_4.0/families/RepeatPeps.lib.gz", "1a8f37dd8c2c098bd80bc30308eefb61", "fasta", source.Asset{}},
		"4.0-hmm":       {"Dfam 4.0-hmm", "Dfam_4.0/families/Dfam-curated_only-1.hmm.gz", first, "hmm", source.Asset{}},
		"dfam_3.7-embl": {"Dfam 3.7-embl", "Dfam_3.7/families/Dfam_curatedonly.embl.gz", "b28f1ae564194df2c6cd94bf9cb0b393", "embl", source.Asset{}},
	} {
		net := everyFile(t)
		fetched, err := New(WithTransport(net), WithClock(func() time.Time { return at })).Fetch(context.Background(), accession)
		if err != nil {
			t.Errorf("%s: %v", accession, err)
			continue
		}
		s, a := fetched.Samples[0], fetched.Samples[0].Artifacts[0]
		if fetched.Experiment != (model.Experiment{ID: want.id, Source: "dfam"}) || s.Accession != want.id || s.Layout != "REFERENCE" || len(s.Artifacts) != 1 || len(fetched.Issues) != 0 {
			t.Errorf("%s: fetched %+v", accession, fetched)
		}
		if a.URL.String() != releases+want.url || a.Name.String() != filepath.Base(want.url) || a.MD5 != want.md5 || a.Format != want.format || a.Size != 0 {
			t.Errorf("%s: artifact %+v", accession, a)
		}
		if asset, ok := New().Asset(fetched, a.Name); asset != want.asset || ok != (want.asset.Kind != "") {
			t.Errorf("%s: asset %+v (%v)", accession, asset, ok)
		}
		if len(fetched.Raw) != 1 || !fetched.Raw[0].FetchedAt.Equal(at) || net.ranges[0] == nil || *net.ranges[0] != (transport.ByteRange{End: -1}) {
			t.Errorf("%s: %d answers of %v, asked as %+v", accession, len(fetched.Raw), net.requests, net.ranges[0])
		}
	}
	if asset, ok := New().Asset(source.Fetched{}, secret.NewName(library)); ok {
		t.Errorf("a library of no release was described: %+v", asset)
	}
}

func TestEveryPartOfTheFamiliesIsOfTheRelease(t *testing.T) {
	net := everyFile(t)
	net.bodies["Dfam_4.0/families/Dfam-curated_only-2.hmm.gz.md5"] = second + "  Dfam-curated_only-2.hmm.gz\n"
	files, err := New(WithTransport(net)).Resolve(context.Background(), model.Sample{Accession: "Dfam 4.0-hmm"})
	if err != nil || len(files) != 2 || files[0].MD5 != first || files[1].MD5 != second || files[1].Name.String() != "Dfam-curated_only-2.hmm.gz" {
		t.Errorf("files %+v (%v)", files, err)
	}
	if last := net.requests[len(net.requests)-1]; len(net.requests) != 3 || last != "Dfam_4.0/families/Dfam-curated_only-3.hmm.gz.md5" {
		t.Errorf("requests %q: the last one asks for a part that is not there", net.requests)
	}

	publish := func(part int) {
		file := fmt.Sprintf(profiles, part)
		net.bodies["Dfam_4.0/families/"+file+".md5"] = second + "  " + file + "\n"
	}
	for part := 2; part <= mostParts; part++ {
		publish(part)
	}
	if files, err := New(WithTransport(net)).Resolve(context.Background(), model.Sample{Accession: "4.0-hmm"}); err != nil || len(files) != mostParts {
		t.Errorf("%d parts (%v), want %d", len(files), err, mostParts)
	}
	publish(mostParts + 1)
	_, err = New(WithTransport(net)).Fetch(context.Background(), "4.0-hmm")
	refusedAs(t, "more parts than any release", err, model.SourceTooLarge)
}

func refusedAs(t *testing.T, about string, err error, kind model.SourceErrorKind) {
	t.Helper()
	var failed *model.SourceError
	if !errors.As(err, &failed) || failed.Kind != kind || failed.Source != "dfam" {
		t.Errorf("%s: %v, want %s", about, err, kind)
	}
}

func TestAnAnswerThatGivesNoMD5IsRefusedAndKept(t *testing.T) {
	for accession, want := range map[string]struct {
		kind         model.SourceErrorKind
		kept, issues int
	}{
		"4.0-embl": {model.SourceNoUsableRuns, 1, 1},
		"3.9-embl": {model.SourceNoUsableRuns, 1, 0},
		"3.9":      {model.SourceNotTabular, 1, 0},
		"4.0-h5":   {model.SourceInvalidAccession, 0, 0},
	} {
		fetched, err := New(WithTransport(everyFile(t))).Fetch(context.Background(), accession)
		refusedAs(t, accession, err, want.kind)
		if len(fetched.Raw) != want.kept || len(fetched.Issues) != want.issues || len(fetched.Samples) != 0 {
			t.Errorf("%s: fetched %+v", accession, fetched)
		}
	}
	_, err := New().Fetch(context.Background(), "4.0")
	refusedAs(t, "without a transport", err, model.SourceNoTransport)
	answer := int64(len(recorded(t, "4.0_Dfam-RepeatMasker.lib.gz.md5")))
	if _, err := New(WithTransport(everyFile(t)), WithMaxResponseBytes(answer)).Fetch(context.Background(), "4.0"); err != nil {
		t.Errorf("an answer of the longest size: %v", err)
	}
	_, err = New(WithTransport(everyFile(t)), WithMaxResponseBytes(answer-1)).Fetch(context.Background(), "4.0")
	refusedAs(t, "a longer answer than any", err, model.SourceTooLarge)
	_, err = New(WithTransport(&server{err: errors.New("connection refused")})).Resolve(context.Background(), model.Sample{Accession: "4.0-hmm"})
	refusedAs(t, "no answer", err, model.SourceUnavailable)
}

func TestAReleaseWithoutThatFileIsNotFound(t *testing.T) {
	for accession, asked := range map[string]int{"3.7": 0, "3.8-peptides": 0, "3.5-hmm": 0, "4.1": 1, "4.1-hmm": 1} {
		net := everyFile(t)
		_, err := New(WithTransport(net)).Fetch(context.Background(), accession)
		var absent *model.NotFoundError
		if !errors.As(err, &absent) || absent.Accession != accession || absent.Source != "dfam" || len(net.requests) != asked {
			t.Errorf("%s: %v after %q", accession, err, net.requests)
		}
	}
}

func TestAReleaseIsReadInItsSpellings(t *testing.T) {
	for text, want := range map[string]Release{
		"4.0": {4, 0, ""}, "Dfam 4.0": {4, 0, ""}, "Dfam_4.0": {4, 0, ""}, " dfam 3.10-HMM ": {3, 10, "hmm"}, "4.0-peptides": {4, 0, "peptides"}, "4.0-embl": {4, 0, "embl"},
	} {
		if got, ok := ParseRelease(text); !ok || got != want {
			t.Errorf("ParseRelease(%q) = %+v, %v", text, got, ok)
		}
	}
	for _, bad := range []string{"", "4", "4.0-", "4.0-full", "v4.0", "4.0.1", "../4.0", "Dfam"} {
		if got, ok := ParseRelease(bad); ok {
			t.Errorf("ParseRelease(%q) = %+v", bad, got)
		}
	}
	later := []Release{{3, 10, "hmm"}, {4, 0, "hmm"}, {10, 1, "hmm"}}
	if i := slices.IndexFunc(later, func(r Release) bool { return !r.since(3, 9) }); i >= 0 {
		t.Errorf("%s is taken for one before 3.9", later[i].Label())
	}
}

func TestTheReleasesComeFromTheSiteOfDfamOrFromAMirror(t *testing.T) {
	if got := New().Hosts(); !slices.Equal(got, []string{"dfam.org", "www.dfam.org"}) {
		t.Errorf("hosts %q", got)
	}
	base, err := secret.NewEndpoint("https://mirror.example/dfam")
	if err != nil {
		t.Fatal(err)
	}
	net := &server{err: errors.New("connection refused")}
	mirror := New(WithTransport(net), WithBaseURL(base))
	mirror.Fetch(context.Background(), "4.0")
	if want := []string{"https://mirror.example/dfam/Dfam_4.0/families/Dfam-RepeatMasker.lib.gz.md5"}; !slices.Equal(net.requests, want) || !slices.Contains(mirror.Hosts(), "mirror.example") {
		t.Errorf("asked %q of the hosts %q", net.requests, mirror.Hosts())
	}
}

func TestTheAdapterPassesTheConformanceSuite(t *testing.T) {
	sourcetest.Run(t, sourcetest.Case{
		New:       func(tr transport.Transport) source.Source { return New(WithTransport(tr)) },
		Found:     "4.0",
		FoundBody: []byte(recorded(t, "4.0_Dfam-RepeatMasker.lib.gz.md5")),
		NotFound:  "4.1",
	})
}
