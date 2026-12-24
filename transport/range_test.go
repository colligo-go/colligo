package transport_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/colligo-go/colligo/transport"
)

type seenRequest struct {
	mu     sync.Mutex
	header http.Header
}

func (s *seenRequest) store(r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.header = r.Header.Clone()
}

func (s *seenRequest) get(key string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.header.Get(key)
}

func partial(start, end, total, etag string, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		if etag != "" {
			w.Header().Set("ETag", etag)
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Range", "bytes "+start+"-"+end+"/"+total)
		w.WriteHeader(http.StatusPartialContent)
		_, _ = io.WriteString(w, body)
	}
}

func whole(etag, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		if etag != "" {
			w.Header().Set("ETag", etag)
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = io.WriteString(w, body)
	}
}

func TestDataRequestSendsRangeIfRangeAndIdentity(t *testing.T) {
	seen := &seenRequest{}
	srv, _ := serve(t, func(w http.ResponseWriter, r *http.Request) {
		seen.store(r)
		partial("5", "9", "10", `"v1"`, "56789")(w, r)
	})
	c := newClient(t, newFakeClock())
	resp, err := c.Get(context.Background(), endpointOf(t, srv.URL+"/f"), &transport.ByteRange{Start: 5, End: -1, IfRange: `"v1"`})
	if err != nil {
		t.Fatal(err)
	}
	readAll(t, resp)
	for header, want := range map[string]string{"Range": "bytes=5-", "If-Range": `"v1"`, "Accept-Encoding": "identity"} {
		if got := seen.get(header); got != want {
			t.Errorf("%s: %q, want %q", header, got, want)
		}
	}
}

func TestClosedRangeIsSentAsAsked(t *testing.T) {
	seen := &seenRequest{}
	srv, _ := serve(t, func(w http.ResponseWriter, r *http.Request) {
		seen.store(r)
		partial("8", "15", "40", "", "89abcdef")(w, r)
	})
	c := newClient(t, newFakeClock())
	resp, err := c.Get(context.Background(), endpointOf(t, srv.URL), &transport.ByteRange{Start: 8, End: 15})
	if err != nil {
		t.Fatal(err)
	}
	readAll(t, resp)
	if got := seen.get("Range"); got != "bytes=8-15" {
		t.Fatalf("range %q", got)
	}
	if got := seen.get("If-Range"); got != "" {
		t.Fatalf("if-range %q without a validator", got)
	}
}

func TestPartialContentStreamsFromTheRequestedOffset(t *testing.T) {
	srv, _ := serve(t, partial("5", "9", "10", `"v1"`, "56789"))
	c := newClient(t, newFakeClock())
	resp, err := c.Get(context.Background(), endpointOf(t, srv.URL), &transport.ByteRange{Start: 5, End: -1, IfRange: `"v1"`})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Status != 206 || resp.Start != 5 || resp.Total != 10 || resp.Validator != `"v1"` {
		t.Fatalf("response %+v", resp)
	}
	if got := readAll(t, resp); got != "56789" {
		t.Fatalf("body %q", got)
	}
}

func TestWholeBodyFromByteZeroIsAccepted(t *testing.T) {
	srv, _ := serve(t, whole(`"v1"`, "0123456789"))
	c := newClient(t, newFakeClock())
	for _, ifRange := range []string{"", `"v1"`} {
		resp, err := c.Get(context.Background(), endpointOf(t, srv.URL), &transport.ByteRange{Start: 0, End: -1, IfRange: ifRange})
		if err != nil {
			t.Fatalf("if-range %q: %v", ifRange, err)
		}
		if resp.Status != 200 || resp.Start != 0 || resp.Total != 10 || resp.Validator != `"v1"` {
			t.Fatalf("response %+v", resp)
		}
		if got := readAll(t, resp); got != "0123456789" {
			t.Fatalf("body %q", got)
		}
	}
}

