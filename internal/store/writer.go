package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/colligo-go/colligo/internal/guard"
)

const (
	maxBatchEvents = 100
	maxBatchWait   = 50 * time.Millisecond
)

// ErrClosed is an event sent after the run ended.
var ErrClosed = errors.New("study database: the run has ended and accepts no more writes")

type urgency int

const (
	lazy urgency = iota
	durable
	fatal
)

type operation func(ctx context.Context, tx *sql.Tx, run int64) error

type event struct {
	op      operation
	urgency urgency
	ack     chan error
}

type writer struct {
	s        *Store
	run      int64
	conn     *sql.Conn
	events   chan event
	group    errgroup.Group
	inflight sync.WaitGroup
	mu       sync.Mutex
	closed   bool
	failed   error
	maxBatch int
	maxWait  time.Duration
	commits  func(events int, durable bool)
}

func newWriter(ctx context.Context, s *Store, run int64) (*writer, error) {
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return nil, &OpenError{Name: s.name, Reason: "cannot take the connection of the writer", Err: err}
	}
	w := &writer{s: s, run: run, conn: conn, events: make(chan event, maxBatchEvents), maxBatch: maxBatchEvents, maxWait: maxBatchWait, commits: func(int, bool) {}}
	w.group.Go(w.loop)
	return w, nil
}

func (w *writer) send(ctx context.Context, u urgency, op operation) error {
	w.mu.Lock()
	switch {
	case w.failed != nil:
		err := w.failed
		w.mu.Unlock()
		return err
	case w.closed:
		w.mu.Unlock()
		return ErrClosed
	}
	if err := ctx.Err(); err != nil {
		w.mu.Unlock()
		return err
	}
	w.inflight.Add(1)
	w.mu.Unlock()
	defer w.inflight.Done()
	ack := make(chan error, 1)
	w.events <- event{op: op, urgency: u, ack: ack}
	return <-ack
}

func (w *writer) loop() error {
	for first := range w.events {
		w.commit(w.collect(first))
	}
	return nil
}

func (w *writer) collect(first event) []event {
	batch := []event{first}
	if first.urgency != lazy {
		return batch
	}
	deadline := time.Now().Add(w.maxWait)
	for len(batch) < w.maxBatch && time.Now().Before(deadline) {
		select {
		case ev, ok := <-w.events:
			if !ok {
				return batch
			}
			batch = append(batch, ev)
			if ev.urgency != lazy {
				return batch
			}
		default:
			return batch
		}
	}
	return batch
}

func (w *writer) failure() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.failed
}

func (w *writer) commit(batch []event) {
	err := w.failure()
	if err == nil {
		if applyErr := w.apply(batch); applyErr != nil {
			err = &WriteError{Err: applyErr}
			w.mu.Lock()
			w.failed = err
			w.mu.Unlock()
		}
	}
	for _, ev := range batch {
		ev.ack <- err
	}
}

func (w *writer) apply(batch []event) (err error) {
	ctx := context.Background()
	tx, err := w.conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	for _, ev := range batch {
		if err := guarded(ctx, tx, w.run, ev.op); err != nil {
			return errors.Join(err, tx.Rollback())
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	wantsDurable := batch[len(batch)-1].urgency == durable
	w.commits(len(batch), wantsDurable)
	if wantsDurable {
		return w.s.makeDurable()
	}
	return nil
}

func guarded(ctx context.Context, tx *sql.Tx, run int64, op operation) (err error) {
	defer guard.Recover(&err)
	return op(ctx, tx, run)
}

func (w *writer) close() error {
	w.mu.Lock()
	already := w.closed
	w.closed = true
	w.mu.Unlock()
	if already {
		return ErrClosed
	}
	w.inflight.Wait()
	close(w.events)
	if err := w.group.Wait(); err != nil {
		return err
	}
	return w.failure()
}

func (s *Store) makeDurable() error {
	if s.mode == JournalWAL {
		if err := s.syncLog(); err != nil {
			return fmt.Errorf("cannot sync the write-ahead log of the database: %w", err)
		}
	}
	if err := s.fs.SyncDir(s.file.Raw); err != nil {
		return fmt.Errorf("cannot sync the directory of the database: %w", err)
	}
	return nil
}

func (s *Store) syncLog() error {
	log, err := s.fs.Open(s.file.WithSuffix("-wal").Raw)
	if err != nil {
		return err
	}
	return errors.Join(log.Sync(), log.Close())
}
