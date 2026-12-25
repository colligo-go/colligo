package downloader

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/internal/fsfake"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
)

var someTime = time.Date(2026, 12, 5, 10, 0, 0, 0, time.FixedZone("BRT", -3*3600))

func stateWith(t *testing.T, statuses ...model.Status) State {
	t.Helper()
	st := NewState()
	for _, to := range statuses {
		next, err := st.transition(to, someTime)
		if err != nil {
			t.Fatal(err)
		}
		st = next
	}
	return st
}

func TestMissingStateFileIsAFreshState(t *testing.T) {
	sf := NewStateFile(fsfake.NewMem(), secret.NewName("/d/x.colligo.json"))
	st, err := sf.Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if st.Status() != model.StatusPending || st.Size != -1 || len(st.Groups) != 0 {
		t.Fatalf("state %+v", st)
	}
}

func TestStateFileRoundTripsAndSurvivesAPowerLoss(t *testing.T) {
	mem := fsfake.NewMem()
	sf := NewStateFile(mem, StateFileFor(secret.NewName("/d/reads.fastq.gz")))
	st := stateWith(t, model.StatusQueued, model.StatusDownloading)
	st.Size = 9 << 20
	st.Validator = `"v1"`
	st.Groups = []string{strings.Repeat("ab", 32), ""}
	st.Attempts = 1
	if err := sf.Commit(context.Background(), st, Lazy); err != nil {
		t.Fatal(err)
	}
	mem.PowerLoss()
	got, err := sf.Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, st) {
		t.Fatalf("loaded %+v\nwant   %+v", got, st)
	}
	if got.Events[0].At != "2026-12-05T13:00:00Z" {
		t.Fatalf("timestamp %q, want UTC RFC 3339", got.Events[0].At)
	}
}

func TestStateFileCommitIsAtomicAtEveryCrashPoint(t *testing.T) {
	old := stateWith(t, model.StatusQueued)
	next := stateWith(t, model.StatusQueued, model.StatusDownloading)
	name := secret.NewName("/d/x.colligo.json")

	reference := fsfake.NewMem()
	_ = NewStateFile(reference, name).Commit(context.Background(), old, Durable)
	counting := fsfake.NewFaulty(reference, nil)
	if err := NewStateFile(counting, name).Commit(context.Background(), next, Durable); err != nil {
		t.Fatal(err)
	}
	ops := 0
	for _, op := range counting.Ops() {
		if op.Seq > 0 {
			ops++
		}
	}
	if ops < 5 {
		t.Fatalf("a commit made only %d operations", ops)
	}

	for crash := 1; crash <= ops; crash++ {
		mem := fsfake.NewMem()
		_ = NewStateFile(mem, name).Commit(context.Background(), old, Durable)
		halted := false
		faulty := fsfake.NewFaulty(mem, func(op fsfake.Op) error {
			if op.Seq == crash {
				halted = true
			}
			if halted {
				return fsfake.ErrHalted
			}
			return nil
		})
		if err := NewStateFile(faulty, name).Commit(context.Background(), next, Durable); err == nil {
			t.Fatalf("crash at %d: commit reported success", crash)
		}
		mem.PowerLoss()
		got, err := NewStateFile(mem, name).Load(context.Background())
		if err != nil {
			t.Fatalf("crash at %d: %v", crash, err)
		}
		if !reflect.DeepEqual(got, old) && !reflect.DeepEqual(got, next) {
			t.Fatalf("crash at %d: loaded a mix %+v", crash, got)
		}
	}
}

func TestStateFileThatCannotBeTrustedIsAFatalError(t *testing.T) {
	cases := map[string]string{
		"not json":       "{",
		"unknown field":  `{"events":[],"size":-1,"groups":[],"attempts":0,"extra":1}`,
		"trailing data":  `{"events":[],"size":-1,"groups":[],"attempts":0} {}`,
		"bad chain":      `{"events":[{"from":"pending","to":"done","at":""}],"size":-1,"groups":[],"attempts":0}`,
		"broken chain":   `{"events":[{"from":"pending","to":"queued","at":""},{"from":"pending","to":"queued","at":""}],"size":-1,"groups":[],"attempts":0}`,
		"groups no size": `{"events":[],"size":-1,"groups":[""],"attempts":0}`,
		"group count":    `{"events":[],"size":10,"groups":["",""],"attempts":0}`,
		"bad size":       `{"events":[],"size":-2,"groups":[],"attempts":0}`,
		"bad attempts":   `{"events":[],"size":-1,"groups":[],"attempts":-1}`,
		"bad cv":         `{"events":[],"size":10,"groups":["zz"],"attempts":0}`,
		"short cv":       `{"events":[],"size":10,"groups":["abcd"],"attempts":0}`,
	}
	for label, content := range cases {
		t.Run(label, func(t *testing.T) {
			mem := fsfake.NewMem()
			name := secret.NewName("/d/x.colligo.json")
			mem.Put(name.Raw, []byte(content))
			_, err := NewStateFile(mem, name).Load(context.Background())
			var journal *JournalError
			if !errors.As(err, &journal) || journal.Severity() != model.Fatal {
				t.Fatalf("error %v", err)
			}
		})
	}
}

