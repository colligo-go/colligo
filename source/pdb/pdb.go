// Package pdb is the adapter of the Protein Data Bank: an entry of the archive
// in its last revision, as the mmCIF file that has the revision in its name.
package pdb

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"

	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
	"github.com/colligo-go/colligo/source"
	"github.com/colligo-go/colligo/transport"
)

const (
	sourceID    = "pdb"
	metadataURL = "https://data.rcsb.org/rest/v1"
	archiveURL  = "https://files-versioned.wwpdb.org/pdb_versioned/data/entries"
)

var (
	entryPattern = regexp.MustCompile(`^(?:pdb_0000)?([1-9][0-9a-z]{3})$`)
	filePattern  = regexp.MustCompile(`^pdb_0000([0-9a-z]{4})_xyz_v([0-9]+)-([0-9]+)\.cif\.gz$`)
)

// ParseEntry reads the number of an entry in either of its forms, 4HHB and
// pdb_00004hhb, in any letter case, and returns the first one.
func ParseEntry(text string) (string, bool) {
	m := entryPattern.FindStringSubmatch(strings.ToLower(strings.TrimSpace(text)))
	if m == nil {
		return "", false
	}
	return strings.ToUpper(m[1]), true
}

type Source struct {
	transport transport.Transport
	metadata  secret.Endpoint
	archive   secret.Endpoint
	now       func() time.Time
}

type Option func(*Source)

func WithTransport(t transport.Transport) Option {
	return func(s *Source) { s.transport = t }
}

// WithClock gives the time that each answer kept in Raw is marked with.
func WithClock(now func() time.Time) Option {
	return func(s *Source) { s.now = now }
}

// New returns an adapter that does nothing until WithTransport is given.
func New(opts ...Option) *Source {
	s := &Source{metadata: mustEndpoint(metadataURL), archive: mustEndpoint(archiveURL), now: time.Now}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

func mustEndpoint(address string) secret.Endpoint {
	endpoint, err := secret.NewEndpoint(address)
	if err != nil {
		panic(err)
	}
	return endpoint
}

var _ source.Structures = (*Source)(nil)

func (s *Source) ID() string { return sourceID }

func (s *Source) Hosts() []string { return []string{s.metadata.Host(), s.archive.Host()} }

func (s Source) String() string   { return "source " + sourceID }
func (s Source) GoString() string { return s.String() }

// Fetch asks for the revision that an entry is in, and declares one sample, the
// entry, with the file of that revision. The archive publishes no checksum.
func (s *Source) Fetch(ctx context.Context, accession string) (source.Fetched, error) {
	fetched := source.Fetched{Experiment: model.Experiment{ID: accession, Source: sourceID}}
	id, ok := ParseEntry(accession)
	if !ok {
		return fetched, refused(model.SourceInvalidAccession, "the accession is not the number of an entry of the PDB, such as 4HHB", nil)
	}
	fetched.Experiment.ID = id
	raw, err := s.get(ctx, "core/entry", id)
	if err != nil {
		return fetched, err
	}
	fetched.Raw = []model.RawResponse{raw}
	var answer struct {
		ID       string `json:"rcsb_id"`
		Revision struct {
			Major int  `json:"major_revision"`
			Minor *int `json:"minor_revision"`
		} `json:"rcsb_accession_info"`
	}
	if err := json.Unmarshal(raw.Body, &answer); err != nil {
		return fetched, refused(model.SourceNotTabular, "the body is not the JSON of an entry", nil)
	}
	major, minor := answer.Revision.Major, answer.Revision.Minor
	if named, _ := ParseEntry(answer.ID); named != id || major < 1 || minor == nil || *minor < 0 {
		return fetched, refused(model.SourceMissingColumn, "the answer does not say in which revision the entry asked for is", nil)
	}
	long := "pdb_0000" + strings.ToLower(id)
	name := fmt.Sprintf("%s_xyz_v%d-%d.cif.gz", long, major, *minor)
	fetched.Samples = []model.Sample{{
		ID: id, ExperimentID: id, Accession: id, Layout: "REFERENCE", SourceStatus: "public",
		Artifacts: []model.Artifact{{URL: s.archive.Join(nil, strings.ToLower(id[1:3]), long, name), Name: secret.NewName(name), Format: "cif", SourceStatus: "public"}},
	}}
	return fetched, nil
}

func (s *Source) Resolve(ctx context.Context, sample model.Sample) ([]model.Artifact, error) {
	fetched, err := s.Fetch(ctx, sample.Accession)
	if err != nil {
		return nil, err
	}
	return fetched.Samples[0].Artifacts, nil
}

// Entry reads the entry and the revision in the name of the file.
func (s *Source) Entry(_ source.Fetched, file secret.Name) (source.Entry, bool) {
	m := filePattern.FindStringSubmatch(file.String())
	if m == nil {
		return source.Entry{}, false
	}
	return source.Entry{ID: strings.ToUpper(m[1]), Revision: m[2] + "." + m[3]}, true
}

func (s *Source) get(ctx context.Context, service, id string) (model.RawResponse, error) {
	if s.transport == nil {
		return model.RawResponse{}, refused(model.SourceNoTransport, "the adapter was built without a transport", nil)
	}
	endpoint := s.metadata.Join(nil, service, id)
	resp, err := s.transport.Get(ctx, endpoint, nil)
	var absent *transport.NotFoundError
	if errors.As(err, &absent) {
		return model.RawResponse{}, &model.NotFoundError{Source: sourceID, Accession: id}
	}
	if err != nil {
		return model.RawResponse{}, refused(model.SourceUnavailable, "the transport failed", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return model.RawResponse{}, refused(model.SourceUnavailable, "the body could not be read", err)
	}
	return model.RawResponse{Source: sourceID, URL: endpoint, StatusCode: resp.Status, ContentType: resp.ContentType, FetchedAt: s.now().UTC(), Body: body}, nil
}

func refused(kind model.SourceErrorKind, detail string, cause error) error {
	return &model.SourceError{Source: sourceID, Kind: kind, Detail: detail, Err: cause}
}
