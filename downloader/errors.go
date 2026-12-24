package downloader

import (
	"errors"
	"fmt"
	"strings"

	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
	"github.com/colligo-go/colligo/transport"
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
	From    model.Status
	To      model.Status
	Pending bool
}

func (e *TransitionError) Error() string {
	if e.Pending {
		return fmt.Sprintf("transition %s → %s with groups that were never verified", e.From, e.To)
	}
	return fmt.Sprintf("transition %s → %s is not in SPEC §4", e.From, e.To)
}

func (*TransitionError) Severity() model.Severity { return model.Fatal }

// DiskError is an operation on the .part or the final name that failed.
// Op says which: open, read, write, fsync, truncate, rename, stat or sync
// the directory of. A failed fsync ends the session (RELIABILITY.md M20,
// rule 3).
type DiskError struct {
	Name secret.Name
	Op   string
	Err  error
}

func (e *DiskError) Error() string { return fmt.Sprintf("%s: cannot %s: %v", e.Name, e.Op, e.Err) }

func (e *DiskError) Unwrap() error { return e.Err }

func (*DiskError) Severity() model.Severity { return model.Fatal }

// DiskSpaceError is ENOSPC. Every synced group was committed before it was
// returned (RELIABILITY.md M10).
type DiskSpaceError struct {
	Name secret.Name
	Err  error
}

func (e *DiskSpaceError) Error() string {
	var low *LowSpaceError
	if errors.As(e.Err, &low) {
		return low.Error() + "; the bytes already verified are kept for the next run"
	}
	return fmt.Sprintf("%s: the disk is full; the bytes already verified are kept for the next run", e.Name)
}

func (e *DiskSpaceError) Unwrap() error { return e.Err }

func (*DiskSpaceError) Severity() model.Severity { return model.Fatal }

// MagicError is a first group that does not start as the declared format
// does, or that is an HTML page (RELIABILITY.md M3). The .part is kept for
// inspection until the next run.
type MagicError struct {
	Name     secret.Name
	Declared string
	Observed string
}

func (e *MagicError) Error() string {
	declared := e.Declared
	if declared == "" {
		declared = "data"
	}
	return fmt.Sprintf("%s: expected %s, the source sent %s", e.Name, declared, e.Observed)
}

func (*MagicError) Severity() model.Severity { return model.Fatal }

// FinalExistsError is a file already at the final path that this download
// did not put there. It is never overwritten, and its existence is never
// taken for done.
type FinalExistsError struct {
	Name secret.Name
}

func (e *FinalExistsError) Error() string {
	return fmt.Sprintf("%s: a file is already at the final path; move it away or check it with colligo check", e.Name)
}

func (*FinalExistsError) Severity() model.Severity { return model.Blocking }

// PartExistsError is a .part with content beside a journal that never began
// to download: another program wrote it. It is never cut nor written.
type PartExistsError struct {
	Name secret.Name
}

func (e *PartExistsError) Error() string {
	return fmt.Sprintf("%s: a partial file colligo did not write is already there; move it away to download the file", e.Name)
}

func (*PartExistsError) Severity() model.Severity { return model.Blocking }

// IncompleteError is a body that ended before, or ran past, the size the
// source declared.
type IncompleteError struct {
	Endpoint secret.Endpoint
	Got      int64
	Want     int64
}

func (e *IncompleteError) Error() string {
	return fmt.Sprintf("%s: the body ended at byte %d of %d", e.Endpoint, e.Got, e.Want)
}

func (*IncompleteError) Severity() model.Severity { return model.Blocking }

type SizeUnknownError struct {
	Endpoint secret.Endpoint
}

func (e *SizeUnknownError) Error() string {
	return fmt.Sprintf("%s: the source did not declare the size of the file", e.Endpoint)
}

func (*SizeUnknownError) Severity() model.Severity { return model.Blocking }

// SizeChangedError is a size other than the one the verified bytes were
// read under: the source replaced the file (RELIABILITY.md M2).
type SizeChangedError struct {
	Endpoint secret.Endpoint
	Earlier  int64
	Now      int64
}

