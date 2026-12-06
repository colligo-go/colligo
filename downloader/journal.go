package downloader

import (
	"context"
	"encoding/hex"
	"fmt"
	"time"

	"github.com/colligo-go/colligo/facts"
	"github.com/colligo-go/colligo/model"
)

// Durability says whether a commit must have reached the disk when Commit
// returns. RELIABILITY.md M20 asks for it only where a lost commit would
// leave a claim the disk does not hold: a group sent back to pending before
// the truncation it allows (rule 6), and verifying → validating before the
// rename (rule 8). Any other commit may be lost on a power loss.
type Durability int

const (
	Lazy Durability = iota
	Durable
)

// Journal holds the progress of one file between runs: the diary of
// spec/resume.tla. A commit is all or nothing: after any crash Load returns
// the state before the call or the one it was given, never a mix. The state
// file of get implements it; the store of fetch will.
type Journal interface {
	Load(ctx context.Context) (State, error)
	Commit(ctx context.Context, s State, d Durability) error
}

// Event is one transition of SPEC §4. Events are only appended.
type Event struct {
	From model.Status `json:"from"`
	To   model.Status `json:"to"`
	At   string       `json:"at"`
}

// State is what a journal holds for one file. Size is -1 until an answer of
// the source declares it, and then Groups has one entry per 8 MiB group: the
// hex chaining value of a verified group, empty for a pending one. Validator
// is the one the verified bytes were read under. Attempts counts the
// attempts in a row that moved the safe offset forward by no group; an
// attempt that did starts the count again. LastError is the text of the last
// failure, so that a run that gives up names it even when the failure
// happened in an earlier run.
type State struct {
	Events    []Event  `json:"events"`
	Size      int64    `json:"size"`
	Validator string   `json:"validator,omitempty"`
	Groups    []string `json:"groups"`
	Attempts  int      `json:"attempts"`
	LastError string   `json:"last_error,omitempty"`
}

func NewState() State { return State{Size: -1} }

func (s State) Status() model.Status {
	if len(s.Events) == 0 {
		return model.StatusPending
	}
	return s.Events[len(s.Events)-1].To
}

func (s State) clone() State {
	out := s
	out.Events = append([]Event(nil), s.Events...)
	out.Groups = append([]string(nil), s.Groups...)
	return out
}

func (s State) transition(to model.Status, at time.Time) (State, error) {
	from := s.Status()
	if !model.CanTransition(from, to) {
		return s, &TransitionError{From: from, To: to}
	}
	if claimsEveryGroup(to) && !s.allVerified() {
		return s, &TransitionError{From: from, To: to, Pending: true}
	}
	out := s.clone()
	out.Events = append(out.Events, Event{From: from, To: to, At: at.UTC().Format(time.RFC3339)})
	return out, nil
}

func (s State) verified(g int) bool { return g < len(s.Groups) && s.Groups[g] != "" }

func (s State) groupStart(g int) int64 { return int64(g) * facts.GroupSize }

func (s State) safeOffset() int64 {
	for g := range s.Groups {
		if !s.verified(g) {
			return s.groupStart(g)
		}
	}
	return max(s.Size, 0)
}

func (s State) allVerified() bool {
	if s.Size < 0 {
		return false
	}
	for g := range s.Groups {
		if !s.verified(g) {
			return false
		}
	}
	return true
}

func (s State) cvs() ([][32]byte, error) {
	out := make([][32]byte, len(s.Groups))
	for g, h := range s.Groups {
		raw, err := hex.DecodeString(h)
		if err != nil || len(raw) != 32 {
			return nil, fmt.Errorf("group %d has no valid chaining value", g)
		}
		copy(out[g][:], raw)
	}
	return out, nil
}

func claimsEveryGroup(status model.Status) bool {
	return status == model.StatusVerifying || status == model.StatusValidating || status == model.StatusDone
}

func (s State) check() error {
	from := model.StatusPending
	for i, e := range s.Events {
		if e.From != from || !model.CanTransition(e.From, e.To) {
			return fmt.Errorf("event %d (%s → %s) does not follow SPEC §4", i+1, e.From, e.To)
		}
		from = e.To
	}
	switch {
	case s.Size < -1:
		return fmt.Errorf("size %d", s.Size)
	case s.Size == -1 && len(s.Groups) != 0:
		return fmt.Errorf("groups without a size")
	case s.Size >= 0 && len(s.Groups) != facts.GroupCount(s.Size):
		return fmt.Errorf("%d groups for %d bytes", len(s.Groups), s.Size)
	case s.Attempts < 0:
		return fmt.Errorf("attempts %d", s.Attempts)
	case claimsEveryGroup(s.Status()) && !s.allVerified():
		return fmt.Errorf("%s with groups that were never verified", s.Status())
	}
	for g, h := range s.Groups {
		if raw, err := hex.DecodeString(h); err != nil || (len(raw) != 0 && len(raw) != 32) {
			return fmt.Errorf("group %d has a malformed chaining value", g)
		}
	}
	return nil
}
