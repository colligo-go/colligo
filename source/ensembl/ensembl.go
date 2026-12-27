// Package ensembl is the adapter of the releases of Ensembl: the metadata is the
// official CHECKSUMS of each folder of a species, and the files are the assets
// asked for, DefaultAssets when none is.
package ensembl

import (
	"context"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/colligo-go/colligo/internal/listing"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
	"github.com/colligo-go/colligo/source"
	"github.com/colligo-go/colligo/transport"
)

const (
	sourceID           = "ensembl"
	defaultBase        = "https://ftp.ensembl.org/pub"
	defaultMaxResponse = 1 << 20
	checksumFile       = "CHECKSUMS"
	lastNumberedNames  = 75
)

// Asset kinds are the values of reference_assets.asset_kind that this adapter
// serves.
const (
	KindGTF         = "gtf"
	KindFASTA       = "fasta"
	KindTranscripts = "transcripts"
)

// DefaultAssets are the files a release declares when no asset is asked for: the
// annotation of the species and its genome.
var DefaultAssets = []string{KindGTF, KindFASTA}

type asset struct {
	folder string
	format string
	names  []*regexp.Regexp
}

var (
	releasePattern = regexp.MustCompile(`^([a-z][a-z0-9]*(?:_[a-z0-9]+)+)-([1-9][0-9]{0,2})$`)
	labelPattern   = regexp.MustCompile(`^(?i)ensembl[ _:-]*([1-9][0-9]{0,2})$`)
	sumLine        = regexp.MustCompile(`^([0-9]{5}) +([0-9]+)[ \t]+(\S+)$`)

	annotation      = regexp.MustCompile(`^[^.]+\.(.+)\.[0-9]+\.gtf\.gz$`)
	primaryAssembly = regexp.MustCompile(`^[^.]+\.(.+)\.dna\.primary_assembly\.fa\.gz$`)
	topLevel        = regexp.MustCompile(`^[^.]+\.(.+)\.dna\.toplevel\.fa\.gz$`)
	transcripts     = regexp.MustCompile(`^[^.]+\.(.+)\.cdna\.all\.fa\.gz$`)

	assets = map[string]asset{
		KindGTF:         {"gtf/%s", "gtf", []*regexp.Regexp{annotation}},
		KindFASTA:       {"fasta/%s/dna", "fasta", []*regexp.Regexp{primaryAssembly, topLevel}},
		KindTranscripts: {"fasta/%s/cdna", "fasta", []*regexp.Regexp{transcripts}},
	}
)

// Release is a release of one species, as homo_sapiens and 116.
type Release struct {
	Species string
	Number  int
}

// Label is the release as [reference] release takes it: "Ensembl 116".
func (r Release) Label() string { return label(strconv.Itoa(r.Number)) }

func label(number string) string { return "Ensembl " + number }

// ID is the release of the species as an accession: "homo_sapiens-116".
func (r Release) ID() string { return fmt.Sprintf("%s-%d", r.Species, r.Number) }

// ParseRelease reads "homo_sapiens-116", in any letter case.
func ParseRelease(text string) (Release, bool) {
	m := releasePattern.FindStringSubmatch(strings.ToLower(strings.TrimSpace(text)))
	if m == nil {
		return Release{}, false
	}
	number, err := strconv.Atoi(m[2])
	return Release{Species: m[1], Number: number}, err == nil
}

// ParseLabel reads a release without its species, such as "Ensembl 116" or
// "ensembl-116", and returns its Label.
func ParseLabel(text string) (string, bool) {
	m := labelPattern.FindStringSubmatch(strings.TrimSpace(text))
	if m == nil {
		return "", false
	}
	return label(m[1]), true
}

type Source struct {
	transport   transport.Transport
	base        secret.Endpoint
	maxResponse int64
	now         func() time.Time
	assets      []string
}

type Option func(*Source)

func WithTransport(t transport.Transport) Option {
	return func(s *Source) { s.transport = t }
}

// WithBaseURL asks another address in place of
// https://ftp.ensembl.org/pub, such as the one of a test.
func WithBaseURL(base secret.Endpoint) Option {
	return func(s *Source) { s.base = base }
}

// WithMaxResponseBytes refuses an answer of more than n bytes. It is 1 MiB when this
// is not given.
func WithMaxResponseBytes(n int64) Option {
	return func(s *Source) { s.maxResponse = n }
}

// WithClock gives the time that each answer kept in Raw is marked with.
func WithClock(now func() time.Time) Option {
	return func(s *Source) { s.now = now }
}

// WithAssets chooses the files a release declares, among KindGTF, KindFASTA and
// KindTranscripts.
func WithAssets(kinds ...string) Option {
	return func(s *Source) { s.assets = slices.Clone(kinds) }
}