func TestOKToAResumeIsRangeUnsupported(t *testing.T) {
	for _, ifRange := range []string{"", `"v1"`} {
		srv, calls := serve(t, whole(`"v1"`, "0123456789"))
		c := newClient(t, newFakeClock())
		_, err := c.Get(context.Background(), endpointOf(t, srv.URL+"/f?key=SENTINEL-QUERY"), &transport.ByteRange{Start: 5, End: -1, IfRange: ifRange})
		var unsupported *transport.RangeUnsupportedError
		if !errors.As(err, &unsupported) || unsupported.Start != 5 || calls.Load() != 1 {
			t.Fatalf("if-range %q: error %v after %d calls", ifRange, err, calls.Load())
		}
		if strings.Contains(err.Error(), "SENTINEL-QUERY") || !strings.Contains(err.Error(), "ignored the range from byte 5") {
			t.Fatalf("message %q", err)
		}
	}
}

func TestPreconditionFailedIsSuperseded(t *testing.T) {
	srv, calls := serve(t, status(http.StatusPreconditionFailed))
	c := newClient(t, newFakeClock())
	_, err := c.Get(context.Background(), endpointOf(t, srv.URL), &transport.ByteRange{Start: 5, End: -1, IfRange: `"v1"`})
	var superseded *transport.SupersededError
	if !errors.As(err, &superseded) || superseded.Status != 412 || calls.Load() != 1 {
		t.Fatalf("error %v after %d calls", err, calls.Load())
	}
}

func TestAnswerUnderAnotherValidatorIsSuperseded(t *testing.T) {
	cases := map[string]struct {
		handler http.HandlerFunc
		start   int64
	}{
		"200 from zero":         {whole(`"v2"`, "0123456789"), 0},
		"200 on resume":         {whole(`"v2"`, "0123456789"), 5},
		"200 without validator": {whole("", "0123456789"), 5},
		"206 on resume":         {partial("5", "9", "10", `"v2"`, "56789"), 5},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			srv, _ := serve(t, tc.handler)
			c := newClient(t, newFakeClock())
			_, err := c.Get(context.Background(), endpointOf(t, srv.URL), &transport.ByteRange{Start: tc.start, End: -1, IfRange: `"v1"`})
			var superseded *transport.SupersededError
			if !errors.As(err, &superseded) || superseded.Sent != `"v1"` {
				t.Fatalf("error %v", err)
			}
			if superseded.Severity() != "blocking" || !strings.Contains(err.Error(), "replaced the file") {
				t.Fatalf("severity %s message %q", superseded.Severity(), err)
			}
		})
	}
}

func TestPartialContentWithoutAValidatorKeepsTheOneSent(t *testing.T) {
	srv, _ := serve(t, partial("5", "9", "10", "", "56789"))
	c := newClient(t, newFakeClock())
	resp, err := c.Get(context.Background(), endpointOf(t, srv.URL), &transport.ByteRange{Start: 5, End: -1, IfRange: `"v1"`})
	if err != nil {
		t.Fatal(err)
	}
	if got := readAll(t, resp); got != "56789" {
		t.Fatalf("body %q", got)
	}
}

func TestPartialContentThatIsNotTheAskedRangeIsRefused(t *testing.T) {
	cases := map[string]string{
		"other offset":  "bytes 0-9/10",
		"no unit":       "0-9/10",
		"no total":      "bytes 5-9",
		"no dash":       "bytes 5/10",
		"bad start":     "bytes x-9/10",
		"end before":    "bytes 5-4/10",
		"total too low": "bytes 5-9/9",
		"bad total":     "bytes 5-9/ten",
		"missing":       "",
	}
	for name, value := range cases {
		t.Run(name, func(t *testing.T) {
			srv, _ := serve(t, func(w http.ResponseWriter, _ *http.Request) {
				if value != "" {
					w.Header().Set("Content-Range", value)
				}
				w.WriteHeader(http.StatusPartialContent)
				_, _ = io.WriteString(w, "56789")
			})
			c := newClient(t, newFakeClock())
			_, err := c.Get(context.Background(), endpointOf(t, srv.URL), &transport.ByteRange{Start: 5, End: -1})
			var unsupported *transport.RangeUnsupportedError
			if !errors.As(err, &unsupported) {
				t.Fatalf("error %v", err)
			}
		})
	}
}

