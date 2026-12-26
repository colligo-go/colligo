package format

import (
	"github.com/colligo-go/colligo/internal/identity"
	"github.com/colligo-go/colligo/model"
)

type structureValue struct {
	Format             string `json:"format"`
	Valid              bool   `json:"valid"`
	Reason             string `json:"reason"`
	Offset             int64  `json:"offset"`
	TrailingBlankLines int64  `json:"trailing_blank_lines,omitempty"`
	NoFinalNewline     bool   `json:"no_final_newline,omitempty"`
	Ended              bool   `json:"ended,omitempty"`
}

type problem struct {
	reason string
	offset int64
}

func structureFact(version, label string, p *problem, noFinalNewline bool) (model.Fact, error) {
	v := structureValue{Format: label, Valid: p == nil, NoFinalNewline: noFinalNewline && p == nil}
	if p != nil {
		v.Reason, v.Offset = p.reason, p.offset
	}
	return model.NewFact("structure", version, v)
}

func entryFacts(v FormatValidator, p *problem, noFinalNewline, ended bool, atoms int64, entry identity.Entry) ([]model.Fact, error) {
	value := structureValue{Format: v.Format(), Valid: p == nil}
	if p != nil {
		value.Reason, value.Offset = p.reason, p.offset
	} else {
		value.NoFinalNewline, value.Ended = noFinalNewline, ended
	}
	structure, err := model.NewFact("structure", v.Version(), value)
	if err != nil || p != nil {
		return []model.Fact{structure}, err
	}
	records, err := model.NewFact("records", v.Version(), struct {
		Records int64 `json:"records"`
	}{atoms})
	if err != nil || entry.ID == "" {
		return []model.Fact{structure, records}, err
	}
	named, err := model.NewFact(identity.EntryKind, v.Version(), entry)
	if err != nil {
		return nil, err
	}
	return []model.Fact{structure, records, named}, nil
}
