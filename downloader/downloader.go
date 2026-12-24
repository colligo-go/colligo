// Package downloader fetches a file to a .part next to its final name and
// follows the resume contract of SPEC §5 in the order spec/resume.tla
// checks: every group is on disk before it is verified, a restart trusts
// the disk over the journal, and the final name appears only after every
// assertion passed. It never imports store: the journal is an interface.
package downloader

import (
	"context"
	"fmt"
	"time"

	"github.com/colligo-go/colligo/facts"
	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/logf"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
	"github.com/colligo-go/colligo/transport"
	"github.com/colligo-go/colligo/verifier"
)

const (
	defaultMaxAttempts = 3
	defaultRetryBase   = time.Second
	defaultRetryCap    = 300 * time.Second
	copyBufferSize     = 1 << 20
)

// Request names one file to fetch. Name is the final path; the .part and
// the state file sit next to it. Format is the declared format, empty when
// the source declares none. Expected holds what the source declares about
// the whole file.
type Request struct {
	URL      secret.Endpoint
	Name     secret.Name
	Format   string
	Expected verifier.Expected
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
		logger:      silentLogger{},
		maxAttempts: defaultMaxAttempts,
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

// WithMaxAttempts bounds the attempts in a row that verified no new group:
// failed → retrying while the journal counts fewer, failed → abandoned
// after. An attempt that moved the safe offset forward starts the count
// again, so a file whose every attempt makes progress is never abandoned.
func WithMaxAttempts(n int) Option {
	return func(d *Downloader) error {
		if n < 0 {
			return fmt.Errorf("downloader: attempts cannot be negative")
		}
		d.maxAttempts = n
		return nil
	}
}

// WithRetryDelay sets the first delay and the cap of the exponential wait
// between two attempts.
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

// Get runs the protocol for one file until it needs nothing more in this
// call: done, invalid, superseded or abandoned, each returned in Result, or
// an error that ends the session. The journal is the one of this file.
//
// A journal that was abandoned in an earlier call is resumed from its
// verified groups with a fresh budget (abandoned → retrying). A journal
// already done is never taken at its word: the file under the final name is
// read again and checked against its groups, the declared checksums and the
// assertions (RecheckError when it no longer matches), and a file that is
// gone is downloaded again under a new journal. A journal already invalid
// stays invalid, and the bytes it kept are read again so that Result carries
// the assertions that failed: a StateError when they now pass every check,
// a new download under a new journal when they are gone. A journal stale
// (verify found its bytes no longer match) is never repaired here: while
// the file is under its final name Get writes and deletes nothing and
// returns a StaleError; once it is removed, it is downloaded again under a
// new journal.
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

type silentLogger struct{}

func (silentLogger) Debug(string, ...logf.Field) {}
func (silentLogger) Warn(string, ...logf.Field)  {}
