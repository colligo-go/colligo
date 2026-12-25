// Package sourcetest is the conformance suite of a source adapter: what
// every implementation of source.Source must do, whoever wrote it. An
// adapter's own tests call Run with recorded responses.
package sourcetest

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
	"github.com/colligo-go/colligo/source"
	"github.com/colligo-go/colligo/transport"
)

// Case describes an adapter to Run, which gives New its only way to the
// network. Found is an accession with at least one sample and NotFound one
// whose answer has no row, each with its recorded body.
type Case struct {
	New          func(t transport.Transport) source.Source
	Found        string
	FoundBody    []byte
	NotFound     string
	NotFoundBody []byte
	ContentType  string
}

// Recorder is a transport that answers every request with one body and
// keeps what it was asked.
type Recorder struct {
	Body        []byte
	ContentType string
	Status      int
	Err         error

	mu        sync.Mutex
	endpoints []secret.Endpoint
}

var _ transport.Transport = (*Recorder)(nil)

func (r *Recorder) Get(_ context.Context, endpoint secret.Endpoint, _ *transport.ByteRange) (*transport.Response, error) {
	r.mu.Lock()
	r.endpoints = append(r.endpoints, endpoint)
	r.mu.Unlock()
	if r.Err != nil {
		return nil, r.Err
	}
	status := r.Status
	if status == 0 {
		status = 200
	}
	return &transport.Response{
		Status:        status,
		ContentType:   r.ContentType,
		ContentLength: int64(len(r.Body)),
		Total:         int64(len(r.Body)),
		Body:          io.NopCloser(bytes.NewReader(r.Body)),
	}, nil
}

func (r *Recorder) Requests() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.endpoints)
}

type noContent struct{}

func (noContent) RoundTrip(r *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: http.StatusNoContent, Header: http.Header{}, Body: http.NoBody, Request: r}, nil
}

func withoutTimes(f source.Fetched) source.Fetched {
	raw := make([]model.RawResponse, len(f.Raw))
	for i, r := range f.Raw {
		r.FetchedAt = time.Time{}
		raw[i] = r
	}
	f.Raw = raw
	return f
}

func printed(values ...any) string {
	var b strings.Builder
	for _, v := range values {
		for _, verb := range []string{"%v", "%+v", "%#v", "%s"} {
			fmt.Fprintf(&b, verb+"\n", v)
		}
	}
	return b.String()
}

var urlWithQuery = regexp.MustCompile(`[a-z][a-z0-9+.-]*://[^\s"'<>]*\?[^\s"'<>]*=`)

func checkPrinted(t *testing.T, fetched source.Fetched, err error) {
	t.Helper()
	text := printed(fetched, err)
	if err != nil {
		text += err.Error()
	}
	if urlWithQuery.MatchString(text) {
		t.Fatal("a URL with its query appears in what the adapter returns: a query may carry a credential, and secret.Endpoint prints a URL without it")
	}
}

