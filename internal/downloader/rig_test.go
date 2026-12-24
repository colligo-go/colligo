package downloader

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"fmt"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/colligo-go/colligo/internal/facts"
	"github.com/colligo-go/colligo/internal/fsfake"
	"github.com/colligo-go/colligo/internal/verifier"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
	"github.com/colligo-go/colligo/transport"
)

var (
	largeOnce  sync.Once
	largeFastq []byte
)

func fastqOf(records int, seed int64) []byte {
	rng := rand.New(rand.NewSource(seed))
	var buf bytes.Buffer
	buf.Grow(records * 330)
	bases := []byte("ACGT")
	seq := make([]byte, 150)
	qual := bytes.Repeat([]byte("I"), 150)
	for i := 0; i < records; i++ {
		rng.Read(seq)
		for j, b := range seq {
			seq[j] = bases[b&3]
		}
		buf.WriteString("@read")
		buf.WriteString(strconv.Itoa(i))
		buf.WriteByte('\n')
		buf.Write(seq)
		buf.WriteString("\n+\n")
		buf.Write(qual)
		buf.WriteByte('\n')
	}
	return buf.Bytes()
}

func largeContent() []byte {
	largeOnce.Do(func() {
		largeFastq = fastqOf(12*facts.GroupSize/5/330, 11)
	})
	return largeFastq
}

func smallContent() []byte { return fastqOf(300, 5) }

func md5Hex(b []byte) string {
	sum := md5.Sum(b)
	return hex.EncodeToString(sum[:])
}

type origin struct {
	mu          sync.Mutex
	content     []byte
	etag        string
	noLength    bool
	requests    int
	ranges      []string
	ifRanges    []string
	served      int64
	cutAt       map[int]int64
	cutFrom     func(start int64) (after int64, cut bool)
	status      map[int]int
	retryAfter  string
	ignoreRange bool
	beforeServe func(n int)
}

func newOrigin(content []byte) *origin {
	return &origin{content: content, etag: `"v1"`, cutAt: map[int]int64{}, status: map[int]int{}}
}

func (o *origin) replace(content []byte, etag string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.content, o.etag = content, etag
}

func (o *origin) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	o.mu.Lock()
	o.requests++
	n := o.requests
	o.ranges = append(o.ranges, r.Header.Get("Range"))
	o.ifRanges = append(o.ifRanges, r.Header.Get("If-Range"))
	before := o.beforeServe
	o.mu.Unlock()
	if before != nil {
		before(n)
	}
	o.mu.Lock()
	content, etag := o.content, o.etag
	code := o.status[n]
	cut, hasCut := o.cutAt[n]
	ignore, retryAfter, noLength, cutFrom := o.ignoreRange, o.retryAfter, o.noLength, o.cutFrom
	o.mu.Unlock()
	if code != 0 {
		if retryAfter != "" {
			w.Header().Set("Retry-After", retryAfter)
		}
		w.WriteHeader(code)
		return
	}
	if etag != "" {
		w.Header().Set("ETag", etag)
	}
	start, end := int64(0), int64(len(content))
	if spec, ok := strings.CutPrefix(r.Header.Get("Range"), "bytes="); ok && !ignore {
		first, last, _ := strings.Cut(spec, "-")
		start, _ = strconv.ParseInt(first, 10, 64)
		if n, err := strconv.ParseInt(last, 10, 64); err == nil {
			end = min(end, n+1)
		}
	}
	if ifRange := r.Header.Get("If-Range"); ifRange != "" && ifRange != etag {
		start, end = 0, int64(len(content))
		ignore = true
	}
	if !hasCut && cutFrom != nil {
		cut, hasCut = cutFrom(start)
	}
	body := content[start:end]
	total := strconv.Itoa(len(content))
	if noLength {
		total = "*"
	} else {
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	}
	if len(content) > 0 && (start > 0 || (!ignore && r.Header.Get("Range") != "")) {
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%s", start, end-1, total))
		w.WriteHeader(http.StatusPartialContent)
	}
	if noLength {
		w.(http.Flusher).Flush()
	}
	if hasCut {
		body = body[:min(int64(len(body)), cut)]
	}
	written, _ := w.Write(body)
	o.mu.Lock()
	o.served += int64(written)
	o.mu.Unlock()
	if hasCut {
		w.(http.Flusher).Flush()
		panic(http.ErrAbortHandler)
	}
}

func cutOnce(from, after int64) func(int64) (int64, bool) {
	var done atomic.Bool
	return func(start int64) (int64, bool) {
		return after, start == from && done.CompareAndSwap(false, true)
	}
}

