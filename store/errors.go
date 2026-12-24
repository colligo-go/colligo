package store

import (
	"errors"
	"fmt"
	"time"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
)

// ContractError is a table of CONTRACT.md whose effective shape differs from
// the contract: contract_mismatch. Nothing was written.
type ContractError struct {
	Table      string
	Difference string
}

func (e *ContractError) Error() string {
	return fmt.Sprintf("contract_mismatch: %s differs from CONTRACT.md: %s; the database was created by an incompatible tool or version, and nothing was written", e.Table, e.Difference)
}

func (*ContractError) Code() string { return "contract_mismatch" }

func (*ContractError) Severity() model.Severity { return model.Fatal }

// PragmaError is a PRAGMA of CONTRACT.md §2 that a new connection reports
// with another value than the one the DSN asked for: pragma_ineffective.
type PragmaError struct {
	Pragma string
	Want   string
	Got    string
}

func (e *PragmaError) Error() string {
	return fmt.Sprintf("pragma_ineffective: PRAGMA %s is %s on a new connection, expected %s", e.Pragma, e.Got, e.Want)
}

func (*PragmaError) Code() string { return "pragma_ineffective" }

func (*PragmaError) Severity() model.Severity { return model.Fatal }

// JournalModeError is WAL asked for on a filesystem not known to be local:
// nothing was opened.
type JournalModeError struct {
	Name secret.Name
	Kind string
}

func (e *JournalModeError) Error() string {
	return fmt.Sprintf("database %s: journal mode WAL refused on filesystem %s, not known to be local: WAL on a network filesystem corrupts in silence (CONTRACT.md §2)", e.Name, e.Kind)
}

func (*JournalModeError) Severity() model.Severity { return model.Blocking }

func causeOf(err error) string {
	var failure *sqlite.Error
	if errors.As(err, &failure) && failure.Code()&0xff == sqlite3.SQLITE_READONLY {
		return err.Error() + "; colligo records each run in the study, so the database and its folder must be writable"
	}
	return err.Error()
}

// OpenError is a database that cannot be opened or created.
type OpenError struct {
	Name   secret.Name
	Reason string
	Err    error
}

func (e *OpenError) Error() string {
	msg := fmt.Sprintf("database %s: %s", e.Name, e.Reason)
	if e.Err != nil {
		msg += ": " + causeOf(e.Err)
	}
	return msg
}

func (e *OpenError) Unwrap() error { return e.Err }

func (*OpenError) Severity() model.Severity { return model.Fatal }

// BusyError is a study another colligo process holds: nothing was written.
type BusyError struct {
	Name secret.Name
}

func (e *BusyError) Error() string {
	return fmt.Sprintf("database %s: another colligo process is working on this study; run this again when it ends", e.Name)
}

func (*BusyError) Severity() model.Severity { return model.Blocking }

// ClockError is a clock behind the last event the study recorded
// (RELIABILITY.md M13): nothing was written.
type ClockError struct {
	Name secret.Name
	Now  time.Time
	Last time.Time
}

func (e *ClockError) Error() string {
	return fmt.Sprintf("database %s: the clock of this machine (%s) is %s behind the last event this study recorded (%s), so new events would look older than it",
		e.Name, e.Now.UTC().Format(timeLayout), e.Last.Sub(e.Now), e.Last.Format(timeLayout))
}

func (*ClockError) Severity() model.Severity { return model.Blocking }

// AdoptedPathError is a file to download whose path already holds a file that
// adopt took: fetch never takes its place.
type AdoptedPathError struct {
	Name secret.Name
}

func (e *AdoptedPathError) Error() string {
	return fmt.Sprintf("%s: this study already holds a file adopted at this path, and a download never takes its place; fetch into another study", e.Name)
}

func (*AdoptedPathError) Severity() model.Severity { return model.Blocking }

// SchemaError is a database whose schema this version cannot use: a
// migration newer than the ones it knows, or a study classification other
// than the one the configuration declares.
type SchemaError struct {
	Reason string
}

func (e *SchemaError) Error() string { return "study database: " + e.Reason }

func (*SchemaError) Severity() model.Severity { return model.Fatal }

// WriteError is a write the writer goroutine could not commit. It ends the
// run: every event after it gets the same error (SPEC §8).
type WriteError struct {
	Err error
}

func (e *WriteError) Error() string { return "study database: a write failed: " + causeOf(e.Err) }

func (e *WriteError) Unwrap() error { return e.Err }

func (*WriteError) Severity() model.Severity { return model.Fatal }
