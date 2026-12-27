package pdb

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"github.com/colligo-go/colligo/model"
)

type holding struct {
	Status     string `json:"status"`
	Code       string `json:"status_code"`
	ReplacedBy string `json:"id_code_replaced_by_latest"`
}

// Withdrawn returns what the archive says of each of these entries that it took
// out, such as "obsolete, replaced by 4HHB". With an error, an entry without a
// word is unknown.
func (s *Source) Withdrawn(ctx context.Context, entries []string) (map[string]string, []model.RawResponse, error) {
	words := map[string]string{}
	var raw []model.RawResponse
	for _, entry := range slices.Compact(slices.Sorted(slices.Values(entries))) {
		id, ok := ParseEntry(entry)
		if !ok {
			continue
		}
		answer, err := s.get(ctx, "holdings/status", id)
		var unknown *model.NotFoundError
		if errors.As(err, &unknown) {
			continue
		}
		if err != nil {
			return words, raw, err
		}
		raw = append(raw, answer)
		var said struct {
			Holding *holding `json:"rcsb_repository_holdings_combined"`
		}
		if err := json.Unmarshal(answer.Body, &said); err != nil || said.Holding == nil {
			return words, raw, refused(model.SourceNotTabular, "the body is not the JSON of what became of an entry", nil)
		}
		if word := said.Holding.word(); word != "" {
			words[entry] = word
		}
	}
	return words, raw, nil
}

func (h holding) word() string {
	by, replaced := ParseEntry(h.ReplacedBy)
	switch {
	case h.Status != "REMOVED":
		return ""
	case replaced:
		return "obsolete, replaced by " + by
	case h.Code == "TRSF":
		return "transferred to another archive"
	}
	return "obsolete"
}
