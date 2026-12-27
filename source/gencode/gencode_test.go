package gencode

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/colligo-go/colligo/internal/identity"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
	"github.com/colligo-go/colligo/source"
	"github.com/colligo-go/colligo/sourcetest"
	"github.com/colligo-go/colligo/transport"
)

type files struct {
	bodies   map[string][]byte
	status   int
	start    int64
	total    int64
	ctype    string
	err      error
	requests []string
	ranges   []*transport.ByteRange
}

func (f *files) Get(_ context.Context, endpoint secret.Endpoint, rng *transport.ByteRange) (*transport.Response, error) {
	f.requests = append(f.requests, endpoint.String())
	f.ranges = append(f.ranges, rng)
	if f.err != nil {
		return nil, f.err
	}
	body, ok := f.bodies[endpoint.String()]
	if !ok {
		return nil, &transport.NotFoundError{Endpoint: endpoint, Status: 404}
	}
	status := 200
	if f.status != 0 {
		status = f.status
	}
	total := int64(len(body))
	if f.total != 0 {
		total = f.total
	}
	return &transport.Response{Status: status, Start: f.start, ContentType: f.ctype, ContentLength: int64(len(body)), Total: total, Body: io.NopCloser(strings.NewReader(string(body)))}, nil
}

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	body, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return body
}

const human44 = "https://ftp.ebi.ac.uk/pub/databases/gencode/Gencode_human/release_44/"

func serving(t *testing.T, url, name string) *files {
	return &files{bodies: map[string][]byte{url + "MD5SUMS": fixture(t, name)}}
}

var fixed = func() time.Time { return time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC) }

func TestARecordedReleaseDeclaresTheAnnotationAndTheGenome(t *testing.T) {
	net := serving(t, human44, "human_44.MD5SUMS")
	fetched, err := New(WithTransport(net), WithClock(fixed)).Fetch(context.Background(), "GENCODE 44")
	if err != nil {
		t.Fatal(err)
	}
	if fetched.Experiment.ID != "GENCODE 44" || fetched.Experiment.Source != "gencode" || len(fetched.Samples) != 1 || len(fetched.Raw) != 1 {
		t.Fatalf("fetched %+v", fetched)
	}
	if net.ranges[0] == nil || net.ranges[0].Start != 0 || net.ranges[0].End != -1 {
		t.Fatalf("MD5SUMS was asked as %+v: it is a file, served without a media type", net.ranges[0])
	}
	s := fetched.Samples[0]
	if s.Accession != "GENCODE 44" || len(s.Artifacts) != 2 {
		t.Fatalf("sample %+v", s)
	}
	want := map[string]string{
		human44 + "gencode.v44.annotation.gtf.gz":        "ee330cfe6d0654ba9b9cf434d5c1bfb1",
		human44 + "GRCh38.primary_assembly.genome.fa.gz": "9c3fc2ca260a767530dddb0f26721a6b",
	}
	for _, a := range s.Artifacts {
		if want[a.URL.String()] != a.MD5 || a.Size != 0 || a.Name.String() != filepath.Base(a.URL.String()) {
			t.Fatalf("artifact %+v", a)
		}
	}
	if s.Artifacts[0].Format != "gtf" || s.Artifacts[1].Format != "fasta" {
		t.Fatalf("formats %s %s", s.Artifacts[0].Format, s.Artifacts[1].Format)
	}
	asset, ok := New().Asset(fetched, secret.NewName("GRCh38.primary_assembly.genome.fa.gz"))
	if !ok || asset != (source.Asset{Kind: KindFASTA, Assembly: "GRCh38", Release: "GENCODE 44"}) {
		t.Fatalf("asset %+v (%v)", asset, ok)
	}
}

func TestTheAssemblyComesFromMD5SUMSWhenTheGenomeIsNotAsked(t *testing.T) {
	fetched, err := New(WithTransport(serving(t, human44, "human_44.MD5SUMS")), WithAssets(KindGTF, KindTranscripts)).Fetch(context.Background(), "44")
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range fetched.Samples[0].Artifacts {
		if asset, ok := New().Asset(fetched, a.Name); !ok || asset.Assembly != "GRCh38" {
			t.Fatalf("%s is %+v (%v) without the genome among the declared files", a.Name, asset, ok)
		}
	}
}

const human19 = "https://ftp.ebi.ac.uk/pub/databases/gencode/Gencode_human/release_19/"

