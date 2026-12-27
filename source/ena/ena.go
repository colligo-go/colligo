// Package ena is the adapter of the European Nucleotide Archive: the FASTQ files of
// each run of an accession, with the size, the MD5 and the number of reads that the
// archive declares, and what became of a run that it does not list any more.
package ena

import (
	"context"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
	"github.com/colligo-go/colligo/source"
	"github.com/colligo-go/colligo/transport"
)

const (
	sourceID           = "ena"
	defaultBase        = "https://www.ebi.ac.uk/ena/portal/api"
	defaultMaxResponse = 16 << 20
)

var accessionPattern = regexp.MustCompile(`^[A-Z]{2,6}[0-9]+$`)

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
// https://www.ebi.ac.uk/ena/portal/api, such as the one of a test.
func WithBaseURL(base secret.Endpoint) Option {
	return func(s *Source) { s.base = base }
}

// WithMaxResponseBytes refuses an answer of more than n bytes. It is 16 MiB when this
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
	s := &Source{base: mustEndpoint(defaultBase), maxResponse: defaultMaxResponse, now: time.Now}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

var _ source.Source = (*Source)(nil)

func (s *Source) ID() string { return sourceID }

// Hosts has the ones of the NCBI and the DDBJ too, which say what became of a run
// that the ENA does not list.
func (s *Source) Hosts() []string {
	return []string{"ebi.ac.uk", s.base.Host(), mustEndpoint(runListURL).Host(), mustEndpoint(ddbjRunURL).Host()}
}

func (s Source) String() string   { return "source " + sourceID }
func (s Source) GoString() string { return s.String() }

// Fetch asks for every run of a study, a sample, an experiment or a run. A row that
// cannot be used is one of Issues, and the others are given.
func (s *Source) Fetch(ctx context.Context, accession string) (source.Fetched, error) {
	fetched := source.Fetched{Experiment: model.Experiment{ID: accession, Source: sourceID}}
	if !accessionPattern.MatchString(accession) {
		return fetched, &model.SourceError{Source: sourceID, Kind: model.SourceInvalidAccession, Detail: "the accession does not look like an ENA accession"}
	}
	if s.transport == nil {
		return fetched, &model.SourceError{Source: sourceID, Kind: model.SourceNoTransport, Detail: "the adapter was built without a transport"}
	}
	endpoint, query := reportRequest(accession)
	raw, err := s.get(ctx, s.base.Join(query, endpoint))
	if raw != nil {
		fetched.Raw = append(fetched.Raw, *raw)
	}
	if err != nil {
		return fetched, err
	}

	runs, issues, err := parseReport(raw.Body)
	if err != nil {
		return fetched, err
	}
	fetched.Issues = issues
	for _, r := range runs {
		fetched.Samples = append(fetched.Samples, model.Sample{
			ID:              r.accession,
			ExperimentID:    accession,
			Accession:       r.accession,
			GEOSample:       r.geoSample,
			Layout:          r.layout,
			LibraryStrategy: r.strategy,
			LibrarySource:   r.material,
			SourceStatus:    r.status,
			Declared:        r.counts,
			Artifacts:       r.artifacts,
		})
	}
	if len(fetched.Samples) == 0 {
		if len(issues) == 0 {
			return fetched, &model.NotFoundError{Source: sourceID, Accession: accession}
		}
		return fetched, &model.SourceError{
			Source: sourceID,
			Kind:   model.SourceNoUsableRuns,
			Detail: fmt.Sprintf("every row has a defect (%d issues)", len(issues)),
		}
	}
	return fetched, nil
}

func (s *Source) Resolve(ctx context.Context, sample model.Sample) ([]model.Artifact, error) {
	fetched, err := s.Fetch(ctx, sample.Accession)
	if err != nil {
		return nil, err
	}
	for _, candidate := range fetched.Samples {
		if candidate.Accession == sample.Accession {
			return candidate.Artifacts, nil
		}
	}
	return nil, &model.NotFoundError{Source: sourceID, Accession: sample.Accession}
}

func reportRequest(accession string) (endpoint string, query url.Values) {
	query = url.Values{}
	query.Set("result", "read_run")
	query.Set("fields", strings.Join(requiredColumns, ","))
	query.Set("format", "tsv")
	switch {
	case strings.HasPrefix(accession, "GSE"):
		query.Set("query", `study_alias="`+accession+`"`)
	case strings.HasPrefix(accession, "GSM"):
		query.Set("query", `sample_alias="`+accession+`" OR experiment_alias="`+accession+`_r1" OR experiment_alias="`+accession+`"`)
	default:
		query.Set("accession", accession)
		return "filereport", query
	}
	query.Set("limit", "0")
	return "search", query
}

func (s *Source) get(ctx context.Context, endpoint secret.Endpoint) (*model.RawResponse, error) {
	resp, err := s.transport.Get(ctx, endpoint, nil)
	if err != nil {
		return nil, &model.SourceError{Source: sourceID, Kind: model.SourceUnavailable, Detail: "the transport failed", Err: err}
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, s.maxResponse+1))
	if err != nil {
		return nil, &model.SourceError{Source: sourceID, Kind: model.SourceUnavailable, Detail: "the body could not be read", Err: err}
	}
	if int64(len(body)) > s.maxResponse {
		return nil, &model.SourceError{Source: sourceID, Kind: model.SourceTooLarge, Detail: fmt.Sprintf("the body exceeds %d bytes", s.maxResponse)}
	}

	raw := &model.RawResponse{
		Source:      sourceID,
		URL:         endpoint,
		StatusCode:  resp.Status,
		ContentType: resp.ContentType,
		FetchedAt:   s.now().UTC(),
		Body:        body,
	}
	if resp.Status != 200 {
		return raw, &model.SourceError{Source: sourceID, Kind: model.SourceUnexpectedStatus, Detail: fmt.Sprintf("the status is %d", resp.Status)}
	}
	if strings.Contains(strings.ToLower(resp.ContentType), "html") {
		return raw, &model.SourceError{Source: sourceID, Kind: model.SourceNotTabular, Detail: "the content type is html, expected a table"}
	}
	return raw, nil
}
