package heavy

import (
	"github.com/colligo-go/colligo/source"
	"github.com/colligo-go/colligo/source/ensembl"
	"github.com/colligo-go/colligo/source/gencode"
	"github.com/colligo-go/colligo/transport"
)

type reference struct {
	example string
	number  func(release string) (string, bool)
	adapter func(net transport.Transport, assets []string) source.Source
}

var references = map[string]reference{
	"gencode": {
		example: "gencode:44",
		number: func(release string) (string, bool) {
			r, ok := gencode.ParseRelease(release)
			return r.Number, ok
		},
		adapter: func(net transport.Transport, assets []string) source.Source {
			return gencode.New(gencode.WithTransport(net), gencode.WithAssets(either(assets, gencode.DefaultAssets)...))
		},
	},
	"ensembl": {
		example: "ensembl:homo_sapiens-116",
		number: func(release string) (string, bool) {
			r, ok := ensembl.ParseRelease(release)
			return r.ID(), ok
		},
		adapter: func(net transport.Transport, assets []string) source.Source {
			return ensembl.New(ensembl.WithTransport(net), ensembl.WithAssets(either(assets, ensembl.DefaultAssets)...))
		},
	},
}

func either(asked, usual []string) []string {
	if len(asked) == 0 {
		return usual
	}
	return asked
}

func (r reference) accession(release string) string {
	if number, ok := r.number(release); ok {
		return number
	}
	return release
}

func releaseOf(declared string) string {
	if r, ok := gencode.ParseRelease(declared); ok {
		return r.Label()
	}
	label, _ := ensembl.ParseLabel(declared)
	return label
}