func TestAReleaseWithoutAGenomeOfThePrimaryAssemblyGivesItsAnnotation(t *testing.T) {
	fetched, err := New(WithTransport(serving(t, human19, "human_19.MD5SUMS")), WithAssets(KindGTF)).Fetch(context.Background(), "19")
	if err != nil {
		t.Fatal(err)
	}
	files := fetched.Samples[0].Artifacts
	if len(files) != 1 || files[0].Name.String() != "gencode.v19.annotation.gtf.gz" || files[0].MD5 != "bd83e28270e595d3bde6bfcb21c9748f" {
		t.Fatalf("files %+v", files)
	}
	if asset, ok := New().Asset(fetched, files[0].Name); !ok || asset.Assembly != "GRCh37" {
		t.Errorf("asset %+v (%v)", asset, ok)
	}

	_, err = New(WithTransport(serving(t, human19, "human_19.MD5SUMS"))).Fetch(context.Background(), "19")
	var failed *model.SourceError
	if !errors.As(err, &failed) || failed.Kind != model.SourceNoUsableRuns || !strings.Contains(failed.Detail, "lists no genome of the primary assembly, which GENCODE publishes since releases 22 and M5") {
		t.Errorf("with the genome: %v", err)
	}
}

func TestAReleaseWhoseListNamesNoGenomeIsRefusedBeforeAnyDownload(t *testing.T) {
	net := serving(t, human19, "human_19.MD5SUMS")
	list := human19 + "MD5SUMS"
	net.bodies[list] = []byte(strings.ReplaceAll(string(net.bodies[list]), "GRCh37.p13.genome.fa.gz", "GRCh37.p13.other.fa.gz"))
	_, err := New(WithTransport(net), WithAssets(KindGTF)).Fetch(context.Background(), "19")
	var failed *model.SourceError
	if !errors.As(err, &failed) || failed.Kind != model.SourceNoUsableRuns || !strings.Contains(failed.Detail, "names no genome") || len(net.requests) != 1 {
		t.Errorf("%d requests (%v)", len(net.requests), err)
	}
}

func TestTheRecordedChecksumsAreTheOnesIdentifyKnows(t *testing.T) {
	known, err := identity.KnownChecksums()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ release, url, fixture string }{
		{"GENCODE 44", human44, "human_44.MD5SUMS"},
		{"GENCODE M33", "https://ftp.ebi.ac.uk/pub/databases/gencode/Gencode_mouse/release_M33/", "mouse_M33.MD5SUMS"},
	} {
		fetched, err := New(WithTransport(serving(t, c.url, c.fixture)), WithAssets(KindGTF, KindFASTA, KindTranscripts)).Fetch(context.Background(), c.release)
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range fetched.Samples[0].Artifacts {
			entry, ok := identity.RecognizeChecksum(a.MD5, known)
			if !ok || entry.Asset != a.Name.String() || !strings.HasSuffix(entry.Label, strings.TrimPrefix(c.release, "GENCODE ")) {
				t.Fatalf("%s: %s is %+v in the identity table", c.release, a.Name, entry)
			}
		}
	}
}

func TestAMouseReleaseHasItsOwnDirectoryAndGenome(t *testing.T) {
	url := "https://ftp.ebi.ac.uk/pub/databases/gencode/Gencode_mouse/release_M33/"
	fetched, err := New(WithTransport(serving(t, url, "mouse_M33.MD5SUMS"))).Fetch(context.Background(), "M33")
	if err != nil {
		t.Fatal(err)
	}
	arts := fetched.Samples[0].Artifacts
	if fetched.Experiment.ID != "GENCODE M33" || arts[0].Name.String() != "gencode.vM33.annotation.gtf.gz" || arts[1].Name.String() != "GRCm39.primary_assembly.genome.fa.gz" {
		t.Fatalf("fetched %+v", fetched)
	}
	asset, ok := New().Asset(fetched, secret.NewName("gencode.vM33.annotation.gtf.gz"))
	if release, _ := ParseRelease("M33"); !ok || asset != (source.Asset{Kind: KindGTF, Assembly: "GRCm39", Release: "GENCODE M33"}) || release.Organism() != "mouse" {
		t.Fatalf("asset %+v (%v)", asset, ok)
	}
}

