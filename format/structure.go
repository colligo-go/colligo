package format

import (
	"github.com/colligo-go/colligo/model"
)

type structureValue struct {
	Format             string `json:"format"`
	Valid              bool   `json:"valid"`
	Reason             string `json:"reason"`
	Offset             int64  `json:"offset"`
	TrailingBlankLines int64  `json:"trailing_blank_lines,omitempty"`
	NoFinalNewline     bool   `json:"no_final_newline,omitempty"`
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
