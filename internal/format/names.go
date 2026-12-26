package format

import (
	"bytes"
	"regexp"

	"lukechampine.com/blake3"

	"github.com/colligo-go/colligo/model"
)

const (
	sampledNames      = 64
	sampledNameBytes  = 256
	trackedNames      = 1 << 20
	conventionUCSC    = "ucsc"
	conventionEnsembl = "ensembl"
	conventionMixed   = "mixed"
	conventionUnknown = "unknown"
)

var ensemblName = regexp.MustCompile(`^([0-9]+|X|Y|MT|M)$`)

type nameSampler struct {
	seen    map[[16]byte]struct{}
	last    []byte
	sample  []string
	capped  bool
	ucsc    int
	ensembl int
}

// Convention is how names call the chromosomes: ucsc (chr1), ensembl (1), mixed
// or unknown.
func Convention(names []string) string {
	var s nameSampler
	for _, name := range names {
		s.count([]byte(name))
	}
	return s.convention()
}

func (s *nameSampler) add(name []byte) (repeated bool) {
	if s.seen == nil {
		s.seen = make(map[[16]byte]struct{})
	} else if bytes.Equal(name, s.last) {
		return true
	}
	s.last = append(s.last[:0], name...)
	sum := blake3.Sum256(name)
	key := [16]byte(sum[:16])
	if _, ok := s.seen[key]; ok {
		return true
	}
	if len(s.seen) >= trackedNames {
		s.capped = true
		return false
	}
	s.seen[key] = struct{}{}
	if len(s.sample) < sampledNames {
		s.sample = append(s.sample, sampled(name))
	}
	s.count(name)
	return false
}

func (s *nameSampler) count(name []byte) {
	switch {
	case len(name) > 3 && string(name[:3]) == "chr":
		s.ucsc++
	case ensemblName.Match(name):
		s.ensembl++
	}
}

func sampled(name []byte) string { return string(name[:min(len(name), sampledNameBytes)]) }

func (s *nameSampler) convention() string {
	switch {
	case s.ucsc > 0 && s.ensembl > 0:
		return conventionMixed
	case s.ucsc > 0:
		return conventionUCSC
	case s.ensembl > 0:
		return conventionEnsembl
	}
	return conventionUnknown
}

type seqNamesValue struct {
	Names      []string `json:"names"`
	Distinct   int      `json:"distinct"`
	Capped     bool     `json:"capped"`
	Convention string   `json:"convention"`
	Repeated   string   `json:"repeated,omitempty"`
}

func (s *nameSampler) fact(version, repeated string) (model.Fact, error) {
	names := s.sample
	if names == nil {
		names = []string{}
	}
	return model.NewFact("seq_names", version, seqNamesValue{
		Names: names, Distinct: len(s.seen), Capped: s.capped, Convention: s.convention(), Repeated: repeated,
	})
}