func TestTheTranscriptsCanBeAskedForInstead(t *testing.T) {
	fetched, err := New(WithTransport(serving(t, human44, "human_44.MD5SUMS")), WithAssets(KindTranscripts)).Fetch(context.Background(), "44")
	if err != nil {
		t.Fatal(err)
	}
	a := fetched.Samples[0].Artifacts
	if len(a) != 1 || a[0].Name.String() != "gencode.v44.transcripts.fa.gz" || a[0].MD5 != "a30369535731a2fdaa6add9b3530756a" {
		t.Fatalf("artifacts %+v", a)
	}
	if asset, ok := New().Asset(fetched, a[0].Name); !ok || asset.Kind != KindTranscripts {
		t.Fatalf("asset %+v (%v)", asset, ok)
	}
	for _, other := range []string{"gencode.v44.annotation.gff3.gz", "gencode.v45.annotation.gtf.gz"} {
		if asset, ok := New().Asset(fetched, secret.NewName(other)); ok {
			t.Fatalf("%s was taken for an asset that the adapter declares: %+v", other, asset)
		}
	}
	unnamed := source.Fetched{Experiment: model.Experiment{ID: "GENCODE 44"}}
	if asset, ok := New().Asset(unnamed, secret.NewName("gencode.v44.annotation.gtf.gz")); ok {
		t.Fatalf("an annotation without an assembly was described: %+v", asset)
	}
	if asset, ok := New().Asset(source.Fetched{Raw: fetched.Raw}, secret.NewName("gencode.v44.annotation.gtf.gz")); ok {
		t.Fatalf("an annotation without a release was described: %+v", asset)
	}
}

func TestReleasesAreReadInEveryUsualSpelling(t *testing.T) {
	for text, want := range map[string]Release{
		"GENCODE 44": {Number: "44"}, "gencode:44": {Number: "44"}, "44": {Number: "44"}, "v44": {Number: "44"},
		"GENCODE M33": {Number: "M33", Mouse: true}, "M33": {Number: "M33", Mouse: true}, " gencode-M7 ": {Number: "M7", Mouse: true},
	} {
		got, ok := ParseRelease(text)
		if !ok || got != want {
			t.Errorf("ParseRelease(%q) = %+v, %v", text, got, ok)
		}
	}
	for _, bad := range []string{"", "GENCODE", "044", "H44", "44a", "SRR1", "GENCODE 44; rm", "../44", "4444"} {
		if _, ok := ParseRelease(bad); ok {
			t.Errorf("ParseRelease(%q) accepted", bad)
		}
	}
}

func sourceError(t *testing.T, err error, kind model.SourceErrorKind) {
	t.Helper()
	var sourceErr *model.SourceError
	if !errors.As(err, &sourceErr) || sourceErr.Kind != kind {
		t.Fatalf("error %v, want %s", err, kind)
	}
}

func TestFailuresKeepTheResponseThatFailed(t *testing.T) {
	ctx := context.Background()
	_, err := New(WithTransport(&files{})).Fetch(ctx, "not a release")
	sourceError(t, err, model.SourceInvalidAccession)
	_, err = New().Fetch(ctx, "44")
	sourceError(t, err, model.SourceNoTransport)
	_, err = New(WithTransport(&files{}), WithAssets("gff3")).Fetch(ctx, "44")
	sourceError(t, err, model.SourceInvalidAccession)

	var nf *model.NotFoundError
	if _, err := New(WithTransport(&files{bodies: map[string][]byte{}})).Fetch(ctx, "99"); !errors.As(err, &nf) {
		t.Fatalf("a release that does not exist gave %v", err)
	}
	empty := &files{bodies: map[string][]byte{human44 + "MD5SUMS": []byte("\n")}}
	fetched, err := New(WithTransport(empty)).Fetch(ctx, "44")
	if !errors.As(err, &nf) || len(fetched.Raw) != 1 {
		t.Fatalf("an empty MD5SUMS gave %v with %d raw responses", err, len(fetched.Raw))
	}

	html := &files{bodies: map[string][]byte{human44 + "MD5SUMS": fixture(t, "html.synthetic.html")}}
	fetched, err = New(WithTransport(html)).Fetch(ctx, "44")
	sourceError(t, err, model.SourceNotTabular)
	if len(fetched.Raw) != 1 {
		t.Fatal("the html response was not kept")
	}
	typed := &files{bodies: map[string][]byte{human44 + "MD5SUMS": []byte("x")}, ctype: "text/html"}
	_, err = New(WithTransport(typed)).Fetch(ctx, "44")
	sourceError(t, err, model.SourceNotTabular)

	ranged := serving(t, human44, "human_44.MD5SUMS")
	ranged.status = 206
	if _, err := New(WithTransport(ranged)).Fetch(ctx, "44"); err != nil {
		t.Fatalf("a 206 from byte 0 holding the whole file gave %v", err)
	}
	partial := serving(t, human44, "human_44.MD5SUMS")
	partial.status, partial.start = 206, 10
	_, err = New(WithTransport(partial)).Fetch(ctx, "44")
	sourceError(t, err, model.SourceUnexpectedStatus)
	short := serving(t, human44, "human_44.MD5SUMS")
	short.status, short.total = 206, 1<<20
	_, err = New(WithTransport(short)).Fetch(ctx, "44")
	sourceError(t, err, model.SourceUnexpectedStatus)
	odd := serving(t, human44, "human_44.MD5SUMS")
	odd.status = 203
	_, err = New(WithTransport(odd)).Fetch(ctx, "44")
	sourceError(t, err, model.SourceUnexpectedStatus)

	_, err = New(WithTransport(serving(t, human44, "human_44.MD5SUMS")), WithMaxResponseBytes(100)).Fetch(ctx, "44")
	sourceError(t, err, model.SourceTooLarge)

	down := &files{err: errors.New("connection refused")}
	fetched, err = New(WithTransport(down)).Fetch(ctx, "44")
	sourceError(t, err, model.SourceUnavailable)
	if len(fetched.Raw) != 0 {
		t.Fatal("a response that never came was recorded")
	}

	_, err = New(WithTransport(serving(t, "https://ftp.ebi.ac.uk/pub/databases/gencode/Gencode_mouse/release_M33/", "mouse_M33.MD5SUMS")), WithAssets(KindTranscripts)).Fetch(ctx, "M33")
	if err != nil {
		t.Fatal(err)
	}
}