func TestUnknownTotalIsMinusOne(t *testing.T) {
	srv, _ := serve(t, partial("5", "9", "*", "", "56789"))
	c := newClient(t, newFakeClock())
	resp, err := c.Get(context.Background(), endpointOf(t, srv.URL), &transport.ByteRange{Start: 5, End: -1})
	if err != nil {
		t.Fatal(err)
	}
	readAll(t, resp)
	if resp.Total != -1 {
		t.Fatalf("total %d", resp.Total)
	}
}

func TestWeakETagIsNotAValidator(t *testing.T) {
	cases := map[string]struct {
		header []string
		want   string
	}{
		"strong":             {[]string{"ETag", `"abc"`, "Last-Modified", "Tue, 01 Dec 2026 10:00:00 GMT"}, `"abc"`},
		"weak, with date":    {[]string{"ETag", `W/"abc"`, "Last-Modified", "Tue, 01 Dec 2026 10:00:00 GMT"}, "Tue, 01 Dec 2026 10:00:00 GMT"},
		"weak, without date": {[]string{"ETag", `W/"abc"`}, ""},
		"none":               {nil, ""},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			srv, _ := serve(t, func(w http.ResponseWriter, _ *http.Request) {
				for i := 0; i+1 < len(tc.header); i += 2 {
					w.Header().Set(tc.header[i], tc.header[i+1])
				}
				_, _ = io.WriteString(w, "body")
			})
			c := newClient(t, newFakeClock())
			resp, err := c.Get(context.Background(), endpointOf(t, srv.URL), &transport.ByteRange{End: -1})
			if err != nil {
				t.Fatal(err)
			}
			readAll(t, resp)
			if resp.Validator != tc.want {
				t.Fatalf("validator %q, want %q", resp.Validator, tc.want)
			}
		})
	}
}

func TestDataBodyHasNoSizeLimitAndNoMediaTypeCheck(t *testing.T) {
	body := strings.Repeat("x", 100)
	srv, _ := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, body)
	})
	c := newClient(t, newFakeClock(), transport.WithMaxBodyBytes(10))
	resp, err := c.Get(context.Background(), endpointOf(t, srv.URL), &transport.ByteRange{End: -1})
	if err != nil {
		t.Fatal(err)
	}
	if got := readAll(t, resp); got != body {
		t.Fatalf("read %d bytes", len(got))
	}
}

func TestDataBodyIsNeverDecompressed(t *testing.T) {
	var packed bytes.Buffer
	zw := gzip.NewWriter(&packed)
	_, _ = zw.Write([]byte("@r1\nACGT\n+\nIIII\n"))
	_ = zw.Close()
	srv, _ := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Encoding", "gzip")
		_, _ = w.Write(packed.Bytes())
	})
	c := newClient(t, newFakeClock())
	resp, err := c.Get(context.Background(), endpointOf(t, srv.URL), &transport.ByteRange{End: -1})
	if err != nil {
		t.Fatal(err)
	}
	if got := readAll(t, resp); got != packed.String() {
		t.Fatalf("body was changed: %d bytes, want %d", len(got), packed.Len())
	}
}

func TestStalledDataBodyTimesOut(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	srv, _ := serve(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "10")
		_, _ = io.WriteString(w, "01234")
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
		case <-release:
		}
	})
	c := newClient(t, newFakeClock(), transport.WithAttemptTimeout(50*time.Millisecond))
	resp, err := c.Get(context.Background(), endpointOf(t, srv.URL), &transport.ByteRange{End: -1})
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	_, err = io.ReadAll(resp.Body)
	if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "no data for 50ms") {
		t.Fatalf("error %v", err)
	}
}

func TestSlowButSteadyDataBodyOutlivesTheAttemptTimeout(t *testing.T) {
	srv, _ := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		for i := 0; i < 30; i++ {
			_, _ = io.WriteString(w, "x")
			w.(http.Flusher).Flush()
			time.Sleep(10 * time.Millisecond)
		}
	})
	c := newClient(t, newFakeClock(), transport.WithAttemptTimeout(150*time.Millisecond))
	resp, err := c.Get(context.Background(), endpointOf(t, srv.URL), &transport.ByteRange{End: -1})
	if err != nil {
		t.Fatal(err)
	}
	if got := readAll(t, resp); len(got) != 30 {
		t.Fatalf("read %d bytes", len(got))
	}
}

