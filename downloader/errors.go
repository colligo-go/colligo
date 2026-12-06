package downloader

import (
	"fmt"

	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
)

// JournalError is a journal that cannot be read or written. A state that
// cannot be trusted is never guessed at: the download stops.
type JournalError struct {
	Name   secret.Name
	Reason string
	Err    error
}

func (e *JournalError) Error() string {
	if e.Err == nil {
		return fmt.Sprintf("%s: progress journal %s", e.Name, e.Reason)
	}
	return fmt.Sprintf("%s: progress journal %s: %v", e.Name, e.Reason, e.Err)
}

func (e *JournalError) Unwrap() error { return e.Err }

func (*JournalError) Severity() model.Severity { return model.Fatal }

// TransitionError is an event outside the table of SPEC §4: a bug, never a
// state of the file.
type TransitionError struct {
	From model.Status
	To   model.Status
}

func (e *TransitionError) Error() string {
	return fmt.Sprintf("transition %s → %s is not in SPEC §4", e.From, e.To)
}

func (*TransitionError) Severity() model.Severity { return model.Fatal }