func TestADefectiveLineIsAnIssueAndNeverAFile(t *testing.T) {
	net := serving(t, human44, "malformed.synthetic.MD5SUMS")
	fetched, err := New(WithTransport(net)).Fetch(context.Background(), "44")
	if err != nil {
		t.Fatal(err)
	}
	codes := map[string]bool{}
	for _, issue := range fetched.Issues {
		codes[issue.Code] = true
		if issue.Severity != model.Blocking {
			t.Fatalf("issue %+v", issue)
		}
	}
	if !codes["md5sums_line_malformed"] || !codes["md5sums_name_unsafe"] {
		t.Fatalf("issues %+v", fetched.Issues)
	}
	for _, a := range fetched.Samples[0].Artifacts {
		if strings.Contains(a.URL.String(), "escape") {
			t.Fatal("a name outside the release became a file")
		}
	}
	repeated := &files{bodies: map[string][]byte{human44 + "MD5SUMS": []byte("0123456789abcdef0123456789abcdef  gencode.v44.annotation.gtf.gz\nfedcba9876543210fedcba9876543210  gencode.v44.annotation.gtf.gz\n9c3fc2ca260a767530dddb0f26721a6b  GRCh38.primary_assembly.genome.fa.gz\n")}}
	_, err = New(WithTransport(repeated)).Fetch(context.Background(), "44")
	sourceError(t, err, model.SourceNoUsableRuns)
	broken := &files{bodies: map[string][]byte{human44 + "MD5SUMS": []byte("nothing here\nor here\n")}}
	_, err = New(WithTransport(broken)).Fetch(context.Background(), "44")
	sourceError(t, err, model.SourceNoUsableRuns)
}

func TestResolveReturnsTheFilesOfTheRelease(t *testing.T) {
	src := New(WithTransport(serving(t, human44, "human_44.MD5SUMS")))
	arts, err := src.Resolve(context.Background(), model.Sample{Accession: "GENCODE 44"})
	if err != nil || len(arts) != 2 {
		t.Fatalf("resolved %+v (%v)", arts, err)
	}
	if _, err := src.Resolve(context.Background(), model.Sample{Accession: "bogus"}); err == nil {
		t.Fatal("a bogus release resolved")
	}
	if src.ID() != "gencode" {
		t.Fatal("id")
	}
}

func TestTheAdapterPassesTheConformanceSuite(t *testing.T) {
	sourcetest.Run(t, sourcetest.Case{
		New:          func(tr transport.Transport) source.Source { return New(WithTransport(tr)) },
		Found:        "GENCODE 44",
		FoundBody:    fixture(t, "human_44.MD5SUMS"),
		NotFound:     "GENCODE 44",
		NotFoundBody: []byte("\n"),
	})
}