func Run(t *testing.T, c Case) {
	t.Run("found", func(t *testing.T) {
		r := &Recorder{Body: c.FoundBody, ContentType: c.ContentType}
		fetched, err := c.New(r).Fetch(context.Background(), c.Found)
		if err != nil {
			t.Fatalf("Fetch(%s): %v", c.Found, err)
		}
		if len(fetched.Samples) == 0 {
			t.Fatalf("Fetch(%s) declared no sample", c.Found)
		}
		if len(fetched.Raw) == 0 || !bytes.Equal(fetched.Raw[len(fetched.Raw)-1].Body, c.FoundBody) {
			t.Fatal("the response read is not in Raw")
		}
		if r.Requests() == 0 {
			t.Fatal("the adapter answered without asking its transport: it must reach the source through the transport alone")
		}
		if fetched.Experiment.Source == "" || fetched.Experiment.Source != c.New(r).ID() {
			t.Fatalf("experiment source %q, adapter id %q", fetched.Experiment.Source, c.New(r).ID())
		}
		checkPrinted(t, fetched, err)
	})

	t.Run("hosts", func(t *testing.T) {
		r := &Recorder{Body: c.FoundBody, ContentType: c.ContentType}
		adapter := c.New(r)
		if len(adapter.Hosts()) == 0 {
			t.Fatal("the adapter declares no host: Hosts names the domains it answers from")
		}
		fetched, err := adapter.Fetch(context.Background(), c.Found)
		if err != nil {
			t.Fatal(err)
		}
		reached := r.endpoints
		for _, s := range fetched.Samples {
			for _, a := range s.Artifacts {
				reached = append(reached, a.URL)
			}
		}
		opts := []transport.Option{transport.WithHTTPClient(&http.Client{Transport: noContent{}})}
		for _, host := range adapter.Hosts() {
			opts = append(opts, transport.WithRate(host, 1e9))
		}
		if keyed, ok := adapter.(source.Keyed); ok {
			goes := keyed.Key()
			opts = append(opts, transport.WithKey(goes.Host, goes.Header, secret.NewSecret("key")), transport.WithRate(goes.Host, goes.Rate))
		}
		net, err := transport.New(adapter.Hosts(), opts...)
		if err != nil {
			t.Fatal(err)
		}
		for _, endpoint := range reached {
			var foreign *transport.ForeignHostError
			if _, err := net.Get(context.Background(), endpoint, nil); errors.As(err, &foreign) {
				t.Errorf("%s is not on a host that the adapter declares", endpoint)
			}
		}
	})

	t.Run("pure", func(t *testing.T) {
		r := &Recorder{Body: c.FoundBody, ContentType: c.ContentType}
		adapter := c.New(r)
		first, err := adapter.Fetch(context.Background(), c.Found)
		if err != nil {
			t.Fatal(err)
		}
		var g errgroup.Group
		results := make([]source.Fetched, 4)
		for i := range results {
			g.Go(func() error {
				f, err := adapter.Fetch(context.Background(), c.Found)
				results[i] = f
				return err
			})
		}
		if err := g.Wait(); err != nil {
			t.Fatal(err)
		}
		for _, again := range results {
			if !reflect.DeepEqual(withoutTimes(first), withoutTimes(again)) {
				t.Fatal("the same responses gave another result: Fetch must be a function of what the transport answers")
			}
		}
		other := c.New(&Recorder{Body: c.FoundBody, ContentType: c.ContentType})
		fresh, err := other.Fetch(context.Background(), c.Found)
		if err != nil || !reflect.DeepEqual(withoutTimes(first), withoutTimes(fresh)) {
			t.Fatalf("a second adapter gave another result (%v): an adapter holds no state between calls", err)
		}
	})

	t.Run("not found", func(t *testing.T) {
		r := &Recorder{Body: c.NotFoundBody, ContentType: c.ContentType}
		fetched, err := c.New(r).Fetch(context.Background(), c.NotFound)
		var nf *model.NotFoundError
		if !errors.As(err, &nf) {
			t.Fatalf("an answer with no row gave %v, want model.NotFoundError", err)
		}
		if len(fetched.Raw) == 0 || !bytes.Equal(fetched.Raw[len(fetched.Raw)-1].Body, c.NotFoundBody) {
			t.Fatal("the response that found nothing is not in Raw")
		}
		checkPrinted(t, fetched, err)
	})

	t.Run("raw on error", func(t *testing.T) {
		html := []byte("<!DOCTYPE html>\n<html><body><h1>500 Internal Server Error</h1></body></html>\n")
		r := &Recorder{Body: html, ContentType: "text/html"}
		fetched, err := c.New(r).Fetch(context.Background(), c.Found)
		if err == nil {
			t.Fatal("an HTML page in place of the metadata was accepted")
		}
		if len(fetched.Raw) == 0 || !bytes.Equal(fetched.Raw[len(fetched.Raw)-1].Body, html) {
			t.Fatal("the response that failed is not in Raw: it is the evidence of the failure")
		}
		checkPrinted(t, fetched, err)
	})

	t.Run("transport failure", func(t *testing.T) {
		r := &Recorder{Err: errors.New("connection refused")}
		fetched, err := c.New(r).Fetch(context.Background(), c.Found)
		if err == nil {
			t.Fatal("a transport that failed gave no error")
		}
		var se *model.SourceError
		if !errors.As(err, &se) {
			t.Fatalf("a transport failure gave %T, want model.SourceError", err)
		}
		if len(fetched.Samples) != 0 {
			t.Fatal("samples were declared without a response")
		}
		checkPrinted(t, fetched, err)
	})
}
