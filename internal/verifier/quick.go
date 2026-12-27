package verifier

import (
	"bytes"
	"encoding/json"

	"github.com/colligo-go/colligo/internal/format"
	"github.com/colligo-go/colligo/model"
)

func bgzfTailFact(tail []byte) model.Fact {
	v, _ := format.Lookup(format.ContainerBgzf)
	eof := bytes.HasSuffix(tail, format.BGZFEOFBlock())
	s := structureFact{Format: format.ContainerBgzf, Valid: true, EOFBlock: &eof}
	if !eof && !format.EndsOnBGZFBlock(tail) {
		s.Valid, s.Reason = false, "the file ends inside a BGZF block"
	}
	raw, _ := json.Marshal(s)
	return model.Fact{Kind: "structure", ExtractorVersion: v.Version(), Value: raw}
}

func textTailFact(content string, tail []byte) model.Fact {
	label := content
	if label == "" {
		label = format.ContentUnknown
	}
	version := label + "-1"
	if v, ok := format.Lookup(label); ok {
		version = v.Version()
	}
	s := structureFact{Format: label, Valid: true, NoFinalNewline: !bytes.HasSuffix(tail, []byte{'\n'}), Ended: format.EndsOnLastRecord(label, tail)}
	if s.NoFinalNewline && label == format.ContentFastq && !format.EndsOnFastqRecord(tail) {
		s.Valid, s.Reason, s.NoFinalNewline = false, "last line is incomplete", false
	}
	raw, _ := json.Marshal(s)
	return model.Fact{Kind: "structure", ExtractorVersion: version, Value: raw}
}