func (o *origin) stopCutting() {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.cutFrom = nil
}

func (o *origin) requestCount() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.requests
}

func (o *origin) seenRanges() []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]string(nil), o.ranges...)
}

func (o *origin) seenIfRanges() []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]string(nil), o.ifRanges...)
}

func (o *origin) bytesServed() int64 {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.served
}

type fakeClock struct {
	mu     sync.Mutex
	now    time.Time
	sleeps []time.Duration
}

func newFakeClock() *fakeClock { return &fakeClock{now: time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)} }

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Sleep(ctx context.Context, d time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sleeps = append(c.sleeps, d)
	c.now = c.now.Add(d)
	return nil
}

func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

type rig struct {
	t      *testing.T
	origin *origin
	server *httptest.Server
	mem    *fsfake.Mem
	clock  *fakeClock
	rule   func(fsfake.Op) error
	faulty *fsfake.Faulty
	req    Request
	opts   []Option
	ledger secret.Name
}

func newRig(t *testing.T, content []byte) *rig {
	t.Helper()
	o := newOrigin(content)
	srv := httptest.NewServer(o)
	t.Cleanup(srv.Close)
	url, err := secret.NewEndpoint(srv.URL + "/reads.fastq?token=SENTINEL-QUERY")
	if err != nil {
		t.Fatal(err)
	}
	r := &rig{
		t:      t,
		origin: o,
		server: srv,
		mem:    fsfake.NewMem(),
		clock:  newFakeClock(),
		req:    Request{URL: url, Name: secret.NewName("/study/reads.fastq"), Format: "fastq", Expected: verifier.Expected{MD5: md5Hex(content)}},
	}
	return r
}

func (r *rig) client(opts ...transport.Option) *transport.Client {
	r.t.Helper()
	base := []transport.Option{
		transport.WithClock(r.clock),
		transport.WithJitter(func(time.Duration) time.Duration { return 0 }),
		transport.WithDefaultRate(1000),
		transport.WithMaxAttempts(1),
		transport.WithAttemptTimeout(10 * time.Second),
	}
	c, err := transport.New([]string{"127.0.0.1"}, append(base, opts...)...)
	if err != nil {
		r.t.Fatal(err)
	}
	return c
}

func (r *rig) downloader(extra ...Option) *Downloader {
	r.t.Helper()
	rule := r.rule
	r.faulty = fsfake.NewFaulty(r.mem, func(op fsfake.Op) error {
		if rule == nil {
			return nil
		}
		return rule(op)
	})
	opts := append([]Option{WithFS(r.faulty), WithClock(r.clock), WithRetryDelay(time.Second, 4*time.Second)}, r.opts...)
	d, err := New(r.client(), append(opts, extra...)...)
	if err != nil {
		r.t.Fatal(err)
	}
	return d
}

func (r *rig) journalName() secret.Name {
	if r.ledger != (secret.Name{}) {
		return r.ledger
	}
	return StateFileFor(r.req.Name)
}

func (r *rig) journal() *StateFile {
	return NewStateFile(r.mem, r.journalName())
}

func (r *rig) get(extra ...Option) (Result, error) {
	r.t.Helper()
	return r.downloader(extra...).Get(context.Background(), r.req, NewStateFile(r.faulty, r.journalName()))
}

func (r *rig) durableState() State {
	r.t.Helper()
	st, err := r.journal().Load(context.Background())
	if err != nil {
		r.t.Fatal(err)
	}
	return st
}

func (r *rig) final() ([]byte, bool) { return r.mem.View(r.req.Name.Raw) }

func (r *rig) part() ([]byte, bool) { return r.mem.View(r.req.Name.WithSuffix(".part").Raw) }

func (r *rig) expectDone(res Result, err error) {
	r.t.Helper()
	if err != nil {
		r.t.Fatalf("download: %v", err)
	}
	if res.Status != model.StatusDone {
		r.t.Fatalf("status %s", res.Status)
	}
	got, ok := r.final()
	if !ok || !bytes.Equal(got, r.origin.content) {
		r.t.Fatalf("final file differs from the source (%d bytes, present %v)", len(got), ok)
	}
	if _, ok := r.part(); ok {
		r.t.Fatal("the .part remains after done")
	}
	if st := r.durableState(); st.Status() != model.StatusDone {
		r.t.Fatalf("journal says %s", st.Status())
	}
}

func groupsVerified(st State) int {
	n := 0
	for g := range st.Groups {
		if st.verified(g) {
			n++
		}
	}
	return n
}

func onPart(op fsfake.Op) bool { return strings.HasSuffix(op.Base, ".part") }
