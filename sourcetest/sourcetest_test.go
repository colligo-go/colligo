package sourcetest_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
	"github.com/colligo-go/colligo/source"
	"github.com/colligo-go/colligo/sourcetest"
	"github.com/colligo-go/colligo/transport"
)

var instances atomic.Int64

type lines struct {
	net      transport.Transport
	broken   string
	instance int64
	calls    atomic.Int64
}

func (l *lines) ID() string { return "lines" }

func (l *lines) Hosts() []string {
	if l.broken == "declares no host" {
		return nil
	}
	return []string{"lines.example"}
}

func (l *lines) Key() source.Key {
	if l.broken == "sends its key to a host it does not declare" {
		return source.Key{Host: "elsewhere.example", Header: "X-Api-Key", Rate: 10}
	}
	return source.Key{Host: "lines.example", Header: "X-Api-Key", Rate: 10}
}

func (l *lines) Resolve(context.Context, model.Sample) ([]model.Artifact, error) { return nil, nil }

func (l *lines) Fetch(ctx context.Context, accession string) (source.Fetched, error) {
	out := source.Fetched{Experiment: model.Experiment{ID: accession, Source: "lines"}}
	host := "lines.example"
	if l.broken == "asks a host it does not declare" {
		host = "elsewhere.example"
	}
	endpoint, err := secret.NewEndpoint("https://" + host + "/" + accession)
	if err != nil {
		return out, err
	}
	if l.broken == "asks no transport" {
		out.Samples = []model.Sample{{Accession: "S1"}}
		out.Raw = []model.RawResponse{{Source: "lines", URL: endpoint, Body: []byte("S1\nS2\n")}}
		return out, nil
	}
	resp, err := l.net.Get(ctx, endpoint, nil)
	if err != nil {
		switch l.broken {
		case "ignores a failed transport":
			return out, nil
		case "returns the transport error as it is":
			return out, err
		case "declares samples without a response":
			out.Samples = []model.Sample{{Accession: "S1"}}
		}
		return out, &model.SourceError{Source: "lines", Kind: model.SourceUnavailable, Detail: "the transport failed", Err: err}
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return out, &model.SourceError{Source: "lines", Kind: model.SourceUnavailable, Detail: "the body could not be read", Err: err}
	}
	raw := model.RawResponse{Source: "lines", URL: endpoint, StatusCode: resp.Status, ContentType: resp.ContentType, FetchedAt: time.Now(), Body: body}
	switch {
	case bytes.HasPrefix(body, []byte("<!DOCTYPE")) && l.broken != "accepts an HTML page":
		if l.broken != "drops an HTML page" {
			out.Raw = append(out.Raw, raw)
		}
		return out, &model.SourceError{Source: "lines", Kind: model.SourceUnexpectedStatus, Detail: "an HTML page"}
	case len(bytes.TrimSpace(body)) == 0:
		if l.broken != "drops the answer that found nothing" {
			out.Raw = append(out.Raw, raw)
		}
		if l.broken == "finds nothing without saying so" {
			return out, errors.New("nothing")
		}
		return out, &model.NotFoundError{Source: "lines", Accession: accession}
	}
	if l.broken != "drops the response" {
		out.Raw = append(out.Raw, raw)
	}
	for _, line := range strings.Fields(string(body)) {
		out.Samples = append(out.Samples, model.Sample{Accession: line})
	}
	switch l.broken {
	case "lists a file on a host it does not declare":
		file, err := secret.NewEndpoint("https://elsewhere.example/S1.fastq.gz")
		if err != nil {
			return out, err
		}
		out.Samples[0].Artifacts = []model.Artifact{{URL: file}}
	case "fails on a good answer":
		return out, errors.New("broken")
	case "declares no sample":
		out.Samples = nil
	case "names another source":
		out.Experiment.Source = "other"
	case "prints a URL with its query":
		out.Issues = []model.ValidationIssue{{Message: "see https://lines.example/x?token=abc"}}
	case "answers differently each call":
		out.Samples[0].Layout = strconv.FormatInt(l.calls.Add(1), 10)
	case "keeps state per adapter":
		out.Samples[0].Layout = strconv.FormatInt(l.instance, 10)
	}
	return out, nil
}

func linesCase(broken string) sourcetest.Case {
	return sourcetest.Case{
		New: func(net transport.Transport) source.Source {
			return &lines{net: net, broken: broken, instance: instances.Add(1)}
		},
		Found:        "ACC1",
		FoundBody:    []byte("S1\nS2\n"),
		NotFound:     "ACC2",
		NotFoundBody: []byte("\n"),
		ContentType:  "text/plain",
	}
}

func TestAConformingAdapterPassesTheSuite(t *testing.T) {
	sourcetest.Run(t, linesCase(""))
}

func TestBrokenAdapterChild(t *testing.T) {
	broken := os.Getenv("SOURCETEST_BROKEN")
	if broken == "" {
		t.Skip("run by TestEachRuleFailsAnAdapterThatBreaksIt")
	}
	sourcetest.Run(t, linesCase(broken))
}

func TestEachRuleFailsAnAdapterThatBreaksIt(t *testing.T) {
	rules := map[string]string{
		"fails on a good answer":                      "Fetch(ACC1): broken",
		"declares no sample":                          "declared no sample",
		"drops the response":                          "the response read is not in Raw",
		"asks no transport":                           "without asking its transport",
		"names another source":                        `experiment source "other"`,
		"prints a URL with its query":                 "a URL with its query appears",
		"answers differently each call":               "the same responses gave another result",
		"keeps state per adapter":                     "a second adapter gave another result",
		"finds nothing without saying so":             "want model.NotFoundError",
		"drops the answer that found nothing":         "the response that found nothing is not in Raw",
		"accepts an HTML page":                        "an HTML page in place of the metadata was accepted",
		"drops an HTML page":                          "the response that failed is not in Raw",
		"ignores a failed transport":                  "a transport that failed gave no error",
		"returns the transport error as it is":        "want model.SourceError",
		"declares samples without a response":         "samples were declared without a response",
		"declares no host":                            "the adapter declares no host",
		"asks a host it does not declare":             "https://elsewhere.example/ACC1 is not on a host that the adapter declares",
		"sends its key to a host it does not declare": `the key for "elsewhere.example" goes to a host that the client does not contact`,
		"lists a file on a host it does not declare":  "https://elsewhere.example/S1.fastq.gz is not on a host that the adapter declares",
	}
	for broken, want := range rules {
		t.Run(broken, func(t *testing.T) {
			t.Parallel()
			cmd := exec.Command(os.Args[0], "-test.run=^TestBrokenAdapterChild$", "-test.count=1")
			cmd.Env = append(os.Environ(), "SOURCETEST_BROKEN="+broken)
			out, err := cmd.CombinedOutput()
			var exit *exec.ExitError
			if !errors.As(err, &exit) {
				t.Fatalf("the suite passed an adapter that %s (%v):\n%s", broken, err, out)
			}
			if !strings.Contains(string(out), want) {
				t.Fatalf("an adapter that %s failed, but not with %q:\n%s", broken, want, out)
			}
		})
	}
}
