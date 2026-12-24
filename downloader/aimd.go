package downloader

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/colligo-go/colligo/logf"
	"github.com/colligo-go/colligo/transport"
)

const (
	aimdWindow       = 5 * time.Second
	aimdGrowth       = 1.05
	aimdDrop         = 0.80
	defaultCeiling   = 2
	aimdStartingConn = 1
)

var defaultCeilings = map[string]int{
	"ebi.ac.uk":          4,
	"ftp.ensembl.org":    2,
	"ncbi.nlm.nih.gov":   3,
	"www.cbioportal.org": 2,
	"files.rcsb.org":     4,
	"dfam.org":           2,
}

// AIMD adapts the number of connections to each domain (SPEC §12): it
// starts at one, adds one when a 5 s window moved more than 5% more bytes
// than the one before, halves on a 429 or 503, a timeout, a reset or a drop
// of more than 20%, never goes above the domain's ceiling, and lets no
// connection start before a Retry-After has passed. It is safe for
// concurrent use; one AIMD is shared by every download of a run.
type AIMD struct {
	mu       sync.Mutex
	clock    Clock
	logger   Logger
	ceilings map[string]int
	fallback int
	domains  map[string]*domainState
}

type domainState struct {
	limit       int
	active      int
	windowStart time.Time
	windowBytes int64
	previous    float64
	retryUntil  time.Time
	changed     chan struct{}
}

type AIMDOption func(*AIMD) error

// WithCeiling sets the most connections a domain may have at once. It is
// the domain as transport.Client.Domain names it.
func WithCeiling(domain string, n int) AIMDOption {
	return func(a *AIMD) error {
		if domain == "" || n < 1 {
			return fmt.Errorf("downloader: a ceiling needs a domain and at least 1 connection")
		}
		a.ceilings[domain] = n
		return nil
	}
}

func WithDefaultCeiling(n int) AIMDOption {
	return func(a *AIMD) error {
		if n < 1 {
			return fmt.Errorf("downloader: the default ceiling must be at least 1 connection")
		}
		a.fallback = n
		return nil
	}
}

func WithAIMDClock(clock Clock) AIMDOption {
	return func(a *AIMD) error {
		if clock == nil {
			return fmt.Errorf("downloader: clock is required")
		}
		a.clock = clock
		return nil
	}
}

func WithAIMDLogger(logger Logger) AIMDOption {
	return func(a *AIMD) error {
		if logger == nil {
			return fmt.Errorf("downloader: logger is required")
		}
		a.logger = logger
		return nil
	}
}

func NewAIMD(opts ...AIMDOption) (*AIMD, error) {
	a := &AIMD{clock: systemClock{}, logger: (*logf.Logger)(nil), ceilings: map[string]int{}, fallback: defaultCeiling, domains: map[string]*domainState{}}
	for domain, n := range defaultCeilings {
		a.ceilings[domain] = n
	}
	for _, opt := range opts {
		if err := opt(a); err != nil {
			return nil, err
		}
	}
	return a, nil
}

// WithAIMD makes every request of the downloader take a connection of its
// domain from a.
func WithAIMD(a *AIMD) Option {
	return func(d *Downloader) error {
		if a == nil {
			return fmt.Errorf("downloader: AIMD is required")
		}
		d.limiter = a
		return nil
	}
}

func (a *AIMD) ceiling(domain string) int {
	if n, ok := a.ceilings[domain]; ok {
		return n
	}
	return a.fallback
}

func (a *AIMD) state(domain string, now time.Time) *domainState {
	st, ok := a.domains[domain]
	if !ok {
		st = &domainState{limit: aimdStartingConn, windowStart: now, changed: make(chan struct{})}
		a.domains[domain] = st
	}
	return st
}

func (a *AIMD) notify(st *domainState) {
	close(st.changed)
	st.changed = make(chan struct{})
}

func (a *AIMD) decide(domain string, st *domainState, limit int, reason string, throughput float64) {
	if limit == st.limit {
		return
	}
	a.logger.Debug("aimd decision",
		logf.Str("domain", domain),
		logf.Int("connections_before", int64(st.limit)),
		logf.Int("connections", int64(limit)),
		logf.Int("throughput_bytes_per_second", int64(throughput)),
		logf.Str("reason", reason))
	st.limit = limit
	a.notify(st)
}

