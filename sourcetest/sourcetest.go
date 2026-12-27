// Package sourcetest is the conformance suite of a source adapter: what
// every implementation of source.Source must do, whoever wrote it. An adapter's
// own tests call Run with recorded responses, as those of examples/clinic do.
package sourcetest

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"go.uber.org/goleak"
	"golang.org/x/sync/errgroup"

	"github.com/colligo-go/colligo/internal/format"
	"github.com/colligo-go/colligo/internal/guard"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
	"github.com/colligo-go/colligo/source"
	"github.com/colligo-go/colligo/transport"
)

// Case describes an adapter to Run. Found is an accession that lists a file and
// NotFound one whose answer has no row, or a 404 when NotFoundBody is nil. Sentinel
// is a value of FoundBody that no adapter needs, such as the name of a patient.
type Case struct {
	New          func(t transport.Transport) source.Source
	Found        string
	FoundBody    []byte
	NotFound     string
	NotFoundBody []byte
	ContentType  string
	Sentinel     string
	// MadeFrom is the value of FoundBody that the adapter makes the names of its
	// files from, such as the number of an entry, when FoundBody has none of them.
	MadeFrom string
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

// Get answers with Err when there is one, and else with Body under Status, which is
// 200 when it is 0.
func (r *Recorder) Get(ctx context.Context, endpoint secret.Endpoint, _ *transport.ByteRange) (*transport.Response, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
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

func (r *Recorder) asked(endpoint secret.Endpoint) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.ContainsFunc(r.endpoints, func(e secret.Endpoint) bool { return reflect.DeepEqual(e, endpoint) })
}

type noContent struct{}

func (noContent) RoundTrip(r *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: http.StatusNoContent, Header: http.Header{}, Body: http.NoBody, Request: r}, nil
}

type forbidden struct{ t *testing.T }

