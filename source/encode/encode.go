// Package encode is the adapter of the ENCODE portal: the FASTQ files of an
// experiment, from the one search that lists them all, the archived and the
// revoked ones included.
package encode

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"slices"
	"time"

	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
	"github.com/colligo-go/colligo/source"
	"github.com/colligo-go/colligo/transport"
)

const (
	sourceID    = "encode"
	defaultBase = "https://www.encodeproject.org"
)

var (
	experimentPattern = regexp.MustCompile(`^ENCSR[0-9]{3}[A-Z]{3}$`)
	filePattern       = regexp.MustCompile(`^ENCFF[0-9]{3}[A-Z]{3}$`)
)

type Source struct {
	transport transport.Transport
	base      secret.Endpoint
	now       func() time.Time
}

type Option func(*Source)

func WithTransport(t transport.Transport) Option {
	return func(s *Source) { s.transport = t }
}

// WithBaseURL asks another address in place of
// https://www.encodeproject.org, such as the one of a test.
func WithBaseURL(base secret.Endpoint) Option {
	return func(s *Source) { s.base = base }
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
	s := &Source{base: base, now: time.Now}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

var _ source.Source = (*Source)(nil)

func (s *Source) ID() string { return sourceID }

// Hosts has the two buckets that the portal sends a download to: it keeps the
// revoked files in the private one.
func (s *Source) Hosts() []string {
	return []string{"encodeproject.org", s.base.Host(), "encode-public.s3.amazonaws.com", "encode-private.s3.amazonaws.com"}
}

func (s Source) String() string   { return "source " + sourceID }
func (s Source) GoString() string { return s.String() }

// Fetch takes the number of an experiment. A run is a pair or a file without a
// mate, under the number of its read 1, with the index reads made for it.
func (s *Source) Fetch(ctx context.Context, accession string) (source.Fetched, error) {
	fetched := source.Fetched{Experiment: model.Experiment{ID: accession, Source: sourceID}}
	if !experimentPattern.MatchString(accession) {
		detail := "the accession does not look like the one of an experiment of ENCODE, such as ENCSR000AEM"
		if filePattern.MatchString(accession) {
			detail = "the accession is the one of a file: ask for its experiment, the ENCSR number that the page of the file names"
		}
		return fetched, refused(model.SourceInvalidAccession, detail, nil)
	}
	if s.transport == nil {
		return fetched, refused(model.SourceNoTransport, "the adapter was built without a transport", nil)
	}
	raw, err := s.search(ctx, accession)
	if err != nil {
		return fetched, err
	}
	fetched.Raw = []model.RawResponse{raw}
	files, issues, err := parseSearch(raw.Body)
	if err != nil {
		return fetched, err
	}
	samples, setAside, found := s.divide(accession, runsOf(files))
	fetched.Samples, fetched.SetAside, fetched.Issues = samples, setAside, append(issues, found...)
	slices.SortStableFunc(fetched.Issues, func(a, b model.ValidationIssue) int { return cmp.Compare(a.Subject, b.Subject) })
	switch {
	case len(samples) > 0:
		return fetched, nil
	case len(fetched.Issues) > 0:
		return fetched, refused(model.SourceNoUsableRuns, fmt.Sprintf("no file could be used (%d issues)", len(fetched.Issues)), nil)
	}
	return fetched, &model.NotFoundError{Source: sourceID, Accession: accession}
}

func (s *Source) Resolve(ctx context.Context, sample model.Sample) ([]model.Artifact, error) {
	fetched, err := s.Fetch(ctx, sample.ExperimentID)
	for _, candidate := range append(fetched.Samples, fetched.SetAside...) {
		if candidate.Accession == sample.Accession {
			return candidate.Artifacts, nil
		}
	}
	if err != nil {
		return nil, err
	}
	return nil, &model.NotFoundError{Source: sourceID, Accession: sample.Accession}
}

func searchFor(experiment string) url.Values {
	return url.Values{
		"type":        {"File"},
		"file_format": {"fastq"},
		"dataset": {
			"/experiments/" + experiment + "/",
			"/functional-characterization-experiments/" + experiment + "/",
			"/single-cell-units/" + experiment + "/",
		},
		"field": {
			"accession", "status", "output_type", "assay_title", "run_type", "paired_end", "paired_with", "index_of",
			"read_count", "no_file_available", "href", "file_size", "md5sum", "superseded_by", "replicate.library.accession",
		},
		"format": {"json"},
		"limit":  {"all"},
	}
}

func (s *Source) search(ctx context.Context, experiment string) (model.RawResponse, error) {
	endpoint := s.base.Join(searchFor(experiment), "search/")
	resp, err := s.transport.Get(ctx, endpoint, nil)
	var absent *transport.NotFoundError
	if errors.As(err, &absent) {
		return model.RawResponse{}, &model.NotFoundError{Source: sourceID, Accession: experiment}
	}
	if err != nil {
		return model.RawResponse{}, refused(model.SourceUnavailable, "the transport failed", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return model.RawResponse{}, refused(model.SourceUnavailable, "the body could not be read", err)
	}
	return model.RawResponse{
		Source:      sourceID,
		URL:         endpoint,
		StatusCode:  resp.Status,
		ContentType: resp.ContentType,
		FetchedAt:   s.now().UTC(),
		Body:        body,
	}, nil
}

func refused(kind model.SourceErrorKind, detail string, cause error) *model.SourceError {
	return &model.SourceError{Source: sourceID, Kind: kind, Detail: detail, Err: cause}
}
