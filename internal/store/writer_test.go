package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/secret"
)

const noteTable = `CREATE TABLE IF NOT EXISTS writer_notes (run INTEGER NOT NULL, note INTEGER NOT NULL) STRICT`

func startRun(t *testing.T, opts ...Option) (*Store, *Run) {
	t.Helper()
	s, err := openLocal(t, freshName(t), opts...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	if _, err := s.db.Exec(noteTable); err != nil {
		t.Fatal(err)
	}
	run, err := s.BeginRun(context.Background(), RunMeta{Step: "fetch", ArgvShape: "fetch"})
	if err != nil {
		t.Fatal(err)
	}
	return s, run
}

func note(n int) operation {
	return func(ctx context.Context, tx *sql.Tx, run int64) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO writer_notes (run, note) VALUES (?, ?)`, run, n)
		return err
	}
}

func notes(t *testing.T, db *sql.DB) int {
	t.Helper()
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM writer_notes`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

type commitLog struct {
	mu      sync.Mutex
	sizes   []int
	durable []bool
}

func (c *commitLog) record(n int, d bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sizes = append(c.sizes, n)
	c.durable = append(c.durable, d)
}

func TestWriterBatchesAtMostAHundredEvents(t *testing.T) {
	s, run := startRun(t)
	var log commitLog
	run.w.commits = log.record
	var g errgroup.Group
	for i := range 250 {
		g.Go(func() error { return run.write(context.Background(), lazy, note(i)) })
	}
	if err := g.Wait(); err != nil {
		t.Fatal(err)
	}
	if err := run.End(0); err != nil {
		t.Fatal(err)
	}
	if n := notes(t, s.db); n != 250 {
		t.Fatalf("%d events committed, want 250", n)
	}
	total := 0
	for _, size := range log.sizes {
		if size > maxBatchEvents {
			t.Fatalf("a batch of %d events", size)
		}
		total += size
	}
	if total != 250 || len(log.sizes) >= 250 {
		t.Fatalf("%d commits for %d events: nothing was batched", len(log.sizes), total)
	}
}

func TestABatchClosesAfterFiftyMilliseconds(t *testing.T) {
	_, run := startRun(t)
	run.w.maxWait = 0
	var log commitLog
	run.w.commits = log.record
	var g errgroup.Group
	for i := range 20 {
		g.Go(func() error { return run.write(context.Background(), lazy, note(i)) })
	}
	if err := g.Wait(); err != nil {
		t.Fatal(err)
	}
	for _, size := range log.sizes {
		if size != 1 {
			t.Fatalf("batch of %d events with no time to wait", size)
		}
	}
}

func holdTheWriter(t *testing.T, run *Run) (release func(), done <-chan error) {
	t.Helper()
	hold := make(chan struct{})
	held := make(chan struct{})
	result := make(chan error, 1)
	go func() {
		result <- run.write(context.Background(), lazy, func(context.Context, *sql.Tx, int64) error {
			close(held)
			<-hold
			return nil
		})
	}()
	<-held
	return func() { close(hold) }, result
}

func waitQueued(t *testing.T, run *Run, n int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for len(run.w.events) < n {
		if time.Now().After(deadline) {
			t.Fatalf("%d events queued, want %d", len(run.w.events), n)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestDurableAndFatalEventsCloseTheirBatch(t *testing.T) {
	for _, u := range []urgency{durable, fatal} {
		t.Run(fmt.Sprint(u), func(t *testing.T) {
			_, run := startRun(t)
			run.w.maxWait = time.Hour
			var log commitLog
			run.w.commits = log.record
			release, first := holdTheWriter(t, run)
			var g errgroup.Group
			g.Go(func() error { return run.write(context.Background(), lazy, note(1)) })
			waitQueued(t, run, 1)
			g.Go(func() error { return run.write(context.Background(), u, note(2)) })
			waitQueued(t, run, 2)
			g.Go(func() error { return run.write(context.Background(), lazy, note(3)) })
			waitQueued(t, run, 3)
			release()
			if err := errors.Join(<-first, g.Wait()); err != nil {
				t.Fatal(err)
			}
			if fmt.Sprint(log.sizes) != "[1 2 1]" || log.durable[1] != (u == durable) {
				t.Fatalf("batches %v durable %v", log.sizes, log.durable)
			}
		})
	}
}

func TestEveryEventCarriesTheRunID(t *testing.T) {
	s, run := startRun(t)
	if err := run.write(context.Background(), lazy, note(7)); err != nil {
		t.Fatal(err)
	}
	var got int64
	if err := s.db.QueryRow(`SELECT run FROM writer_notes`).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if got != run.ID() {
		t.Fatalf("event carried run %d, want %d", got, run.ID())
	}
}

func TestAWriteErrorReachesTheSenderAndStopsTheRun(t *testing.T) {
	s, run := startRun(t)
	broken := errors.New("disk I/O error")
	err := run.write(context.Background(), lazy, func(context.Context, *sql.Tx, int64) error { return broken })
	var write *WriteError
	if !errors.As(err, &write) || !errors.Is(err, broken) {
		t.Fatalf("the sender got %v", err)
	}
	if err := run.write(context.Background(), lazy, note(1)); !errors.Is(err, broken) {
		t.Fatalf("a write after the failure got %v, want the same failure", err)
	}
	if err := run.End(2); !errors.Is(err, broken) {
		t.Fatalf("End returned %v, want the failure", err)
	}
	if n := notes(t, s.db); n != 0 {
		t.Fatalf("%d events committed after the failure", n)
	}
	var code int
	if err := s.db.QueryRow(`SELECT exit_code FROM tool_runs WHERE id = ?`, run.ID()).Scan(&code); err != nil || code != 2 {
		t.Fatalf("exit code %d (%v): the end of a failed run must still be written", code, err)
	}
}

func TestEndDrainsEveryAcceptedEventBeforeWritingTheEnd(t *testing.T) {
	s, run := startRun(t)
	var accepted, refused atomic.Int64
	var g errgroup.Group
	g.SetLimit(16)
	stop := make(chan struct{})
	for i := range 400 {
		g.Go(func() error {
			if i == 200 {
				close(stop)
			}
			err := run.write(context.Background(), lazy, note(i))
			switch {
			case err == nil:
				accepted.Add(1)
			case errors.Is(err, ErrClosed):
				refused.Add(1)
			default:
				return err
			}
			return nil
		})
	}
	<-stop
	if err := run.End(4); err != nil {
		t.Fatal(err)
	}
	if err := g.Wait(); err != nil {
		t.Fatal(err)
	}
	if got := int64(notes(t, s.db)); got != accepted.Load() || accepted.Load()+refused.Load() != 400 {
		t.Fatalf("%d committed, %d accepted, %d refused", got, accepted.Load(), refused.Load())
	}
	if err := run.write(context.Background(), lazy, note(0)); !errors.Is(err, ErrClosed) {
		t.Fatalf("a write after End got %v", err)
	}
	if err := run.End(0); !errors.Is(err, ErrClosed) {
		t.Fatalf("a second End got %v", err)
	}
}

func copyStudy(t *testing.T, s *Store) secret.Name {
	t.Helper()
	path := filepath.Join(t.TempDir(), "after-power-loss.db")
	for _, suffix := range []string{"", "-wal"} {
		data, err := os.ReadFile(rawPath(s.name) + suffix)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path+suffix, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return secret.NewName(path)
}

func notesIn(t *testing.T, name secret.Name) int {
	t.Helper()
	db := sql.OpenDB(newConnector("file:" + rawPath(name)))
	defer db.Close()
	return notes(t, db)
}

func TestADurableCommitSurvivesAPowerLossAndALazyOneMayNot(t *testing.T) {
	for mode, kind := range map[JournalMode]fsaccess.OpKind{JournalWAL: fsaccess.OpSync, JournalDelete: fsaccess.OpSyncDir} {
		t.Run(string(mode), func(t *testing.T) {
			s, run := startRun(t, WithJournalMode(mode))
			var synced []fsaccess.Op
			var survivor secret.Name
			s.beforeEachOperation(func(op fsaccess.Op) error {
				synced = append(synced, op)
				if op.Kind == kind {
					survivor = copyStudy(t, s)
				}
				return nil
			})
			for n := 1; n <= 3; n += 2 {
				synced = nil
				if err := run.write(context.Background(), durable, note(n)); err != nil {
					t.Fatal(err)
				}
				if len(synced) == 0 || synced[len(synced)-1].Kind != fsaccess.OpSyncDir || (mode == JournalWAL && (synced[0].Kind != fsaccess.OpSync || synced[0].Base != filepath.Base(rawPath(s.name))+"-wal")) {
					t.Fatalf("a durable commit made %+v durable", synced)
				}
				if got := notesIn(t, survivor); got != n {
					t.Fatalf("%d notes survive a power loss after a durable commit, want %d", got, n)
				}
				synced = nil
				if err := run.write(context.Background(), lazy, note(n+1)); err != nil {
					t.Fatal(err)
				}
				if len(synced) != 0 {
					t.Fatalf("a lazy commit made %+v durable", synced)
				}
			}
		})
	}
}

func TestACommitThatCannotBeMadeDurableStopsTheRun(t *testing.T) {
	for kind, mode := range map[fsaccess.OpKind]JournalMode{fsaccess.OpSync: JournalWAL, fsaccess.OpSyncDir: JournalDelete} {
		t.Run(string(mode), func(t *testing.T) {
			s, run := startRun(t, WithJournalMode(mode))
			broken := errors.New("EIO")
			s.beforeEachOperation(func(op fsaccess.Op) error {
				if op.Kind == kind {
					return broken
				}
				return nil
			})
			var write *WriteError
			if err := run.write(context.Background(), durable, note(1)); !errors.Is(err, broken) || !errors.As(err, &write) {
				t.Fatalf("a failed %s gave %v", kind, err)
			}
			if err := run.write(context.Background(), lazy, note(2)); !errors.Is(err, broken) {
				t.Fatalf("the run went on writing: %v", err)
			}
		})
	}
}

func TestADurableCommitDoesNotWaitForAReader(t *testing.T) {
	s, run := startRun(t)
	if err := run.write(context.Background(), lazy, note(1)); err != nil {
		t.Fatal(err)
	}
	reader, err := s.db.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	tx, err := reader.BeginTx(context.Background(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	var n int
	if err := tx.QueryRow(`SELECT count(*) FROM writer_notes`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	began := time.Now()
	if err := run.write(context.Background(), durable, note(2)); err != nil {
		t.Fatalf("a reader with an older snapshot stopped the run: %v", err)
	}
	if took := time.Since(began); took >= busyTimeoutMS*time.Millisecond {
		t.Errorf("the commit waited %s for the reader", took)
	}
	if got := notesIn(t, copyStudy(t, s)); got != 2 {
		t.Errorf("%d notes in the files of the study, want 2", got)
	}
}