func (e *SizeChangedError) Error() string {
	return fmt.Sprintf("%s: the source replaced the file (size %d, earlier %d)", e.Endpoint, e.Now, e.Earlier)
}

func (*SizeChangedError) Severity() model.Severity { return model.Blocking }

// DeclaredSizeError is a file served with a size other than the one its
// source declares: what the source serves is not the file it describes
// (RELIABILITY.md M2). It is found in the headers, before any byte is
// written.
type DeclaredSizeError struct {
	Endpoint secret.Endpoint
	Declared int64
	Served   int64
}

func (e *DeclaredSizeError) Error() string {
	return fmt.Sprintf("%s: the source declares %d bytes and serves %d", e.Endpoint, e.Declared, e.Served)
}

func (*DeclaredSizeError) Severity() model.Severity { return model.Blocking }

// ChecksumError is a checksum of the whole file other than the one the
// source declares. Every group goes back to pending: a checksum of the whole
// file does not say which group is wrong.
type ChecksumError struct {
	Name      secret.Name
	Algorithm string
	Declared  string
	Observed  string
}

func (e *ChecksumError) Error() string {
	return fmt.Sprintf("%s: %s %s, the source declares %s", e.Name, e.Algorithm, e.Observed, e.Declared)
}

func (*ChecksumError) Severity() model.Severity { return model.Blocking }

// RootMismatchError is a file whose BLAKE3 root is not the one its verified
// groups give.
type RootMismatchError struct {
	Name secret.Name
}

func (e *RootMismatchError) Error() string {
	return fmt.Sprintf("%s: the content does not match the groups verified while it arrived", e.Name)
}

func (*RootMismatchError) Severity() model.Severity { return model.Blocking }

// AbandonedError is a file whose attempts in a row ran out without moving
// the safe offset, or whose server answered a resume with the whole file
// (transport.RangeUnsupportedError), which spends them at once. The
// verified groups are kept, and the next Get resumes from them with a
// fresh budget.
type AbandonedError struct {
	Name     secret.Name
	Attempts int
	Err      error
}

func (e *AbandonedError) Error() string {
	var unsupported *transport.RangeUnsupportedError
	if errors.As(e.Err, &unsupported) {
		return fmt.Sprintf("%s: abandoned, the bytes already verified are kept: %v", e.Name, e.Err)
	}
	if e.Err == nil {
		return fmt.Sprintf("%s: abandoned after %d attempts in a row that verified no new data", e.Name, e.Attempts)
	}
	return fmt.Sprintf("%s: abandoned after %d attempts in a row that verified no new data: %v", e.Name, e.Attempts, e.Err)
}

func (e *AbandonedError) Unwrap() error { return e.Err }

func (*AbandonedError) Severity() model.Severity { return model.Blocking }

// StateError is a journal whose claim the disk or the protocol cannot
// support, such as a file in validating with neither of its names.
type StateError struct {
	Name   secret.Name
	Status model.Status
	Reason string
}

func (e *StateError) Error() string {
	return fmt.Sprintf("%s: %s %s", e.Name, e.Status, e.Reason)
}

func (*StateError) Severity() model.Severity { return model.Fatal }

// StaleError is a file that verify found no longer matching what was
// verified when it was downloaded (status stale) and that is still under
// its final name. Repairing it is not built: nothing is written or deleted,
// and removing the file is what lets the next fetch download it again.
type StaleError struct {
	Name secret.Name
}

func (e *StaleError) Error() string {
	return fmt.Sprintf("%s: stale: verify found it no longer matches what was verified when it was downloaded; the file stays where it is and nothing was written or deleted; to download it again, remove it and run fetch", e.Name)
}

func (*StaleError) Severity() model.Severity { return model.Fatal }

// RecheckError is a file whose journal says done but whose bytes, read
// again, are not the ones that were verified: a journal is a claim, and a
// claim never stands in for reading the file. The journal is left as it is,
// so a file put back in place passes the next run.
type RecheckError struct {
	Name    secret.Name
	Reasons []string
}

func (e *RecheckError) Error() string {
	return fmt.Sprintf("%s: recorded as done, but %s", e.Name, strings.Join(e.Reasons, "; "))
}

func (*RecheckError) Severity() model.Severity { return model.Fatal }
