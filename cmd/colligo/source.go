package main

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"

	"lukechampine.com/blake3"

	"github.com/colligo-go/colligo/cmd/colligo/internal/doors"
	"github.com/colligo-go/colligo/internal/request"
	"github.com/colligo-go/colligo/internal/upstream"
	"github.com/colligo-go/colligo/internal/verifier"
	"github.com/colligo-go/colligo/logf"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/source"
	"github.com/colligo-go/colligo/transport"
)

func adapterFor(id string, net transport.Transport, log *logf.Logger) (source.Source, error) {
	if net == nil {
		var opts []transport.Option
		if log != nil {
			opts = append(opts, transport.WithLogger(log))
		}
		client, err := transport.New(doors.Adapter(id, nil).Hosts(), opts...)
		if err != nil {
			return nil, err
		}
		net = client
	}
	return doors.Adapter(id, net), nil
}

func fetcher(net transport.Transport, log *logf.Logger, held []string) verifier.Fetch {
	return func(ctx context.Context, ref request.SourceRef) (verifier.Declaration, error) {
		adapter, err := adapterFor(ref.ID, net, log)
		if err != nil {
			return verifier.Declaration{}, err
		}
		log.Debug("source query", logf.Str("source", ref.ID), logf.Str("accession", ref.Accession))
		answer, err := upstream.Fetch(ctx, adapter, ref.Accession, held)
		logFetched(log, answer.Fetched, err)
		if err != nil && len(answer.Withdrawn) == 0 {
			return verifier.Declaration{}, err
		}
		samples, issues := answer.Declared()
		return verifier.Declaration{Source: ref.ID, Accession: ref.Accession, Samples: samples, Issues: issues}, nil
	}
}

func logFetched(log *logf.Logger, fetched source.Fetched, err error) {
	for _, raw := range fetched.Raw {
		digest := blake3.Sum256(raw.Body)
		log.Debug("source response body",
			logf.Endpoint("url", raw.URL),
			logf.Int("status", int64(raw.StatusCode)),
			logf.Str("content_type", raw.ContentType),
			logf.Int("size", int64(len(raw.Body))),
			logf.Str("blake3", hex.EncodeToString(digest[:])))
	}
	for _, issue := range fetched.Issues {
		log.Debug("source row issue",
			logf.Str("code", issue.Code),
			logf.Str("severity", string(issue.Severity)),
			logf.Str("subject", issue.Subject))
	}
	if err != nil {
		log.Debug("source response unusable", logf.Err(err))
		return
	}
	log.Debug("source response parsed", logf.Int("runs", int64(len(fetched.Samples))), logf.Int("issues", int64(len(fetched.Issues))))
}

func sourceFailed(failure *verifier.FetchError, stderr io.Writer) int {
	if errors.Is(failure, context.Canceled) {
		fmt.Fprintln(stderr, "colligo: interrupted; nothing was saved and nothing is half-done")
		return verifier.ExitInterrupted
	}
	var bad *model.SourceError
	if errors.As(failure, &bad) && bad.Kind == model.SourceInvalidAccession {
		fmt.Fprintf(stderr, "colligo check --source: %q: %s\n", failure.Ref.Accession, bad.Detail)
		return verifier.ExitUsage
	}
	fmt.Fprintf(stderr, "colligo check --source: %v\nnothing was compared with the source and nothing is verified\n", failure)
	return verifier.ExitFatal
}
