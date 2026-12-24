package downloader

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/colligo-go/colligo/logf"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
	"github.com/colligo-go/colligo/transport"
)

type recordingLogger struct {
	mu      sync.Mutex
	entries []string
}

func (l *recordingLogger) Debug(msg string, fields ...logf.Field) { l.add(msg, fields) }
func (l *recordingLogger) Warn(msg string, fields ...logf.Field)  { l.add(msg, fields) }

func (l *recordingLogger) add(msg string, fields []logf.Field) {
	l.mu.Lock()
	defer l.mu.Unlock()
	parts := []string{msg}
	for _, f := range fields {
		parts = append(parts, f.String())
	}
	l.entries = append(l.entries, strings.Join(parts, " "))
}

func (l *recordingLogger) text() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.entries, "\n")
}

type warningsOnly struct{ recordingLogger }

func (*warningsOnly) Debug(string, ...logf.Field) {}

func newTestAIMD(t *testing.T, clock *fakeClock, opts ...AIMDOption) *AIMD {
	t.Helper()
	a, err := NewAIMD(append([]AIMDOption{WithAIMDClock(clock)}, opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func acquireAll(a *AIMD, domain string) []*Lease {
	var out []*Lease
	for {
		l, _, ok := a.TryAcquire(domain)
		if !ok {
			return out
		}
		out = append(out, l)
	}
}

func TestAIMDStartsWithOneConnection(t *testing.T) {
	a := newTestAIMD(t, newFakeClock())
	if got := len(acquireAll(a, "ebi.ac.uk")); got != 1 {
		t.Fatalf("%d connections at the start", got)
	}
	if _, wait, ok := a.TryAcquire("ebi.ac.uk"); ok || wait != 0 {
		t.Fatalf("second connection %v, wait %s", ok, wait)
	}
}

func growOnce(clock *fakeClock, l *Lease, bytes int64) {
	l.Transferred(bytes)
	clock.advance(aimdWindow)
	l.Transferred(0)
}

func TestAIMDGrowsByOneAndNeverPassesTheCeiling(t *testing.T) {
	clock := newFakeClock()
	logger := &recordingLogger{}
	a := newTestAIMD(t, clock, WithAIMDLogger(logger))
	l, _, _ := a.TryAcquire("ebi.ac.uk")
	want := []int{2, 3, 4, 4, 4}
	for i, w := range want {
		growOnce(clock, l, int64(i+1)*10<<20)
		if got := a.Connections("ebi.ac.uk"); got != w {
			t.Fatalf("window %d: %d connections, want %d", i+1, got, w)
		}
	}
	if got := len(acquireAll(a, "ebi.ac.uk")) + 1; got != 4 {
		t.Fatalf("%d connections held, ceiling 4", got)
	}
	log := logger.text()
	for _, want := range []string{"aimd decision domain=ebi.ac.uk connections_before=1 connections=2", "throughput_bytes_per_second=2097152", "reason=throughput grew"} {
		if !strings.Contains(log, want) {
			t.Errorf("log lacks %q:\n%s", want, log)
		}
	}
}

func TestAIMDHoldsWhenThroughputIsFlat(t *testing.T) {
	clock := newFakeClock()
	a := newTestAIMD(t, clock)
	l, _, _ := a.TryAcquire("x.org")
	growOnce(clock, l, 10<<20)
	growOnce(clock, l, 10<<20)
	if got := a.Connections("x.org"); got != 2 {
		t.Fatalf("%d connections", got)
	}
}

func TestAIMDHalvesOnADropAboveTwentyPercent(t *testing.T) {
	clock := newFakeClock()
	a := newTestAIMD(t, clock, WithCeiling("x.org", 8))
	l, _, _ := a.TryAcquire("x.org")
	for i := 1; i <= 4; i++ {
		growOnce(clock, l, int64(i)*10<<20)
	}
	if got := a.Connections("x.org"); got != 5 {
		t.Fatalf("%d connections before the drop", got)
	}
	growOnce(clock, l, 30<<20)
	if got := a.Connections("x.org"); got != 2 {
		t.Fatalf("%d connections after a drop of 25%%", got)
	}
}

func TestAIMDHalvesOnEverySignOfCongestionDownToOne(t *testing.T) {
	clock := newFakeClock()
	a := newTestAIMD(t, clock, WithCeiling("x.org", 8))
	l, _, _ := a.TryAcquire("x.org")
	for i := 1; i <= 7; i++ {
		growOnce(clock, l, int64(i)*10<<20)
	}
	l.Release(false)
	want := []int{4, 2, 1, 1}
	for i, kind := range []transport.SignalKind{transport.Throttled, transport.TimedOut, transport.Reset, transport.Throttled} {
		a.Observe(transport.Signal{Domain: "x.org", Kind: kind})
		if got := a.Connections("x.org"); got != want[i] {
			t.Fatalf("after %s: %d connections, want %d", kind, got, want[i])
		}
	}
}

func TestAIMDHalvesWhenABodyIsCut(t *testing.T) {
	clock := newFakeClock()
	a := newTestAIMD(t, clock)
	l, _, _ := a.TryAcquire("x.org")
	growOnce(clock, l, 10<<20)
	l.Release(true)
	l.Release(true)
	if got := a.Connections("x.org"); got != 1 {
		t.Fatalf("%d connections", got)
	}
	if got := len(acquireAll(a, "x.org")); got != 1 {
		t.Fatalf("a released lease was counted twice: %d free", got)
	}
}

func TestAIMDRetryAfterHoldsBackEveryNewConnection(t *testing.T) {
	clock := newFakeClock()
	a := newTestAIMD(t, clock)
	a.Observe(transport.Signal{Domain: "x.org", Kind: transport.Throttled, RetryAfter: 3 * time.Second})
	if _, wait, ok := a.TryAcquire("x.org"); ok || wait != 3*time.Second {
		t.Fatalf("acquired %v, wait %s", ok, wait)
	}
	a.Observe(transport.Signal{Domain: "x.org", Kind: transport.Throttled, RetryAfter: time.Second})
	if _, wait, _ := a.TryAcquire("x.org"); wait != 3*time.Second {
		t.Fatalf("a shorter Retry-After shortened the wait to %s", wait)
	}
	lease, err := a.Acquire(context.Background(), "x.org")
	if err != nil || lease == nil {
		t.Fatalf("acquire %v", err)
	}
	if clock.sleeps[len(clock.sleeps)-1] != 3*time.Second {
		t.Fatalf("slept %v", clock.sleeps)
	}
}

func TestAIMDDoesNotWaitForARetryAfterAboveTheCap(t *testing.T) {
	clock := newFakeClock()
	log := &warningsOnly{}
	a := newTestAIMD(t, clock, WithAIMDLogger(log))
	a.Observe(transport.Signal{Domain: "x.org", Kind: transport.Throttled, RetryAfter: transport.DefaultBackoffCap + time.Hour})
	_, err := a.Acquire(context.Background(), "x.org")
	var later *transport.RetryAfterError
	if !errors.As(err, &later) || later.After != transport.DefaultBackoffCap+time.Hour || later.Cap != transport.DefaultBackoffCap || len(clock.sleeps) != 0 {
		t.Fatalf("error %v after sleeping %v", err, clock.sleeps)
	}
	if want := "the server asked to wait before another request domain=x.org retry_after=1h5m0s"; !strings.Contains(log.text(), want) {
		t.Errorf("no %q in\n%s", want, log.text())
	}
	clock.advance(time.Hour)
	lease, err := a.Acquire(context.Background(), "x.org")
	if err != nil || lease == nil || len(clock.sleeps) != 1 || clock.sleeps[0] != transport.DefaultBackoffCap {
		t.Fatalf("with the cap itself left to wait: %v after sleeping %v", err, clock.sleeps)
	}
}

func TestALongRetryAfterEndsEveryFileOfItsDomainWithAMessage(t *testing.T) {
	for _, connections := range []int{1, several} {
		r := newRig(t, smallContent())
		r.origin.status[1] = http.StatusTooManyRequests
		r.origin.retryAfter = "86400"
		a := newTestAIMD(t, r.clock)
		d, err := New(r.client(transport.WithObserver(a.Observe)), WithFS(r.mem), WithClock(r.clock), WithAIMD(a), WithConnections(connections))
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"first", "second"} {
			req := r.req
			req.Name = secret.NewName("/study/" + name + ".fastq")
			res, err := d.Get(context.Background(), req, NewStateFile(r.mem, StateFileFor(req.Name)))
			var later *transport.RetryAfterError
			if res.Status != model.StatusFailed || !errors.As(err, &later) || !strings.Contains(err.Error(), "/reads.fastq: server asked to wait 24h0m0s") {
				t.Errorf("%s file: status %s, error %v", name, res.Status, err)
			}
		}
		if n := r.origin.requestCount(); n != 1 || len(r.clock.sleeps) != 0 {
			t.Errorf("%d requests and sleeps %v: the server asked for a day without requests", n, r.clock.sleeps)
		}
	}
}

func TestAIMDIdleWindowsDecideNothing(t *testing.T) {
	clock := newFakeClock()
	a := newTestAIMD(t, clock)
	l, _, _ := a.TryAcquire("x.org")
	growOnce(clock, l, 10<<20)
	l.Release(false)
	clock.advance(10 * aimdWindow)
	if got := len(acquireAll(a, "x.org")); got != 2 {
		t.Fatalf("%d connections after an idle period", got)
	}
}

func TestAIMDAcquireWaitsForAReleaseAndHonoursCancellation(t *testing.T) {
	a := newTestAIMD(t, newFakeClock())
	held, _, _ := a.TryAcquire("x.org")
	got := make(chan *Lease)
	var g errgroup.Group
	g.SetLimit(2)
	g.Go(func() error {
		l, err := a.Acquire(context.Background(), "x.org")
		got <- l
		return err
	})
	held.Release(false)
	if l := <-got; l == nil {
		t.Fatal("no lease after the release")
	}
	ctx, cancel := context.WithCancel(context.Background())
	g.Go(func() error {
		_, err := a.Acquire(ctx, "x.org")
		if !errors.Is(err, context.Canceled) {
			return errors.New("acquire did not stop on cancellation")
		}
		return nil
	})
	cancel()
	if err := g.Wait(); err != nil {
		t.Fatal(err)
	}
	cancelled, stop := context.WithCancel(context.Background())
	stop()
	a.Observe(transport.Signal{Domain: "y.org", Kind: transport.Throttled, RetryAfter: time.Minute})
	if _, err := a.Acquire(cancelled, "y.org"); !errors.Is(err, context.Canceled) {
		t.Fatalf("error %v", err)
	}
}

func TestAIMDConvergesUnderALimitedServerWithoutPassingTheCeiling(t *testing.T) {
	const (
		domain        = "example.org"
		ceiling       = 6
		capacity      = 4
		perConnection = 1 << 20
		jobSize       = 6 << 20
		jobs          = 120
		workers       = 10
		tick          = 100 * time.Millisecond
	)
	clock := newFakeClock()
	a := newTestAIMD(t, clock, WithCeiling(domain, ceiling))
	type slot struct {
		lease    *Lease
		progress int64
	}
	pool := make([]*slot, workers)
	queued, done, throttled, maxActive := jobs, 0, 0, 0
	var limits []int
	for step := 0; done < jobs; step++ {
		if step > 100000 {
			t.Fatalf("no convergence: %d of %d jobs done", done, jobs)
		}
		clock.advance(tick)
		for i := range pool {
			if pool[i] == nil && queued > 0 {
				if l, _, ok := a.TryAcquire(domain); ok {
					pool[i] = &slot{lease: l}
					queued--
				}
			}
		}
		active := 0
		for i := range pool {
			if pool[i] == nil {
				continue
			}
			active++
			if active > capacity {
				a.Observe(transport.Signal{Domain: domain, Kind: transport.Throttled, RetryAfter: time.Second})
				pool[i].lease.Release(false)
				pool[i] = nil
				queued++
				throttled++
				continue
			}
			n := int64(perConnection * tick / time.Second)
			pool[i].lease.Transferred(n)
			pool[i].progress += n
			if pool[i].progress >= jobSize {
				pool[i].lease.Release(false)
				pool[i] = nil
				done++
			}
		}
		maxActive = max(maxActive, min(active, capacity+workers))
		limits = append(limits, a.Connections(domain))
	}
	peak, sum := 0, 0
	for _, l := range limits {
		peak = max(peak, l)
		sum += l
	}
	mean := float64(sum) / float64(len(limits))
	t.Logf("%d steps, %d throttled answers, peak %d connections, mean %.2f", len(limits), throttled, peak, mean)
	if peak > ceiling || maxActive > ceiling {
		t.Fatalf("peak %d connections, %d active, above the ceiling %d", peak, maxActive, ceiling)
	}
	if peak < capacity {
		t.Fatalf("never grew to the capacity %d: peak %d", capacity, peak)
	}
	if mean < capacity/2 {
		t.Fatalf("mean %.2f connections, far below the capacity %d", mean, capacity)
	}
	if throttled == 0 {
		t.Fatal("the simulated server never pushed back")
	}
}

func TestDownloadsShareTheDomainLimitAndSurviveThrottling(t *testing.T) {
	r := newRig(t, smallContent())
	var inFlight, peak atomic.Int32
	var throttled atomic.Int32
	const capacity = 1
	base := r.server.Config.Handler
	r.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.clock.advance(aimdWindow)
		now := inFlight.Add(1)
		defer inFlight.Add(-1)
		for {
			old := peak.Load()
			if now <= old || peak.CompareAndSwap(old, now) {
				break
			}
		}
		if now > capacity {
			throttled.Add(1)
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		time.Sleep(20 * time.Millisecond)
		base.ServeHTTP(w, req)
	})
	a := newTestAIMD(t, r.clock, WithDefaultCeiling(3))
	client := r.client(transport.WithObserver(a.Observe), transport.WithMaxAttempts(3))
	d, err := New(client, WithFS(r.mem), WithClock(r.clock), WithAIMD(a), WithMaxAttempts(20), WithRetryDelay(time.Second, time.Second))
	if err != nil {
		t.Fatal(err)
	}
	var g errgroup.Group
	g.SetLimit(8)
	for i := 0; i < 16; i++ {
		req := r.req
		req.Name = secret.NewName("/study/file" + string(rune('a'+i)) + ".fastq")
		g.Go(func() error {
			res, err := d.Get(context.Background(), req, NewStateFile(r.mem, StateFileFor(req.Name)))
			if err != nil {
				return err
			}
			if res.Status != model.StatusDone {
				return errors.New("ended in " + string(res.Status))
			}
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		t.Fatal(err)
	}
	if p := peak.Load(); p > 3 {
		t.Fatalf("%d requests in flight, ceiling 3", p)
	}
	t.Logf("peak %d in flight, %d throttled", peak.Load(), throttled.Load())
	if throttled.Load() == 0 {
		t.Fatal("the server never pushed back, so throttling was not exercised")
	}
}

func TestAIMDRejectsInvalidOptions(t *testing.T) {
	for name, opt := range map[string]AIMDOption{
		"ceiling":         WithCeiling("", 1),
		"ceiling zero":    WithCeiling("x.org", 0),
		"default ceiling": WithDefaultCeiling(0),
		"clock":           WithAIMDClock(nil),
		"logger":          WithAIMDLogger(nil),
	} {
		if _, err := NewAIMD(opt); err == nil {
			t.Errorf("%s: invalid option accepted", name)
		}
	}
	c, _ := transport.New([]string{"ebi.ac.uk"})
	if _, err := New(c, WithAIMD(nil)); err == nil {
		t.Error("nil AIMD accepted")
	}
}
