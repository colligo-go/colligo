package store

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/secret"
)

func withLock(take func(secret.Name) (io.Closer, error)) Option {
	return func(o *options) error {
		o.takeLock = take
		return nil
	}
}

func noLocks(secret.Name) (io.Closer, error) { return nil, errors.ErrUnsupported }

func TestASecondRunOfAStudyIsRefusedUntilTheFirstEnds(t *testing.T) {
	name := freshName(t)
	_, first := runOn(t, name)
	ctx := context.Background()
	for _, step := range []string{"fetch", "verify"} {
		other := reopen(t, name)
		_, err := other.BeginRun(ctx, RunMeta{Step: step, ArgvShape: step})
		var busy *BusyError
		if !errors.As(err, &busy) || !strings.Contains(err.Error(), "another colligo process") {
			t.Fatalf("%s began while a fetch held the study: %v", step, err)
		}
		var runs int
		if err := other.db.QueryRow(`SELECT count(*) FROM tool_runs`).Scan(&runs); err != nil || runs != 1 {
			t.Fatalf("%d runs recorded (%v): a refused run writes nothing", runs, err)
		}
	}
	if err := first.End(0); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(rawPath(name) + "-mutex"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the lock file stayed after the run ended (%v)", err)
	}
	_, next := runOn(t, name)
	if err := next.End(0); err != nil {
		t.Fatal(err)
	}
}

func TestAStatusRunsWhileAFetchHoldsTheStudyAndSaysItIsRunning(t *testing.T) {
	name := freshName(t)
	_, fetch := runOn(t, name)
	other := reopen(t, name)
	in := other.Interrupted()
	if in == nil || !in.Running || in.Step != "fetch" || in.StartedAt == "" {
		t.Fatalf("a live fetch is reported as %+v", in)
	}
	status, err := other.BeginRun(context.Background(), RunMeta{Step: "status", ArgvShape: "status"})
	if err != nil {
		t.Fatalf("status was refused: %v", err)
	}
	if err := status.End(0); err != nil {
		t.Fatal(err)
	}
	if err := fetch.End(0); err != nil {
		t.Fatal(err)
	}
	if in := reopen(t, name).Interrupted(); in != nil {
		t.Fatalf("a fetch that ended is reported as %+v", in)
	}
}

func TestARunThatTakesTheStudyKnowsTheLastOneWasKilled(t *testing.T) {
	name := freshName(t)
	first, _ := runOn(t, name)
	seedFiles(t, first, map[string]string{"a1": "downloading"})
	waiting := reopen(t, name)
	if in := waiting.Interrupted(); in == nil || !in.Running {
		t.Fatalf("a live fetch is reported as %+v", in)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := waiting.BeginRun(context.Background(), RunMeta{Step: "fetch", ArgvShape: "fetch <arg>"}); err != nil {
		t.Fatal(err)
	}
	if in := waiting.Interrupted(); in == nil || in.Running || in.NotDone != 1 {
		t.Fatalf("a fetch killed before this run took the study is reported as %+v", in)
	}
}

func TestAStudyOnAFilesystemWithoutLocksRunsWithAWarning(t *testing.T) {
	s, _ := runOn(t, freshName(t), withLock(noLocks))
	if w := strings.Join(s.Warnings(), "\n"); !strings.Contains(w, "no locks") {
		t.Fatalf("warnings %q", w)
	}
}

func TestAStudyWhoseLockCannotBeTakenDoesNotRun(t *testing.T) {
	s, err := openLocal(t, freshName(t), withLock(func(secret.Name) (io.Closer, error) { return nil, os.ErrPermission }))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var open *OpenError
	if _, err := s.BeginRun(context.Background(), RunMeta{Step: "fetch", ArgvShape: "fetch"}); !errors.As(err, &open) || !errors.Is(err, os.ErrPermission) {
		t.Fatalf("got %v", err)
	}
}