// New returns an adapter that does nothing until WithTransport is given.
func New(opts ...Option) *Source {
	base, err := secret.NewEndpoint(defaultBase)
	if err != nil {
		panic(err)
	}
	s := &Source{base: base, maxResponse: defaultMaxResponse, now: time.Now, assets: DefaultAssets}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

var _ source.Reference = (*Source)(nil)

func (s *Source) ID() string { return sourceID }

func (s *Source) Hosts() []string { return []string{s.base.Host()} }

func (s Source) String() string   { return "source " + sourceID }
func (s Source) GoString() string { return s.String() }

// Fetch reads the CHECKSUMS of each folder that has an asset asked for, and
// declares one sample, the release of the species. Ensembl publishes no size in
// bytes and no MD5: a file has the sum of 16 bits that its CHECKSUMS gives.
func (s *Source) Fetch(ctx context.Context, accession string) (source.Fetched, error) {
	fetched := source.Fetched{Experiment: model.Experiment{ID: accession, Source: sourceID}}
	release, ok := ParseRelease(accession)
	if !ok {
		return fetched, refused(model.SourceInvalidAccession, "the accession is not a species and a release of Ensembl, such as homo_sapiens-116")
	}
	fetched.Experiment.ID = release.ID()
	for _, kind := range s.assets {
		if assets[kind].names == nil {
			return fetched, refused(model.SourceInvalidAccession, fmt.Sprintf("asset %q is none of gtf, fasta, transcripts", kind))
		}
	}
	if s.transport == nil {
		return fetched, refused(model.SourceNoTransport, "the adapter was built without a transport")
	}
	sample := model.Sample{ID: release.ID(), ExperimentID: release.ID(), Accession: release.ID(), Layout: "REFERENCE", SourceStatus: "public"}
	for _, kind := range s.assets {
		folder := s.base.Join(nil, fmt.Sprintf("release-%d/"+assets[kind].folder, release.Number, release.Species))
		list := listing.List{Source: sourceID, Accession: release.ID(), Name: secret.NewName(checksumFile), Code: "checksums", Line: sumLine, Limit: s.maxResponse}
		raw, err := list.Fetch(ctx, s.transport, folder.Join(nil, checksumFile), s.now())
		if raw != nil {
			fetched.Raw = append(fetched.Raw, *raw)
		}
		if err != nil {
			return fetched, err
		}
		sums, issues := list.Read(raw.Body)
		fetched.Issues = append(fetched.Issues, issues...)
		found := assets[kind].among(sums)
		if len(found) != 1 {
			return fetched, refused(model.SourceNoUsableRuns, fmt.Sprintf("the CHECKSUMS of %s lists %d files as the %s of the whole genome of %s, expected 1", release.Label(), len(found), kind, release.Species))
		}
		file := found[0]
		sample.Artifacts = append(sample.Artifacts, model.Artifact{
			URL:          folder.Join(nil, file),
			Name:         secret.NewName(file),
			BSDSum:       sums[file],
			Format:       assets[kind].format,
			SourceStatus: "public",
		})
	}
	fetched.Samples = []model.Sample{sample}
	return fetched, nil
}

func (s *Source) Resolve(ctx context.Context, sample model.Sample) ([]model.Artifact, error) {
	fetched, err := s.Fetch(ctx, sample.Accession)
	if err != nil {
		return nil, err
	}
	return fetched.Samples[0].Artifacts, nil
}

// Asset tells what a file of a release is from its name, which has the assembly.
// Up to release 75 the names of the sequences have the release after it.
func (s *Source) Asset(fetched source.Fetched, file secret.Name) (source.Asset, bool) {
	release, ok := ParseRelease(fetched.Experiment.ID)
	if !ok {
		return source.Asset{}, false
	}
	for kind, a := range assets {
		for _, name := range a.names {
			m := name.FindStringSubmatch(file.String())
			if m == nil {
				continue
			}
			assembly := m[1]
			if release.Number <= lastNumberedNames {
				assembly = strings.TrimSuffix(assembly, "."+strconv.Itoa(release.Number))
			}
			return source.Asset{Kind: kind, Assembly: assembly, Release: release.Label()}, true
		}
	}
	return source.Asset{}, false
}

func (a asset) among(sums map[string]string) []string {
	for _, name := range a.names {
		found := slices.DeleteFunc(slices.Collect(maps.Keys(sums)), func(file string) bool { return !name.MatchString(file) })
		if len(found) > 0 {
			return found
		}
	}
	return nil
}

func refused(kind model.SourceErrorKind, detail string) error {
	return &model.SourceError{Source: sourceID, Kind: kind, Detail: detail}
}