func (a *AIMD) decrease(domain string, st *domainState, now time.Time, reason string, throughput float64) {
	before := st.limit
	a.decide(domain, st, max(st.limit/2, 1), reason, throughput)
	if st.limit < before {
		st.previous, st.windowBytes, st.windowStart = 0, 0, now
	}
}

func (a *AIMD) closeWindows(domain string, st *domainState, now time.Time) {
	for !now.Before(st.windowStart.Add(aimdWindow)) {
		if st.active == 0 && st.windowBytes == 0 {
			st.windowStart = now
			return
		}
		throughput := float64(st.windowBytes) / aimdWindow.Seconds()
		previous := st.previous
		st.previous, st.windowBytes = throughput, 0
		st.windowStart = st.windowStart.Add(aimdWindow)
		switch {
		case throughput > previous*aimdGrowth && throughput > 0:
			a.decide(domain, st, min(st.limit+1, a.ceiling(domain)), "throughput grew", throughput)
		case previous > 0 && throughput < previous*aimdDrop:
			a.decrease(domain, st, now, "throughput dropped", throughput)
		}
	}
}

// Lease is one connection of a domain, held for one request and its body.
type Lease struct {
	a        *AIMD
	domain   string
	released bool
}

// TryAcquire takes a connection when the domain has one free and no
// Retry-After pending. Otherwise it returns how long the Retry-After still
// asks for, zero when the wait is for a connection to be released.
func (a *AIMD) TryAcquire(domain string) (*Lease, time.Duration, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.clock.Now()
	st := a.state(domain, now)
	a.closeWindows(domain, st, now)
	if now.Before(st.retryUntil) {
		return nil, st.retryUntil.Sub(now), false
	}
	if st.active >= st.limit {
		return nil, 0, false
	}
	st.active++
	return &Lease{a: a, domain: domain}, 0, true
}

// Acquire waits for a connection of the domain. A Retry-After above
// transport.DefaultBackoffCap is not waited for: it is a
// transport.RetryAfterError, as it is for the request that received it.
func (a *AIMD) Acquire(ctx context.Context, domain string) (*Lease, error) {
	for {
		lease, wait, ok := a.TryAcquire(domain)
		if ok {
			return lease, nil
		}
		if wait > transport.DefaultBackoffCap {
			return nil, &transport.RetryAfterError{After: wait.Round(time.Second), Cap: transport.DefaultBackoffCap}
		}
		if wait > 0 {
			if err := a.clock.Sleep(ctx, wait); err != nil {
				return nil, err
			}
			continue
		}
		a.mu.Lock()
		changed := a.state(domain, a.clock.Now()).changed
		a.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-changed:
		}
	}
}

// Transferred counts bytes of the domain toward the current window.
func (l *Lease) Transferred(n int64) {
	l.a.mu.Lock()
	defer l.a.mu.Unlock()
	now := l.a.clock.Now()
	st := l.a.state(l.domain, now)
	l.a.closeWindows(l.domain, st, now)
	st.windowBytes += n
}

// Release gives the connection back. Congested reports that its request
// ended in a 429 or 503, a timeout or a reset.
func (l *Lease) Release(congested bool) {
	if l == nil {
		return
	}
	l.a.mu.Lock()
	defer l.a.mu.Unlock()
	if l.released {
		return
	}
	l.released = true
	st := l.a.state(l.domain, l.a.clock.Now())
	st.active--
	if congested {
		l.a.decrease(l.domain, st, l.a.clock.Now(), "connection reset or timed out", 0)
	}
	l.a.notify(st)
}

// Observe is the transport.WithObserver hook: every sign of congestion
// halves the domain's connections, and a Retry-After holds back new ones.
func (a *AIMD) Observe(s transport.Signal) {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.clock.Now()
	st := a.state(s.Domain, now)
	a.decrease(s.Domain, st, now, string(s.Kind), 0)
	if until := now.Add(s.RetryAfter); s.RetryAfter > 0 && until.After(st.retryUntil) {
		st.retryUntil = until
		a.logger.Warn("the server asked to wait before another request",
			logf.Str("domain", s.Domain),
			logf.Duration("retry_after", s.RetryAfter))
		a.notify(st)
	}
}

// Connections reports how many connections the domain may have now.
func (a *AIMD) Connections(domain string) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.state(domain, a.clock.Now()).limit
}
