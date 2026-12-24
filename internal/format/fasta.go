package format

import (
	"bytes"

	"github.com/colligo-go/colligo/internal/identity"
	"github.com/colligo-go/colligo/model"
)

type fastaValidator struct{}

func (fastaValidator) Format() string      { return ContentFasta }
func (fastaValidator) Version() string     { return "fasta-4" }
func (fastaValidator) MagicPrefix() []byte { return []byte{'>'} }
func (fastaValidator) Compressed() bool    { return false }
func (v fastaValidator) NewExtractor() Extractor {
	return rejectBOM(ContentFasta, v.Version(), newFastaExtractor())
}

func (v fastaValidator) NewIdentifyingExtractor() Extractor {
	return rejectBOM(ContentFasta, v.Version(), &identifyingFasta{inner: newFastaExtractor(), collector: identity.NewCollector()})
}

type identifyingFasta struct {
	inner     *fastaExtractor
	collector *identity.Collector
}

func (f *identifyingFasta) Write(p []byte) (int, error) {
	f.collector.Write(p)
	return f.inner.Write(p)
}

func (f *identifyingFasta) Finish() ([]model.Fact, error) {
	found, err := f.inner.Finish()
	if err != nil || f.inner.bad != nil {
		return found, err
	}
	seqcol, err := f.collector.Fact()
	if err != nil {
		return nil, err
	}
	return append(found, seqcol), nil
}

type fastaExtractor struct {
	lines    lineReader
	names    nameSampler
	records  int64
	bases    int64
	started  bool
	repeated string
	bad      *problem
}

func newFastaExtractor() *fastaExtractor {
	f := &fastaExtractor{}
	f.lines.handle = f.line
	return f
}

func (f *fastaExtractor) Write(p []byte) (int, error) {
	if f.bad == nil {
		f.lines.write(p)
	}
	return len(p), nil
}

func (f *fastaExtractor) line(line []byte, length int, offset int64) {
	if f.bad != nil {
		return
	}
	if length > 0 && line[0] == ';' {
		f.bad = &problem{reason: "comment lines starting with ';' are not supported", offset: offset}
		return
	}
	if length > 0 && line[0] == '>' {
		name := bytes.Fields(line[1:])
		if len(name) == 0 {
			f.bad = &problem{reason: "record header has no name", offset: offset}
			return
		}
		if f.names.add(name[0]) && f.repeated == "" {
			f.repeated = sampled(name[0])
		}
		f.records++
		f.started = true
		return
	}
	if !f.started {
		f.bad = &problem{reason: "sequence before the first header", offset: offset}
		return
	}
	f.bases += int64(length)
}

func (f *fastaExtractor) Finish() ([]model.Fact, error) {
	noFinalNewline := f.bad == nil && f.lines.unfinished()
	if noFinalNewline {
		if f.lines.carry[0] == '>' {
			f.bad = &problem{reason: "last line is incomplete", offset: f.lines.pos}
		} else {
			f.lines.finish()
		}
	}
	if f.bad == nil && f.records == 0 {
		f.bad = &problem{reason: "no records", offset: 0}
	}
	version := fastaValidator{}.Version()
	structure, err := structureFact(version, ContentFasta, f.bad, noFinalNewline)
	if err != nil || f.bad != nil {
		return []model.Fact{structure}, err
	}
	records, err := model.NewFact("records", version, struct {
		Records int64 `json:"records"`
		Bases   int64 `json:"bases"`
	}{f.records, f.bases})
	if err != nil {
		return nil, err
	}
	names, err := f.names.fact(version, f.repeated)
	if err != nil {
		return nil, err
	}
	return []model.Fact{structure, records, names}, nil
}
