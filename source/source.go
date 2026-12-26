package source

import (
	"context"

	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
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

// Reference is a Source of what a study is compared with: a genome, its
// annotation, a library of repeats. Asset says what a file that it declared is,
// by the name that the source gives to it, and false for one with no such kind.
type Reference interface {
	Source
	Asset(fetched Fetched, file secret.Name) (Asset, bool)
}

// Asset is what a file of a reference is. Kind is a value of
// reference_assets.asset_kind and Release is written as the source does, such
// as GENCODE 44. Assembly is empty when the file is of no genome.
type Asset struct {
	Kind     string
	Assembly string
	Release  string
}

// Structures is a Source of the entries of an archive of structures. Entry says
// which one a file that it declared has to say that it is, by the name that the
// source gives to the file, and false for a file that says none.
type Structures interface {
	Source
	Entry(fetched Fetched, file secret.Name) (Entry, bool)
}

// Entry is an entry of an archive in one of its revisions, such as 4HHB in 4.3.
type Entry struct {
	ID       string
	Revision string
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
