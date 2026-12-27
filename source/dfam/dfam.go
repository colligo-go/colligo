// Package dfam is the adapter of the releases of Dfam: the curated families of
// one, in the form that is asked for, held to the MD5 published beside each file.
package dfam

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"regexp"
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
	sourceID           = "dfam"
	defaultBase        = "https://www.dfam.org/releases"
	defaultMaxResponse = 64 << 10
	library            = "Dfam-RepeatMasker.lib.gz"
	peptides           = "RepeatPeps.lib.gz"
	mostParts          = 64
)

var (
	releasePattern = regexp.MustCompile(`^(?:dfam[ _])?([0-9]{1,2})\.([0-9]{1,2})(?:-(peptides|hmm|embl))?$`)
	md5Line        = regexp.MustCompile(`^([0-9a-f]{32}) +(\S+)$`)

	formats = map[string]string{"": "fasta", "peptides": "fasta"}
)

// Release is a release of Dfam in one of its forms: the library of RepeatMasker
// when Form is empty, or its peptides, or the families as hmm or as embl.
type Release struct {
	Major int
	Minor int
	Form  string
}

// ParseRelease reads "4.0", "Dfam 4.0" or "4.0-hmm", in any letter case.
func ParseRelease(text string) (Release, bool) {
	m := releasePattern.FindStringSubmatch(strings.ToLower(strings.TrimSpace(text)))
	if m == nil {
		return Release{}, false
	}
	major, _ := strconv.Atoi(m[1])
	minor, _ := strconv.Atoi(m[2])
	return Release{Major: major, Minor: minor, Form: m[3]}, true
}

// Label is the release as Dfam names it, whatever its form: "Dfam 4.0".
func (r Release) Label() string { return fmt.Sprintf("Dfam %d.%d", r.Major, r.Minor) }

// Accession is the release as it is asked for: "4.0-hmm".
func (r Release) Accession() string {
	return strings.TrimSuffix(fmt.Sprintf("%d.%d-%s", r.Major, r.Minor, r.Form), "-")
}

// ID is the release and its form as an experiment: "Dfam 4.0-hmm".
func (r Release) ID() string { return "Dfam " + r.Accession() }

func (r Release) since(major, minor int) bool {
	return r.Major > major || r.Major == major && r.Minor >= minor
}

func (r Release) file(part int) (string, bool) {
	switch {
	case r.Form == "peptides":
		return peptides, part == 1 && r.since(3, 9)
	case r.Form == "":
		return library, part == 1 && r.since(3, 8)
	case r.since(3, 9):
		return fmt.Sprintf("Dfam-curated_only-%d.%s.gz", part, r.Form), true
	}
	return "Dfam_curatedonly." + r.Form + ".gz", part == 1 && r.since(3, 6)
}

func (r Release) checksumOf(file string) string {
	if r.since(3, 9) {
		return file + ".md5"
	}
	return file + ".md5sum"
}

type Source struct {
	transport   transport.Transport
	base        secret.Endpoint
	maxResponse int64
	now         func() time.Time
}

type Option func(*Source)

func WithTransport(t transport.Transport) Option {
	return func(s *Source) { s.transport = t }
}

// WithBaseURL asks another address in place of
// https://www.dfam.org/releases, such as the one of a test.
func WithBaseURL(base secret.Endpoint) Option {
	return func(s *Source) { s.base = base }
}

// WithMaxResponseBytes refuses an answer of more than n bytes. It is 64 KiB when this
// is not given.
func WithMaxResponseBytes(n int64) Option {
	return func(s *Source) { s.maxResponse = n }
}

// WithClock gives the time that each answer kept in Raw is marked with.
func WithClock(now func() time.Time) Option {
	return func(s *Source) { s.now = now }
}

// New returns an adapter that does nothing until WithTransport is given.
func New(opts ...Option) *Source {
	base, err := secret.NewEndpoint(defaultBase)
	if err != nil {
		panic(err)
	}
	s := &Source{base: base, maxResponse: defaultMaxResponse, now: time.Now}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

var _ source.Reference = (*Source)(nil)

func (s *Source) ID() string { return sourceID }

func (s *Source) Hosts() []string { return []string{"dfam.org", s.base.Host()} }

func (s Source) String() string   { return "source " + sourceID }
func (s Source) GoString() string { return s.String() }

// Fetch reads the MD5 published beside each file of the form asked for, and
// declares one sample, the release. The families come in numbered parts, which
// are asked for until one is not there.
func (s *Source) Fetch(ctx context.Context, accession string) (source.Fetched, error) {
	fetched := source.Fetched{Experiment: model.Experiment{ID: accession, Source: sourceID}}
	release, ok := ParseRelease(accession)
	if !ok {
		return fetched, refused(model.SourceInvalidAccession, "the accession is not a release of Dfam, such as 4.0, 4.0-peptides, 4.0-hmm or 4.0-embl")
	}
	fetched.Experiment.ID = release.ID()
	if s.transport == nil {
		return fetched, refused(model.SourceNoTransport, "the adapter was built without a transport")
	}
	folder := s.base.Join(nil, fmt.Sprintf("Dfam_%d.%d/families/", release.Major, release.Minor))
	sample := model.Sample{ID: release.ID(), ExperimentID: release.ID(), Accession: release.ID(), Layout: "REFERENCE", SourceStatus: "public"}
	for part := 1; ; part++ {
		file, ok := release.file(part)
		if !ok {
			break
		}
		list := listing.List{Source: sourceID, Accession: release.Accession(), Name: secret.NewName(release.checksumOf(file)), Code: "md5", Line: md5Line, Limit: s.maxResponse}
		raw, err := list.Fetch(ctx, s.transport, folder.Join(nil, release.checksumOf(file)), s.now())
		if raw != nil {
			fetched.Raw = append(fetched.Raw, *raw)
		}
		var absent *model.NotFoundError
		if part > 1 && errors.As(err, &absent) {
			break
		}
		if err != nil {
			return fetched, err
		}
		if part > mostParts {
			return fetched, refused(model.SourceTooLarge, fmt.Sprintf("%s has more than %d parts", release.ID(), mostParts))
		}
		sums, issues := list.Read(raw.Body)
		fetched.Issues = append(fetched.Issues, issues...)
		if sums[file] == "" {
			return fetched, refused(model.SourceNoUsableRuns, fmt.Sprintf("%s of %s gives no MD5 for its file", list.Name, release.Label()))
		}
		sample.Artifacts = append(sample.Artifacts, model.Artifact{
			URL:          folder.Join(nil, file),
			Name:         secret.NewName(file),
			MD5:          sums[file],
			Format:       cmp.Or(formats[release.Form], release.Form),
			SourceStatus: "public",
		})
	}
	if len(sample.Artifacts) == 0 {
		return fetched, &model.NotFoundError{Source: sourceID, Accession: release.Accession()}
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

// Asset describes the library, which is of no genome. No kind of asset is a
// set of peptides, of profiles or of records.
func (s *Source) Asset(fetched source.Fetched, _ secret.Name) (source.Asset, bool) {
	release, ok := ParseRelease(fetched.Experiment.ID)
	if !ok || release.Form != "" {
		return source.Asset{}, false
	}
	return source.Asset{Kind: "fasta", Release: release.Label()}, true
}

func refused(kind model.SourceErrorKind, detail string) error {
	return &model.SourceError{Source: sourceID, Kind: kind, Detail: detail}
}
