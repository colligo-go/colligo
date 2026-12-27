package ensembl

import (
	"context"
	"errors"
	"io"
	"maps"
	"os"
	"path"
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

const (
	archive = "https://ftp.ensembl.org/pub/"
	human   = "homo_sapiens-116"
	oldest  = "homo_sapiens-75"
	fly     = "drosophila_melanogaster-116"
)

var folders = map[string]string{KindGTF: "gtf/%s/", KindFASTA: "fasta/%s/dna/", KindTranscripts: "fasta/%s/cdna/"}

type server struct {
	bodies   map[string]string
	ctype    string
	err      error
	requests []string
	ranges   []*transport.ByteRange
}

func (s *server) Get(_ context.Context, endpoint secret.Endpoint, asked *transport.ByteRange) (*transport.Response, error) {
	s.requests, s.ranges = append(s.requests, endpoint.String()), append(s.ranges, asked)
	if s.err != nil {
		return nil, s.err
	}
	body, ok := s.bodies[endpoint.String()]
	if !ok {
		return nil, &transport.NotFoundError{Endpoint: endpoint, Status: 404}
	}
	return &transport.Response{Status: 206, ContentType: s.ctype, ContentLength: int64(len(body)), Total: int64(len(body)), Body: io.NopCloser(strings.NewReader(body))}, nil
}

func folder(accession, kind string) string {
	r, _ := ParseRelease(accession)
	return archive + "release-" + strings.TrimPrefix(r.ID(), r.Species+"-") + "/" + strings.Replace(folders[kind], "%s", r.Species, 1)
}

func recorded(t *testing.T, accession, kind string) string {
	t.Helper()
	what := map[string]string{KindGTF: "gtf", KindFASTA: "dna", KindTranscripts: "cdna"}[kind]
	body, err := os.ReadFile(filepath.Join("testdata", strings.Replace(accession, "-", "_", 1)+"."+what+".CHECKSUMS"))
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func serving(t *testing.T, accession string, kinds ...string) *server {
	t.Helper()
	bodies := map[string]string{}
	for _, kind := range kinds {
		bodies[folder(accession, kind)+"CHECKSUMS"] = recorded(t, accession, kind)
	}
	return &server{bodies: bodies}
}

type file struct {
	url, sum, format string
	asset            source.Asset
}

func filesOf(t *testing.T, fetched source.Fetched) []file {
	t.Helper()
	var out []file
	for _, a := range fetched.Samples[0].Artifacts {
		asset, ok := New().Asset(fetched, a.Name)
		if !ok || a.Size != 0 || a.MD5 != "" || a.SHA256 != "" || a.SourceStatus != "public" || a.Name.String() != path.Base(a.URL.String()) {
			t.Errorf("artifact %+v, asset %+v (%v)", a, asset, ok)
		}
		out = append(out, file{a.URL.String(), a.BSDSum, a.Format, asset})
	}
	return out
}

func TestARecordedReleaseDeclaresTheAnnotationAndTheGenomeOfTheSpecies(t *testing.T) {
	at := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		accession string
		files     []file
	}{
		{human, []file{
			{"Homo_sapiens.GRCh38.116.gtf.gz", "49151 137815", "gtf", source.Asset{Kind: KindGTF, Assembly: "GRCh38", Release: "Ensembl 116"}},
			{"Homo_sapiens.GRCh38.dna.primary_assembly.fa.gz", "22450 861294", "fasta", source.Asset{Kind: KindFASTA, Assembly: "GRCh38", Release: "Ensembl 116"}},
		}},
		{oldest, []file{
			{"Homo_sapiens.GRCh37.75.gtf.gz", "00743 38422", "gtf", source.Asset{Kind: KindGTF, Assembly: "GRCh37", Release: "Ensembl 75"}},
			{"Homo_sapiens.GRCh37.75.dna.primary_assembly.fa.gz", "37603 849542", "fasta", source.Asset{Kind: KindFASTA, Assembly: "GRCh37", Release: "Ensembl 75"}},
		}},
		{fly, []file{
			{"Drosophila_melanogaster.BDGP6.54.63.gtf.gz", "10582 6962", "gtf", source.Asset{Kind: KindGTF, Assembly: "BDGP6.54", Release: "Ensembl 116"}},
			{"Drosophila_melanogaster.BDGP6.54.dna.toplevel.fa.gz", "41178 42276", "fasta", source.Asset{Kind: KindFASTA, Assembly: "BDGP6.54", Release: "Ensembl 116"}},
		}},
	} {
		net := serving(t, c.accession, KindGTF, KindFASTA)
		fetched, err := New(WithTransport(net), WithClock(func() time.Time { return at })).Fetch(context.Background(), c.accession)
		if err != nil {
			t.Fatalf("%s: %v", c.accession, err)
		}
		c.files[0].url, c.files[1].url = folder(c.accession, KindGTF)+c.files[0].url, folder(c.accession, KindFASTA)+c.files[1].url
		if got := filesOf(t, fetched); !slices.Equal(got, c.files) {
			t.Errorf("%s: files\n%+v\nwant\n%+v", c.accession, got, c.files)
		}
		s := fetched.Samples[0]
		if fetched.Experiment != (model.Experiment{ID: c.accession, Source: "ensembl"}) || len(fetched.Samples) != 1 || s.Accession != c.accession || s.ExperimentID != c.accession || s.Layout != "REFERENCE" || len(fetched.Issues) != 0 {
			t.Errorf("%s: fetched %+v", c.accession, fetched)
		}
		if len(fetched.Raw) != 2 || !fetched.Raw[0].FetchedAt.Equal(at) || len(net.requests) != 2 {
			t.Errorf("%s: %d answers of %v", c.accession, len(fetched.Raw), net.requests)
		}
		for i, asked := range net.ranges {
			if asked == nil || *asked != (transport.ByteRange{End: -1}) {
				t.Errorf("%s was asked as %+v: it is a file, served without a media type", net.requests[i], asked)
			}
		}
	}
}

func TestOnlyTheFoldersOfTheAssetsAskedForAreRead(t *testing.T) {
	net := serving(t, human, KindTranscripts)
	fetched, err := New(WithTransport(net), WithAssets(KindTranscripts)).Fetch(context.Background(), "Homo_sapiens-116")
	if err != nil {
		t.Fatal(err)
	}
	want := []file{{folder(human, KindTranscripts) + "Homo_sapiens.GRCh38.cdna.all.fa.gz", "22380 179589", "fasta", source.Asset{Kind: KindTranscripts, Assembly: "GRCh38", Release: "Ensembl 116"}}}
	if got := filesOf(t, fetched); !slices.Equal(got, want) || len(net.requests) != 1 || fetched.Experiment.ID != human {
		t.Errorf("%s has %+v after %v", fetched.Experiment.ID, got, net.requests)
	}
}

func TestAFileThatIsNoAssetOfTheReleaseIsNotDescribed(t *testing.T) {
	fetched := source.Fetched{Experiment: model.Experiment{ID: human}}
	for _, name := range []string{
		"Homo_sapiens.GRCh38.116.chr.gtf.gz", "Homo_sapiens.GRCh38.116.chr_patch_hapl_scaff.gtf.gz", "Homo_sapiens.GRCh38.116.abinitio.gtf.gz",
		"Homo_sapiens.GRCh38.dna_sm.primary_assembly.fa.gz", "Homo_sapiens.GRCh38.dna_rm.toplevel.fa.gz", "Homo_sapiens.GRCh38.dna.chromosome.1.fa.gz",
		"Homo_sapiens.GRCh38.cdna.abinitio.fa.gz", "README",
	} {
		if asset, ok := New().Asset(fetched, secret.NewName(name)); ok {
			t.Errorf("%s was taken for an asset: %+v", name, asset)
		}
	}
	if asset, ok := New().Asset(source.Fetched{}, secret.NewName("Homo_sapiens.GRCh38.116.gtf.gz")); ok {
		t.Errorf("a file of no release was described: %+v", asset)
	}
	if asset, ok := New().Asset(fetched, secret.NewName("Homo_sapiens.T2T.116.dna.toplevel.fa.gz")); !ok || asset.Assembly != "T2T.116" {
		t.Errorf("after release 75 the names have no release, so the assembly is T2T.116: %+v (%v)", asset, ok)
	}
}

func TestAMirrorIsAskedInPlaceOfTheArchive(t *testing.T) {
	base, err := secret.NewEndpoint("https://mirror.example/ensembl")
	if err != nil {
		t.Fatal(err)
	}
	net := &server{err: errors.New("connection refused")}
	mirror := New(WithTransport(net), WithBaseURL(base))
	mirror.Fetch(context.Background(), human)
	if want := []string{"https://mirror.example/ensembl/release-116/gtf/homo_sapiens/CHECKSUMS"}; !slices.Equal(net.requests, want) || !slices.Equal(mirror.Hosts(), []string{"mirror.example"}) {
		t.Errorf("asked %q of the hosts %q", net.requests, mirror.Hosts())
	}
}

func TestAReleaseIsReadInItsSpellings(t *testing.T) {
	for text, want := range map[string]Release{
		"homo_sapiens-116": {"homo_sapiens", 116}, " Homo_sapiens-75 ": {"homo_sapiens", 75},
		"mus_musculus_129s1svimj-116": {"mus_musculus_129s1svimj", 116}, "gasterosteus_aculeatus_gca006229185v1-116": {"gasterosteus_aculeatus_gca006229185v1", 116},
	} {
		if got, ok := ParseRelease(text); !ok || got != want {
			t.Errorf("ParseRelease(%q) = %+v, %v", text, got, ok)
		}
	}
	for _, bad := range []string{"", "116", "human-116", "homo_sapiens", "homo_sapiens-", "homo_sapiens-0", "homo_sapiens-0116", "homo_sapiens-1160", "homo_sapiens/../x-116", "homo_sapiens-116/..", "_sapiens-116", "homo_-116"} {
		if got, ok := ParseRelease(bad); ok {
			t.Errorf("ParseRelease(%q) = %+v", bad, got)
		}
	}
	for _, text := range []string{"Ensembl 116", "ensembl-116", "ENSEMBL116", "ensembl:116"} {
		if got, ok := ParseLabel(text); !ok || got != "Ensembl 116" {
			t.Errorf("ParseLabel(%q) = %q, %v", text, got, ok)
		}
	}
	for _, bad := range []string{"", "116", "Ensembl", "Ensembl 0", "Ensembl M36", "Ensembl Genomes 63", "GENCODE 44"} {
		if got, ok := ParseLabel(bad); ok {
			t.Errorf("ParseLabel(%q) = %q", bad, got)
		}
	}
}

func TestAListThatCannotBeUsedIsRefusedAndKept(t *testing.T) {
	const list = "CHECKSUMS"
	annotation, genome := folder(human, KindGTF)+list, folder(human, KindFASTA)+list
	for _, c := range []struct {
		about  string
		change func(*server)
		opts   []Option
		kind   model.SourceErrorKind
		detail string
		kept   int
	}{
		{"no annotation of the whole genome", func(s *server) {
			s.bodies[annotation] = "31909 137737 Homo_sapiens.GRCh38.116.chr.gtf.gz\n"
		}, nil, model.SourceNoUsableRuns, "the CHECKSUMS of Ensembl 116 lists 0 files as the gtf of the whole genome of homo_sapiens, expected 1", 1},
		{"two annotations", func(s *server) { s.bodies[annotation] += "00001 1 Homo_sapiens.GRCh37.116.gtf.gz\n" }, nil, model.SourceNoUsableRuns, "lists 2 files as the gtf", 1},
		{"no genome", func(s *server) { s.bodies[genome] = "18525 468971 Homo_sapiens.GRCh38.dna_rm.primary_assembly.fa.gz\n" }, nil, model.SourceNoUsableRuns, "lists 0 files as the fasta", 2},
		{"a page in place of the list", func(s *server) { s.bodies[annotation] = "<!DOCTYPE HTML>\n<html></html>\n" }, nil, model.SourceNotTabular, "expected CHECKSUMS", 1},
		{"a list larger than any", func(*server) {}, []Option{WithMaxResponseBytes(200)}, model.SourceTooLarge, "exceeds 200 bytes", 0},
		{"no answer", func(s *server) { s.err = errors.New("connection refused") }, nil, model.SourceUnavailable, "", 0},
		{"an asset that Ensembl does not have", func(*server) {}, []Option{WithAssets("gff3")}, model.SourceInvalidAccession, `asset "gff3" is none of gtf, fasta, transcripts`, 0},
	} {
		net := serving(t, human, KindGTF, KindFASTA)
		c.change(net)
		fetched, err := New(append([]Option{WithTransport(net)}, c.opts...)...).Fetch(context.Background(), human)
		var failed *model.SourceError
		if !errors.As(err, &failed) || failed.Kind != c.kind || !strings.Contains(failed.Detail, c.detail) || len(fetched.Raw) != c.kept || len(fetched.Samples) != 0 {
			t.Errorf("%s: %v, with %d answers kept", c.about, err, len(fetched.Raw))
		}
	}
}

func TestAReleaseThatThisArchiveDoesNotHaveIsNotFound(t *testing.T) {
	net := serving(t, human, KindGTF, KindFASTA)
	delete(net.bodies, folder(human, KindFASTA)+"CHECKSUMS")
	fetched, err := New(WithTransport(net)).Fetch(context.Background(), human)
	var absent *model.NotFoundError
	if !errors.As(err, &absent) || absent.Accession != human || absent.Source != "ensembl" || len(fetched.Raw) != 1 {
		t.Errorf("%v, with %d answers", err, len(fetched.Raw))
	}
	for accession, kind := range map[string]model.SourceErrorKind{"116": model.SourceInvalidAccession, human: model.SourceNoTransport} {
		var failed *model.SourceError
		if _, err := New().Fetch(context.Background(), accession); !errors.As(err, &failed) || failed.Kind != kind {
			t.Errorf("%s without a transport: %v", accession, err)
		}
	}
}

func TestALineThatCannotBeUsedIsAnIssueOfItsRelease(t *testing.T) {
	net := serving(t, human, KindGTF, KindFASTA)
	for url := range maps.Clone(net.bodies) {
		net.bodies[url] += "not a line\n"
	}
	fetched, err := New(WithTransport(net)).Fetch(context.Background(), human)
	if err != nil || len(fetched.Issues) != 2 || fetched.Issues[0].Code != "checksums_line_malformed" || len(fetched.Samples[0].Artifacts) != 2 {
		t.Errorf("issues %+v (%v)", fetched.Issues, err)
	}
}

func TestResolveReturnsTheFilesOfTheRelease(t *testing.T) {
	src := New(WithTransport(serving(t, human, KindGTF, KindFASTA)))
	if files, err := src.Resolve(context.Background(), model.Sample{Accession: human}); err != nil || len(files) != 2 || files[0].BSDSum != "49151 137815" {
		t.Errorf("resolved %+v (%v)", files, err)
	}
	if _, err := src.Resolve(context.Background(), model.Sample{Accession: "116"}); err == nil {
		t.Error("a release of no species resolved")
	}
}

func TestTheAdapterPassesTheConformanceSuite(t *testing.T) {
	sourcetest.Run(t, sourcetest.Case{
		New:       func(tr transport.Transport) source.Source { return New(WithTransport(tr)) },
		Found:     human,
		FoundBody: []byte(recorded(t, human, KindGTF) + recorded(t, human, KindFASTA)),
		NotFound:  "homo_sapiens-117",
	})
}
