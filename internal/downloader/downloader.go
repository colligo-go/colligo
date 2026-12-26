// Package downloader fetches a file to a .part next to its final name, in the
// order spec/resume.tla checks (SPEC §5). It never imports store: the journal
// is an interface.
package downloader

import (
	"context"
	"fmt"
	"time"

	"github.com/colligo-go/colligo/internal/facts"
	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/internal/verifier"
	"github.com/colligo-go/colligo/logf"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
	"github.com/colligo-go/colligo/transport"
)

const (
	defaultMaxAttempts = 3
	defaultRetryBase   = time.Second
	defaultRetryCap    = 300 * time.Second
	copyBufferSize     = 1 << 20
)

// Request names one file to fetch. Name is the final path: the .part and the
// state file sit next to it. Format is empty when the source declares none.
type Request struct {
	URL      secret.Endpoint
	Name     secret.Name
	Format   string
	Expected verifier.Expected
	// Identify adds the identity facts of a reference to the read (facts.Options).
	Identify bool
}

// Result is where the file stands when Get returns. Facts and Assertions
// are those of the validation, when it ran in this call, and Stamp is the
// stat the open file had when those bytes were written or read.
type Result struct {
	Status     model.Status
	Facts      facts.Result
	Stamp      fsaccess.Stamp
	Assertions []model.Assertion
}

// Clock lets a test drive time: the retry delay and the time of each event.
type Clock interface {
	Now() time.Time
	Sleep(ctx context.Context, d time.Duration) error
}

type Logger interface {
	Debug(msg string, fields ...logf.Field)
	Warn(msg string, fields ...logf.Field)
}

type Option func(*Downloader) error

type Downloader struct {
	transport   transport.Transport
	fs          fsaccess.FS
	clock       Clock
	logger      Logger
	maxAttempts int
	connections int
	retryBase   time.Duration
	retryCap    time.Duration
	limiter     *AIMD
	space       *SpaceGuard
	progress    func(n int64)
	domainOf    func(secret.Endpoint) string
}

func New(t transport.Transport, opts ...Option) (*Downloader, error) {
	if t == nil {
		return nil, fmt.Errorf("downloader: transport is required")
	}
	d := &Downloader{
		transport:   t,
		fs:          fsaccess.OS{},
		clock:       systemClock{},
		logger:      (*logf.Logger)(nil),
		maxAttempts: defaultMaxAttempts,
		connections: 1,
		retryBase:   defaultRetryBase,
		retryCap:    defaultRetryCap,
		domainOf:    func(secret.Endpoint) string { return "" },
	}
	if c, ok := t.(interface{ Domain(secret.Endpoint) string }); ok {
		d.domainOf = c.Domain
	}
	for _, opt := range opts {
		if err := opt(d); err != nil {
			return nil, err
		}
	}
	return d, nil
}

func WithFS(fsys fsaccess.FS) Option {
	return func(d *Downloader) error {
		if fsys == nil {
			return fmt.Errorf("downloader: filesystem is required")
		}
		d.fs = fsys
		return nil
	}
}

// WithProgress calls written with the size of every write to a .part, on
// the goroutine that writes: it must be quick and safe for concurrent use.
// A group written again after a restart is counted again.
func WithProgress(written func(n int64)) Option {
	return func(d *Downloader) error {
		if written == nil {
			return fmt.Errorf("downloader: progress callback is required")
		}
		d.progress = written
		return nil
	}
}

func WithClock(clock Clock) Option {
	return func(d *Downloader) error {
		if clock == nil {
			return fmt.Errorf("downloader: clock is required")
		}
		d.clock = clock
		return nil
	}
}

func WithLogger(logger Logger) Option {
	return func(d *Downloader) error {
		if logger == nil {
			return fmt.Errorf("downloader: logger is required")
		}
		d.logger = logger
		return nil
	}
}

// WithMaxAttempts bounds the attempts in a row that verify no new group. An
// attempt that moved the safe offset starts the count again.
func WithMaxAttempts(n int) Option {
	return func(d *Downloader) error {
		if n < 0 {
			return fmt.Errorf("downloader: attempts cannot be negative")
		}
		d.maxAttempts = n
		return nil
	}
}

// WithConnections lets one file arrive over up to n connections, each taking
// 8 MiB groups the others have not taken. Above 1, a file of more than one
// group is read again at the end for its facts.
func WithConnections(n int) Option {
	return func(d *Downloader) error {
		if n < 1 {
			return fmt.Errorf("downloader: a file needs at least 1 connection")
		}
		d.connections = n
		return nil
	}
}

func WithRetryDelay(base, limit time.Duration) Option {
	return func(d *Downloader) error {
		if base <= 0 || limit < base {
			return fmt.Errorf("downloader: retry delay needs 0 < base <= cap")
		}
		d.retryBase, d.retryCap = base, limit
		return nil
	}
}

func (d *Downloader) retryDelay(attempt int) time.Duration {
	delay := d.retryBase
	for i := 0; i < attempt && delay < d.retryCap; i++ {
		delay *= 2
	}
	return min(delay, d.retryCap)
}

// Get runs the protocol for one file until it is done, invalid, superseded or
// abandoned, or until an error ends the session. A journal is never taken at
// its word: SPEC §5 says what each status it may hold leads to.
func (d *Downloader) Get(ctx context.Context, req Request, journal Journal) (Result, error) {
	st, err := journal.Load(ctx)
	if err != nil {
		return Result{}, err
	}
	s := &session{
		d:         d,
		req:       req,
		journal:   journal,
		state:     st,
		part:      req.Name.WithSuffix(".part"),
		validator: st.Validator,
		reviving:  st.Status() == model.StatusAbandoned,
	}
	switch st.Status() {
	case model.StatusDone:
		return s.recheck(ctx)
	case model.StatusInvalid:
		return s.reexamine(ctx)
	case model.StatusStale:
		return s.overStale(ctx)
	}
	return s.run(ctx)
}

type systemClock struct{}

func (systemClock) Now() time.Time { return time.Now() }

func (systemClock) Sleep(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