func TestTheTimeOutsideAReadIsNotAStallOfTheServer(t *testing.T) {
	const size, limit = 64 << 10, 250 * time.Millisecond
	srv, _ := serve(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(make([]byte, size)) })
	c := newClient(t, newFakeClock(), transport.WithAttemptTimeout(limit))
	for name, before := range map[string]int64{"before the first read": 0, "between two reads": 1} {
		t.Run(name, func(t *testing.T) {
			resp, err := c.Get(context.Background(), endpointOf(t, srv.URL), &transport.ByteRange{End: -1})
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if _, err := io.CopyN(io.Discard, resp.Body, before); err != nil {
				t.Fatal(err)
			}
			time.Sleep(2 * limit)
			if rest, err := io.Copy(io.Discard, resp.Body); err != nil || before+rest != size {
				t.Fatalf("read %d of %d bytes: %v", before+rest, size, err)
			}
		})
	}
}

func TestDataHeadersThatNeverArriveTimeOut(t *testing.T) {
	srv, calls := serve(t, func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	var signals []transport.Signal
	var mu sync.Mutex
	c := newClient(t, newFakeClock(), transport.WithAttemptTimeout(50*time.Millisecond), transport.WithMaxAttempts(2),
		transport.WithObserver(func(s transport.Signal) { mu.Lock(); signals = append(signals, s); mu.Unlock() }))
	_, err := c.Get(context.Background(), endpointOf(t, srv.URL), &transport.ByteRange{End: -1})
	if !errors.Is(err, context.DeadlineExceeded) || calls.Load() != 2 {
		t.Fatalf("error %v after %d calls", err, calls.Load())
	}
	mu.Lock()
	defer mu.Unlock()
	if len(signals) != 2 || signals[0].Kind != transport.TimedOut {
		t.Fatalf("signals %+v", signals)
	}
}

func TestObserverSeesEachSignOfCongestion(t *testing.T) {
	var mu sync.Mutex
	var signals []transport.Signal
	observe := transport.WithObserver(func(s transport.Signal) { mu.Lock(); signals = append(signals, s); mu.Unlock() })
	srv, _ := serve(t, status(429, "Retry-After", "3"), status(503), status(500), whole("", "done"))
	c := newClient(t, newFakeClock(), observe, transport.WithMaxAttempts(5))
	resp, err := c.Get(context.Background(), endpointOf(t, srv.URL), &transport.ByteRange{End: -1})
	if err != nil {
		t.Fatal(err)
	}
	readAll(t, resp)

	closed := httptest.NewServer(http.NotFoundHandler())
	closedURL := closed.URL
	closed.Close()
	_, _ = newClient(t, newFakeClock(), observe, transport.WithMaxAttempts(1)).Get(context.Background(), endpointOf(t, closedURL), nil)

	mu.Lock()
	defer mu.Unlock()
	want := []transport.Signal{
		{Domain: "127.0.0.1", Kind: transport.Throttled, RetryAfter: 3 * time.Second},
		{Domain: "127.0.0.1", Kind: transport.Throttled},
		{Domain: "127.0.0.1", Kind: transport.Reset},
	}
	if len(signals) != len(want) {
		t.Fatalf("signals %+v", signals)
	}
	for i := range want {
		if signals[i] != want[i] {
			t.Errorf("signal %d: %+v, want %+v", i, signals[i], want[i])
		}
	}
}

func TestDomainNamesTheBucketOfAnEndpoint(t *testing.T) {
	c := newClient(t, newFakeClock())
	cases := map[string]string{
		"https://ftp.sra.ebi.ac.uk/vol1/x.fastq.gz": "ebi.ac.uk",
		"https://www.ebi.ac.uk/ena/portal/api":      "ebi.ac.uk",
		"https://Example.ORG/a":                     "example.org",
		"ftp://ftp.ensembl.org/pub":                 "",
	}
	for raw, want := range cases {
		if got := c.Domain(endpointOf(t, raw)); got != want {
			t.Errorf("%s: %q, want %q", raw, got, want)
		}
	}
}

func TestObserverIsRequired(t *testing.T) {
	if _, err := transport.New(testHosts, transport.WithObserver(nil)); err == nil {
		t.Fatal("a nil observer was accepted")
	}
}
