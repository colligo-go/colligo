package source

import (
	"context"

	"github.com/colligo-go/colligo/model"
)

type Source interface {
	ID() string
	// Hosts are the domains that the source answers from, redirects included.
	// They stand for their subdomains too, and no other host is contacted.
	Hosts() []string
	Fetch(ctx context.Context, accession string) (Fetched, error)
	Resolve(ctx context.Context, s model.Sample) ([]model.Artifact, error)
}

// Key says where the key of a source goes, in this header to this host and its
// subdomains, and how many requests a second the source takes with it.
type Key struct {
	Host   string
	Header string
	Rate   int
}

// Keyed is a Source that takes an API key. The adapter says where the key
// goes and never sees it.
type Keyed interface {
	Source
	Key() Key
}

// Fetched is what the metadata part of an adapter returns. Raw is filled even
// when Fetch also returns an error, so the response that failed is kept.
type Fetched struct {
	Experiment model.Experiment
	Samples    []model.Sample
	// SetAside are runs that the source lists and a new study does not take. The
	// status of each one, or of its files, says why, such as revoked.
	SetAside []model.Sample
	Raw      []model.RawResponse
	Issues   []model.ValidationIssue
}
