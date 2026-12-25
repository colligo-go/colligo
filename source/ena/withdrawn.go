package ena

import (
	"context"
	"errors"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
	"github.com/colligo-go/colligo/transport"
)

const (
	ddbjRunURL = "https://ddbj.nig.ac.jp/search/api/entries/sra-run"

	runsPerRequest = 100
)

var runPattern = regexp.MustCompile(`^[DES]RR[0-9]+$`)

// Withdrawn returns the word of the NCBI, such as suppressed, for each of
// these runs that the ENA lists no more and the NCBI keeps out of the public
// (RELIABILITY.md M16). With an error, a run without a word is unknown.
func (s *Source) Withdrawn(ctx context.Context, runs []string) (map[string]string, []model.RawResponse, error) {
	if s.transport == nil {
		return nil, nil, &model.SourceError{Source: sourceID, Kind: model.SourceNoTransport, Detail: "the adapter was built without a transport"}
	}
	words := map[string]string{}
	var raw []model.RawResponse
	var asked, unlisted []string
	for _, run := range runs {
		if runPattern.MatchString(run) {
			asked = append(asked, run)
		}
	}
	slices.Sort(asked)
	for some := range slices.Chunk(slices.Compact(asked), runsPerRequest) {
		answer, listed, err := s.listed(ctx, some)
		if err != nil {
			return words, raw, err
		}
		raw = append(raw, *answer)
		for _, run := range some {
			if !slices.Contains(listed, run) {
				unlisted = append(unlisted, run)
			}
		}
	}
	list := &runList{source: s, endpoint: mustEndpoint(runListURL)}
	var block runBlock
	kept := false
	for _, run := range unlisted {
		if !block.covers(run) {
			found, err := list.around(ctx, run)
			if err != nil {
				return words, raw, err
			}
			block, kept = found, false
		}
		word, out := block.word(run)
		if !out || word == "live" {
			continue
		}
		if !kept {
			raw, kept = append(raw, block.raw), true
		}
		if strings.HasPrefix(run, "DRR") {
			public, err := s.publicAtDDBJ(ctx, run)
			if err != nil {
				return words, raw, err
			}
			if public {
				continue
			}
		}
		words[run] = word
	}
	return words, raw, nil
}

func (s *Source) listed(ctx context.Context, runs []string) (*model.RawResponse, []string, error) {
	query := url.Values{}
	query.Set("result", "read_run")
	query.Set("includeAccessionType", "run")
	query.Set("includeAccessions", strings.Join(runs, ","))
	query.Set("fields", "run_accession")
	query.Set("format", "tsv")
	raw, err := s.get(ctx, s.base.Join(query, "search"))
	if err != nil {
		return nil, nil, err
	}
	rows := strings.Fields(string(raw.Body))
	if len(rows) == 0 || rows[0] != "run_accession" {
		return nil, nil, &model.SourceError{Source: sourceID, Kind: model.SourceNotTabular, Detail: "the search for runs did not answer with the column it was asked for"}
	}
	return raw, rows[1:], nil
}

func (s *Source) publicAtDDBJ(ctx context.Context, run string) (bool, error) {
	resp, err := s.transport.Get(ctx, mustEndpoint(ddbjRunURL).Join(nil, run), nil)
	var absent *transport.NotFoundError
	switch {
	case errors.As(err, &absent):
		return false, nil
	case err != nil:
		return false, &model.SourceError{Source: sourceID, Kind: model.SourceUnavailable, Detail: "the DDBJ, the archive of the run, did not answer", Err: err}
	}
	defer resp.Body.Close()
	return true, nil
}

func mustEndpoint(address string) secret.Endpoint {
	endpoint, err := secret.NewEndpoint(address)
	if err != nil {
		panic(err)
	}
	return endpoint
}
