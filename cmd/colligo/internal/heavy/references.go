package heavy

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/colligo-go/colligo/internal/config"
	"github.com/colligo-go/colligo/source"
	"github.com/colligo-go/colligo/source/dfam"
	"github.com/colligo-go/colligo/source/ensembl"
	"github.com/colligo-go/colligo/source/gencode"
	"github.com/colligo-go/colligo/source/pdb"
	"github.com/colligo-go/colligo/transport"
)

type reference struct {
	example string
	unit    string
	number  func(text string) (accession, experiment string, ok bool)
	adapter func(net transport.Transport, assets []string) source.Source
}

var references = map[string]reference{
	"gencode": {
		example: "gencode:44",
		unit:    "release",
		number: func(text string) (string, string, bool) {
			r, ok := gencode.ParseRelease(text)
			return r.Number, r.Label(), ok
		},
		adapter: func(net transport.Transport, assets []string) source.Source {
			return gencode.New(gencode.WithTransport(net), gencode.WithAssets(either(assets, gencode.DefaultAssets)...))
		},
	},
	"ensembl": {
		example: "ensembl:homo_sapiens-116",
		unit:    "release",
		number: func(text string) (string, string, bool) {
			r, ok := ensembl.ParseRelease(text)
			return r.ID(), r.ID(), ok
		},
		adapter: func(net transport.Transport, assets []string) source.Source {
			return ensembl.New(ensembl.WithTransport(net), ensembl.WithAssets(either(assets, ensembl.DefaultAssets)...))
		},
	},
	"dfam": {
		example: "dfam:4.0",
		unit:    "release",
		number: func(text string) (string, string, bool) {
			r, ok := dfam.ParseRelease(text)
			return r.Accession(), r.ID(), ok
		},
		adapter: func(net transport.Transport, _ []string) source.Source {
			return dfam.New(dfam.WithTransport(net))
		},
	},
	"pdb": {
		example: "pdb:4HHB",
		unit:    "entry",
		number: func(text string) (string, string, bool) {
			id, ok := pdb.ParseEntry(text)
			return id, id, ok
		},
		adapter: func(net transport.Transport, _ []string) source.Source {
			return pdb.New(pdb.WithTransport(net))
		},
	},
}

func (a assetDoc) line() string {
	said := []string{a.Kind, a.Assembly, "release " + a.Release, a.Confidence}
	return fmt.Sprintf("  %s: %s", a.Name.Base(), strings.Join(slices.DeleteFunc(said, func(s string) bool { return s == "" }), ", "))
}

func either(asked, usual []string) []string {
	if len(asked) == 0 {
		return usual
	}
	return asked
}

func (r reference) accession(text string) string {
	if number, _, ok := r.number(text); ok {
		return number
	}
	return text
}

func (r reference) leavesOut(accession string, l config.LeftOut) (config.LeftOut, bool) {
	number, experiment, ok := r.number(cmp.Or(l.Run, l.File.String()))
	if ok && number == accession {
		return config.LeftOut{Run: experiment, Reason: l.Reason}, true
	}
	return l, l.Run == ""
}

func unitOf(source string) string { return cmp.Or(references[source].unit, "run") }

func releaseOf(declared string) string {
	if r, ok := gencode.ParseRelease(declared); ok {
		return r.Label()
	}
	label, _ := ensembl.ParseLabel(declared)
	return label
}
