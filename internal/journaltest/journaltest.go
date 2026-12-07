// Package journaltest holds the tests every downloader.Journal must pass:
// the state file of get and the store of fetch run the same ones.
package journaltest

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/downloader"
	"github.com/colligo-go/colligo/facts"
	"github.com/colligo-go/colligo/model"
)

// Subject is one journal under test, for a file with no progress yet.
// Reopen returns the same journal as a new process would find it after this
// one ended. PowerLoss returns it as it would be found after a power loss
// right now: only what was made durable.
type Subject struct {
	Journal   downloader.Journal
	Reopen    func(t *testing.T) downloader.Journal
	PowerLoss func(t *testing.T) downloader.Journal
}

const at = "2026-12-06T12:00:00Z"

func events(statuses ...model.Status) []downloader.Event {
	from := model.StatusPending
	var out []downloader.Event
	for _, to := range statuses {
		out = append(out, downloader.Event{From: from, To: to, At: at})
		from = to
	}
	return out
}

func cv(b byte) string { return strings.Repeat(string("0123456789abcdef"[b%16]), 64) }

func downloading() downloader.State {
	st := downloader.NewState()
	st.Events = events(model.StatusQueued, model.StatusDownloading)
	st.Size = facts.GroupSize + 10
	st.Validator = `"v1"`
	st.Groups = []string{cv(1), ""}
	return st
}

func failedOnce() downloader.State {
	st := downloading()
	st.Events = events(model.StatusQueued, model.StatusDownloading, model.StatusFailed)
	st.LastError = "connection reset by peer"
	return st
}

func retrying() downloader.State {
	st := failedOnce()
	st.Events = events(model.StatusQueued, model.StatusDownloading, model.StatusFailed, model.StatusRetrying)
	st.Attempts = 1
	return st
}

func done() downloader.State {
	st := downloading()
	st.Events = events(model.StatusQueued, model.StatusDownloading, model.StatusVerifying, model.StatusValidating, model.StatusDone)
	st.Groups = []string{cv(1), cv(2)}
	return st
}

func load(t *testing.T, j downloader.Journal) downloader.State {
	t.Helper()
	st, err := j.Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func commit(t *testing.T, j downloader.Journal, st downloader.State, d downloader.Durability) {
	t.Helper()
	if err := j.Commit(context.Background(), st, d); err != nil {
		t.Fatal(err)
	}
}

func same(t *testing.T, label string, got, want downloader.State) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%s: loaded %+v\nwant   %+v", label, got, want)
	}
}

func refused(t *testing.T, j downloader.Journal, st downloader.State) {
	t.Helper()
	err := j.Commit(context.Background(), st, downloader.Lazy)
	var journal *downloader.JournalError
	if !errors.As(err, &journal) {
		t.Fatalf("commit gave %v, want a JournalError", err)
	}
}

// Run runs the contract of downloader.Journal against the journals newSubject
// returns, one per subtest.
func Run(t *testing.T, newSubject func(t *testing.T) Subject) {
	t.Run("a journal with no progress loads a fresh state", func(t *testing.T) {
		s := newSubject(t)
		same(t, "fresh", load(t, s.Journal), downloader.NewState())
	})

	t.Run("load after commit returns the state committed", func(t *testing.T) {
		s := newSubject(t)
		load(t, s.Journal)
		for _, st := range []downloader.State{downloading(), failedOnce(), retrying()} {
			commit(t, s.Journal, st, downloader.Lazy)
			same(t, "same journal", load(t, s.Journal), st)
			same(t, "reopened", load(t, s.Reopen(t)), st)
		}
	})

	t.Run("a state with no size and no group round trips", func(t *testing.T) {
		s := newSubject(t)
		load(t, s.Journal)
		st := downloader.NewState()
		st.Events = events(model.StatusQueued)
		commit(t, s.Journal, st, downloader.Lazy)
		same(t, "queued", load(t, s.Reopen(t)), st)
	})

	t.Run("an empty file has one group", func(t *testing.T) {
		s := newSubject(t)
		load(t, s.Journal)
		st := downloader.NewState()
		st.Events = events(model.StatusQueued, model.StatusDownloading)
		st.Size = 0
		st.Groups = []string{cv(3)}
		commit(t, s.Journal, st, downloader.Lazy)
		same(t, "empty", load(t, s.Reopen(t)), st)
	})

	t.Run("events are only appended", func(t *testing.T) {
		s := newSubject(t)
		load(t, s.Journal)
		commit(t, s.Journal, failedOnce(), downloader.Lazy)
		dropped := downloading()
		refused(t, s.Journal, dropped)
		changed := failedOnce()
		changed.Events[1].At = "2026-12-07T00:00:00Z"
		refused(t, s.Journal, changed)
		same(t, "after refusals", load(t, s.Reopen(t)), failedOnce())
		commit(t, s.Journal, retrying(), downloader.Lazy)
		same(t, "after an append", load(t, s.Reopen(t)), retrying())
	})

	t.Run("a file done whose bytes are gone starts a new journal", func(t *testing.T) {
		s := newSubject(t)
		load(t, s.Journal)
		commit(t, s.Journal, downloading(), downloader.Lazy)
		commit(t, s.Journal, done(), downloader.Lazy)
		again := downloader.NewState()
		again.Events = events(model.StatusQueued)
		commit(t, s.Journal, again, downloader.Lazy)
		same(t, "restarted", load(t, s.Reopen(t)), again)
		next := again
		next.Events = events(model.StatusQueued, model.StatusDownloading)
		commit(t, s.Journal, next, downloader.Lazy)
		same(t, "restarted and continued", load(t, s.Reopen(t)), next)
	})

	t.Run("groups must match the size", func(t *testing.T) {
		s := newSubject(t)
		load(t, s.Journal)
		commit(t, s.Journal, downloading(), downloader.Lazy)
		wrong := downloading()
		wrong.Groups = []string{cv(1)}
		refused(t, s.Journal, wrong)
		unverified := done()
		unverified.Groups = []string{cv(1), ""}
		refused(t, s.Journal, unverified)
		same(t, "after refusals", load(t, s.Reopen(t)), downloading())
	})

	t.Run("an event outside the table is refused", func(t *testing.T) {
		s := newSubject(t)
		load(t, s.Journal)
		st := downloader.NewState()
		st.Events = []downloader.Event{{From: model.StatusPending, To: model.StatusDone, At: at}}
		refused(t, s.Journal, st)
		same(t, "after a refusal", load(t, s.Reopen(t)), downloader.NewState())
	})

	t.Run("a durable commit survives a power loss", func(t *testing.T) {
		s := newSubject(t)
		load(t, s.Journal)
		commit(t, s.Journal, downloading(), downloader.Lazy)
		withdrawn := downloading()
		withdrawn.Groups = []string{"", ""}
		commit(t, s.Journal, withdrawn, downloader.Durable)
		same(t, "after a power loss", load(t, s.PowerLoss(t)), withdrawn)
	})
}