func TestStateFileLargerThanTheBoundIsRefused(t *testing.T) {
	mem := fsfake.NewMem()
	name := secret.NewName("/d/x.colligo.json")
	mem.Put(name.Raw, make([]byte, maxStateFileBytes+1))
	_, err := NewStateFile(mem, name).Load(context.Background())
	var journal *JournalError
	if !errors.As(err, &journal) || !strings.Contains(err.Error(), "larger than") {
		t.Fatalf("error %v", err)
	}
}

func TestStateFileCommitFailuresAreJournalErrors(t *testing.T) {
	for _, kind := range []fsfake.OpKind{fsfake.OpCreate, fsfake.OpWrite, fsfake.OpSync, fsfake.OpReplace, fsfake.OpSyncDir} {
		t.Run(string(kind), func(t *testing.T) {
			faulty := fsfake.NewFaulty(fsfake.NewMem(), func(op fsfake.Op) error {
				if op.Kind == kind {
					return syscall.EIO
				}
				return nil
			})
			err := NewStateFile(faulty, secret.NewName("/d/x.colligo.json")).Commit(context.Background(), NewState(), Durable)
			var journal *JournalError
			if !errors.As(err, &journal) || !errors.Is(err, syscall.EIO) {
				t.Fatalf("error %v", err)
			}
		})
	}
	short := fsfake.NewFaulty(fsfake.NewMem(), func(op fsfake.Op) error {
		if op.Kind == fsfake.OpWrite {
			return fsfake.ErrShortWrite
		}
		return nil
	})
	if err := NewStateFile(short, secret.NewName("/d/x.colligo.json")).Commit(context.Background(), NewState(), Durable); err == nil {
		t.Fatal("a short write was committed")
	}
}

func TestStateFileLoadFailures(t *testing.T) {
	faulty := fsfake.NewFaulty(fsfake.NewMem(), func(op fsfake.Op) error {
		if op.Kind == fsfake.OpRead {
			return syscall.EIO
		}
		return nil
	})
	name := secret.NewName("/d/x.colligo.json")
	if err := NewStateFile(faulty, name).Commit(context.Background(), NewState(), Durable); err != nil {
		t.Fatal(err)
	}
	if _, err := NewStateFile(faulty, name).Load(context.Background()); !errors.Is(err, syscall.EIO) {
		t.Fatalf("error %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := NewStateFile(faulty, name).Load(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("error %v", err)
	}
}

func TestTransitionsFollowTheTable(t *testing.T) {
	st := stateWith(t, model.StatusQueued)
	if _, err := st.transition(model.StatusDone, someTime); err == nil {
		t.Fatal("queued → done was allowed")
	} else {
		var te *TransitionError
		if !errors.As(err, &te) || te.Severity() != model.Fatal || !strings.Contains(err.Error(), "queued → done") {
			t.Fatalf("error %v", err)
		}
	}
	next, err := st.transition(model.StatusDownloading, someTime)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Events) != 1 || len(next.Events) != 2 || next.Status() != model.StatusDownloading {
		t.Fatal("transition changed the state it was called on")
	}
}

func TestJournalErrorNamesTheFile(t *testing.T) {
	err := &JournalError{Name: secret.NewName("x.colligo.json"), Reason: "inconsistent"}
	if err.Error() != "x.colligo.json: progress journal inconsistent" || err.Unwrap() != nil {
		t.Fatalf("message %q", err)
	}
}

func TestOnlyEveryGroupVerifiedMovesOnToVerifying(t *testing.T) {
	st := NewState()
	at := time.Unix(0, 0)
	var err error
	for _, to := range []model.Status{model.StatusQueued, model.StatusDownloading} {
		if st, err = st.transition(to, at); err != nil {
			t.Fatal(err)
		}
	}
	st.Size, st.Groups = 10, []string{""}
	var refused *TransitionError
	if _, err := st.transition(model.StatusVerifying, at); !errors.As(err, &refused) || !refused.Pending || !strings.Contains(err.Error(), "never verified") {
		t.Fatalf("verifying with a pending group: %v", err)
	}
	forged := st.clone()
	forged.Events = append(forged.Events, Event{From: model.StatusDownloading, To: model.StatusVerifying, At: "1970-01-01T00:00:00Z"})
	if err := forged.Validate(); err == nil {
		t.Fatal("a journal in verifying with a pending group passed the check")
	}
	st.Groups[0] = strings.Repeat("ab", 32)
	next, err := st.transition(model.StatusVerifying, at)
	if err != nil {
		t.Fatal(err)
	}
	if err := next.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestStateFileCommitNeverWritesIntoTheTemporaryFileThatWasThere(t *testing.T) {
	dir := t.TempDir()
	other := filepath.Join(dir, "precious.txt")
	if err := os.WriteFile(other, []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	name := secret.NewName(filepath.Join(dir, "x.colligo.json"))
	if err := os.Link(other, filepath.Join(dir, "x.colligo.json.tmp")); err != nil {
		t.Skipf("no hard links here: %v", err)
	}
	if err := NewStateFile(fsaccess.OS{}, name).Commit(context.Background(), NewState(), Durable); err != nil {
		t.Fatal(err)
	}
	if held, err := os.ReadFile(other); err != nil || string(held) != "mine" {
		t.Fatalf("the file of the other name was written: %v %q", err, held)
	}
	if _, err := NewStateFile(fsaccess.OS{}, name).Load(context.Background()); err != nil {
		t.Fatal(err)
	}
}