func (f forbidden) RoundTrip(r *http.Request) (*http.Response, error) {
	f.t.Errorf("the adapter asked %s by http.DefaultTransport: it must reach the source through the transport it is given", r.URL.Host)
	return nil, errors.New("no network here")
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

func rule(t *testing.T, title string, check func(t *testing.T)) {
	t.Helper()
	t.Run(title, func(t *testing.T) {
		defer goleak.VerifyNone(t, goleak.IgnoreCurrent())
		check(t)
	})
}

var hostileNames = []string{
	"../../etc/passwd",
	`..\..\windows\system32`,
	"name\x00null",
	"name/with/separator",
	strings.Repeat("n", 256),
	"\u0430rquivo.fastq.gz",
	"CON", "NUL", "PRN",
	" file .fastq.gz ",
	"-rf",
}

func firstFile(fetched source.Fetched) (atSource secret.Name, listed bool) {
	for _, s := range fetched.Samples {
		for _, a := range s.Artifacts {
			return a.URL.Base(), true
		}
	}
	return secret.Name{}, false
}

func (c Case) with(t *testing.T, listed secret.Name, hostile string) []byte {
	t.Helper()
	written := []byte(hostile)
	if strings.Contains(c.ContentType, "json") {
		quoted, err := json.Marshal(hostile)
		if err != nil {
			t.Fatal(err)
		}
		written = quoted[1 : len(quoted)-1]
	}
	name := cmp.Or(c.MadeFrom, listed.String())
	body := bytes.ReplaceAll(c.FoundBody, []byte(name), written)
	if bytes.Equal(body, c.FoundBody) {
		t.Fatalf("the answer for %s does not have %s, which names a file that it lists: when the adapter makes the name, MadeFrom is what it makes it from", c.Found, name)
	}
	return body
}

func fetchAnswer(t *testing.T, c Case, body []byte, hostile string) (fetched source.Fetched) {
	t.Helper()
	defer func() {
		if stopped := recover(); stopped != nil {
			t.Fatalf("the file name %q made the adapter panic: %v", hostile, stopped)
		}
	}()
	fetched, _ = c.New(&Recorder{Body: body, ContentType: c.ContentType}).Fetch(context.Background(), c.Found)
	return fetched
}

func everyRun(fetched source.Fetched) []model.Sample {
	return slices.Concat(fetched.Samples, fetched.SetAside)
}

func saysWhy(s model.Sample) bool {
	condemns := func(status string) bool { return status != "" && !strings.EqualFold(status, "public") }
	return condemns(s.SourceStatus) || slices.ContainsFunc(s.Artifacts, func(a model.Artifact) bool { return condemns(a.SourceStatus) })
}

func checkCounts(t *testing.T, s model.Sample) {
	t.Helper()
	reads, bases := s.Declared.ReadCount, s.Declared.BaseCount
	switch {
	case reads != nil && *reads < 0:
		t.Errorf("%s declares %d reads", s.Accession, *reads)
	case bases != nil && *bases < 0:
		t.Errorf("%s declares %d bases", s.Accession, *bases)
	case reads != nil && bases != nil && *bases < *reads:
		t.Errorf("%s declares %d reads and %d bases: a read has at least one", s.Accession, *reads, *bases)
	}
}

// Run holds an adapter to every rule of docs/TESTING.md §1. It changes the
// environment of the process while it runs, so a parallel test cannot call it.
func Run(t *testing.T, c Case) {
	rule(t, "found", func(t *testing.T) {
		r := &Recorder{Body: c.FoundBody, ContentType: c.ContentType}
		fetched, err := c.New(r).Fetch(context.Background(), c.Found)
		if err != nil {
			t.Fatalf("Fetch(%s): %v", c.Found, err)
		}
		if len(fetched.Samples) == 0 {
			t.Fatalf("Fetch(%s) declared no sample", c.Found)
		}
		if _, listed := firstFile(fetched); !listed {
			t.Fatalf("Fetch(%s) declared no file: the suite needs an accession that lists one", c.Found)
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

	rule(t, "sentinel", func(t *testing.T) {
		if c.Sentinel == "" {
			t.Skip("the case names no sentinel")
		}
		if !bytes.Contains(c.FoundBody, []byte(c.Sentinel)) {
			t.Fatalf("the answer for %s does not have the sentinel: put it in a field that the adapter does not need", c.Found)
		}
		fetched, err := c.New(&Recorder{Body: c.FoundBody, ContentType: c.ContentType}).Fetch(context.Background(), c.Found)
		fetched.Raw = nil
		if strings.Contains(printed(fetched, err), c.Sentinel) {
			t.Fatal("the sentinel is in what the adapter returns: take from the answer only what the study needs")
		}
	})

	rule(t, "hosts", func(t *testing.T) {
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
		for _, s := range everyRun(fetched) {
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

	rule(t, "pure", func(t *testing.T) {
		r := &Recorder{Body: c.FoundBody, ContentType: c.ContentType}
		adapter := c.New(r)
		first, err := adapter.Fetch(context.Background(), c.Found)
		if err != nil {
			t.Fatal(err)
		}
		var g errgroup.Group
		results := make([]source.Fetched, 4)
		for i := range results {
			guard.Go(&g, func() error {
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

	rule(t, "declared", func(t *testing.T) {
		r := &Recorder{Body: c.FoundBody, ContentType: c.ContentType}
		adapter := c.New(r)
		fetched, err := adapter.Fetch(context.Background(), c.Found)
		if err != nil {
			t.Fatal(err)
		}
		given, known := map[string]bool{}, map[string]bool{}
		for _, s := range fetched.Samples {
			known[s.Accession] = true
		}
		for _, issue := range fetched.Issues {
			known[issue.Subject] = true
		}
		for _, s := range everyRun(fetched) {
			if given[s.Accession] {
				t.Errorf("%s is given twice: a run is either in Samples or in SetAside, once", s.Accession)
			}
			given[s.Accession] = true
			checkCounts(t, s)
			resolved, err := adapter.Resolve(context.Background(), s)
			if err != nil || !reflect.DeepEqual(resolved, s.Artifacts) {
				t.Errorf("Resolve(%s) gave %d files (%v), and Fetch declared %d", s.Accession, len(resolved), err, len(s.Artifacts))
			}
			for _, a := range s.Artifacts {
				if _, named := format.FromName(a.Name); a.Format == "" || named != "" && !format.Known(a.Format) {
					t.Errorf("%s is of the format %q, which Colligo does not know", a.Name, a.Format)
				}
				if r.asked(a.URL) {
					t.Errorf("%s is a file, and Fetch asked for it: the metadata comes without any content", a.URL)
				}
			}
		}
		for _, s := range fetched.SetAside {
			if !saysWhy(s) {
				t.Errorf("%s is set aside, and neither its status nor the one of a file says why", s.Accession)
			}
			if s.ReplacedBy != "" && !known[s.ReplacedBy] {
				t.Errorf("%s says that %s replaced it, and neither Samples nor an issue has that run", s.Accession, s.ReplacedBy)
			}
		}
	})

	rule(t, "by itself", func(t *testing.T) {
		folder := t.TempDir()
		t.Chdir(folder)
		for _, variable := range []string{"HOME", "TMPDIR", "TMP", "XDG_CACHE_HOME", "XDG_CONFIG_HOME"} {
			t.Setenv(variable, folder)
		}
		network := http.DefaultTransport
		http.DefaultTransport = forbidden{t}
		t.Cleanup(func() { http.DefaultTransport = network })
		if _, err := c.New(&Recorder{Body: c.FoundBody, ContentType: c.ContentType}).Fetch(context.Background(), c.Found); err != nil {
			t.Fatal(err)
		}
		left, err := os.ReadDir(folder)
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range left {
			t.Errorf("the adapter left %s in the folder: it keeps nothing on disk", entry.Name())
		}
	})

	rule(t, "cancelled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		r := &Recorder{Body: c.FoundBody, ContentType: c.ContentType}
		fetched, err := c.New(r).Fetch(ctx, c.Found)
		if !errors.Is(err, context.Canceled) || len(fetched.Samples) > 0 || r.Requests() > 0 {
			t.Fatalf("a cancelled Fetch gave %v, %d samples and %d requests, want context.Canceled and nothing else", err, len(fetched.Samples), r.Requests())
		}
	})

	rule(t, "hostile names", func(t *testing.T) {
		fetched, err := c.New(&Recorder{Body: c.FoundBody, ContentType: c.ContentType}).Fetch(context.Background(), c.Found)
		if err != nil {
			t.Fatal(err)
		}
		file, listed := firstFile(fetched)
		if !listed {
			t.Skip("found says that no file is listed")
		}
		for _, hostile := range hostileNames {
			for _, s := range everyRun(fetchAnswer(t, c, c.with(t, file, hostile), hostile)) {
				for _, a := range s.Artifacts {
					if a.Name != a.Name.Base() {
						t.Errorf("the file name %q is one in another folder: an adapter gives a name without any", a.Name.String())
					}
				}
			}
		}
	})

	rule(t, "not found", func(t *testing.T) {
		r := &Recorder{Body: c.NotFoundBody, ContentType: c.ContentType}
		if c.NotFoundBody == nil {
			r.Err = &transport.NotFoundError{Status: http.StatusNotFound}
		}
		fetched, err := c.New(r).Fetch(context.Background(), c.NotFound)
		var nf *model.NotFoundError
		if !errors.As(err, &nf) {
			t.Fatalf("an accession that the source does not have gave %v, want model.NotFoundError", err)
		}
		if c.NotFoundBody == nil {
			checkPrinted(t, fetched, err)
			return
		}
		if len(fetched.Raw) == 0 || !bytes.Equal(fetched.Raw[len(fetched.Raw)-1].Body, c.NotFoundBody) {
			t.Fatal("the response that found nothing is not in Raw")
		}
		checkPrinted(t, fetched, err)
	})

	rule(t, "raw on error", func(t *testing.T) {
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

	rule(t, "refused", func(t *testing.T) {
		for _, refusal := range []error{
			&transport.AuthError{Status: http.StatusUnauthorized},
			&transport.RetryAfterError{After: time.Hour, Cap: time.Minute},
			&transport.RetryExhaustedError{Attempts: 5, Err: &transport.StatusError{Status: http.StatusServiceUnavailable}},
		} {
			_, err := c.New(&Recorder{Err: refusal}).Fetch(context.Background(), c.Found)
			if !errors.Is(err, refusal) {
				t.Errorf("the refusal of the transport is lost: %T became %v, and nothing tells it to wait or to look at the key", refusal, err)
			}
		}
	})

	rule(t, "transport failure", func(t *testing.T) {
		r := &Recorder{Err: errors.New("connection refused")}
		fetched, err := c.New(r).Fetch(context.Background(), c.Found)
		if err == nil {
			t.Fatal("a transport that failed gave no error")
		}
		var sourceErr *model.SourceError
		if !errors.As(err, &sourceErr) {
			t.Fatalf("a transport failure gave %T, want model.SourceError", err)
		}
		if len(fetched.Samples) != 0 {
			t.Fatal("samples were declared without a response")
		}
		checkPrinted(t, fetched, err)
	})
}
