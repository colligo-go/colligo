// Package custody answers what the study holds: verify reads the files under
// custody (SPEC §7), and status derives the custody of each one
// (RELIABILITY.md §3), computed every time and never stored.
package custody

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/colligo-go/colligo/internal/facts"
	"github.com/colligo-go/colligo/internal/format"
	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/internal/guard"
	"github.com/colligo-go/colligo/internal/store"
	"github.com/colligo-go/colligo/internal/verifier"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
)

// Mode says what the stat gate lets through. Gated reads a file whose stat
// differs from its baseline, Deep every file, Scrub the ones left unread the
// longest, up to a ceiling, and TrustMtime none, so it never gives Verified.
type Mode int

const (
	Gated Mode = iota
	Deep
	TrustMtime
	Scrub
)

func (m Mode) String() string {
	switch m {
	case Deep:
		return "deep"
	case TrustMtime:
		return "trust-mtime"
	case Scrub:
		return "scrub"
	}
	return "gated"
}

// Outcome is what verify did with one file under custody.
type Outcome string

const (
	// Verified: read in this run, and every check passed.
	Verified Outcome = "verified"
	// Unchanged: its stat equals the baseline of its last read, so it was
	// not read. A stat is not a verification.
	Unchanged Outcome = "unchanged"
	// Changed: under TrustMtime, or a Scrub without room for it, a stat that
	// differs from the baseline, or no baseline; the file was not read.
	Changed Outcome = "changed"
	// Stale: its groups or its root no longer match what was verified, in
	// this read or in the earlier one that made the file stale.
	Stale Outcome = "stale"
	// Invalid: the content is the one verified, but a check against the
	// declaration failed, in this read or in an earlier one.
	Invalid Outcome = "invalid"
	// Unreadable: gone, not readable, or changed during the read.
	Unreadable Outcome = "unreadable"
)

var Outcomes = []Outcome{Verified, Unchanged, Changed, Stale, Invalid, Unreadable}

// Options of a verify. Workers is the number of files read at the same time
// ([verify] workers, 2 by default), Ceiling the most bytes a Scrub reads.
type Options struct {
	Mode    Mode
	Workers int
	Ceiling int64
}

// FileResult is the outcome of one file. Diverging lists the groups that no
// longer match, Failed the checks that failed. Extracted says the facts were
// taken in this read rather than reused.
type FileResult struct {
	ID        store.FileID
	Name      secret.Name
	Path      secret.Name
	Outcome   Outcome
	Severity  model.Severity
	Reason    string
	Diverging []int
	Failed    []model.Assertion
	BytesRead int64
	Extracted bool
}

// Result of a verify. NotDone counts the files of the study that are not
// under custody, which verify does not read. Oldest is the last read of the
// file left unread the longest, empty when there is none.
type Result struct {
	Mode    Mode
	Files   []FileResult
	NotDone int
	Oldest  string
}

func (r Result) Counts() map[Outcome]int {
	out := map[Outcome]int{}
	for _, o := range Outcomes {
		out[o] = 0
	}
	for _, f := range r.Files {
		out[f.Outcome]++
	}
	return out
}

// Worst is the highest severity over the files, empty when none failed.
func (r Result) Worst() model.Severity {
	var worst model.Severity
	for _, f := range r.Files {
		if f.Severity != "" && f.Severity.Rank() > worst.Rank() {
			worst = f.Severity
		}
	}
	return worst
}

// ExitCode follows RELIABILITY.md §1: 2 for fatal, 3 for blocking or no file
// under custody, 5 under TrustMtime, which read no content, and otherwise 0.
// Permissive lowers 3 to 0, or to 5 under TrustMtime.
func (r Result) ExitCode(permissive bool) int {
	nothing := verifier.ExitOK
	if r.Mode == TrustMtime {
		nothing = verifier.ExitQuick
	}
	switch r.Worst() {
	case model.Fatal:
		return verifier.ExitFatal
	case model.Blocking:
		if !permissive {
			return verifier.ExitIncomplete
		}
	case "":
		if len(r.Files) == 0 && !permissive {
			return verifier.ExitIncomplete
		}
	}
	return nothing
}

// Verify runs the funnel of SPEC §7 over every file under custody, each read
// once, and gives again what an earlier run found and nothing repaired. It
// returns an error only when a write failed or ctx was cancelled.
func Verify(ctx context.Context, st *store.Store, run *store.Run, opts Options) (Result, error) {
	if opts.Workers < 1 {
		opts.Workers = 2
	}
	all, err := st.Files(ctx)
	if err != nil {
		return Result{Mode: opts.Mode}, err
	}
	open, err := st.OpenDiscrepancies(ctx)
	if err != nil {
		return Result{Mode: opts.Mode}, err
	}
	found := findings(open)
	var held []store.FileRecord
	res := Result{Mode: opts.Mode}
	for _, f := range all {
		if f.LeftOut {
			continue
		}
		switch f.Status {
		case model.StatusDone, model.StatusAdopted, model.StatusStale:
			held = append(held, f)
		case model.StatusSuperseded:
		default:
			res.NotDone++
		}
	}
	var dependents map[string]int
	if opts.Mode == Scrub {
		if dependents, err = st.Dependents(ctx); err != nil {
			return res, err
		}
	}
	modes := modesOf(held, found, dependents, opts)
	res.Files = make([]FileResult, len(held))
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(opts.Workers)
	for i, f := range held {
		guard.Go(g, func() error {
			out, err := verifyFile(gctx, st, run, f, found[f.ID], modes[i])
			res.Files[i] = out
			return err
		})
	}
	err = g.Wait()
	for i, f := range held {
		out := &res.Files[i]
		if out.Outcome != Unchanged && out.Outcome != Changed {
			continue
		}
		if f.LastVerifiedAt != "" && (res.Oldest == "" || f.LastVerifiedAt < res.Oldest) {
			res.Oldest = f.LastVerifiedAt
		}
		if opts.Mode == Scrub && out.Outcome == Changed {
			out.Reason += "; this scrub had no room for it, and the next one starts with it"
		}
	}
	if err != nil {
		var kept []FileResult
		for _, f := range res.Files {
			if f.Outcome != "" {
				kept = append(kept, f)
			}
		}
		res.Files = kept
		return res, err
	}
	return res, nil
}

func modesOf(held []store.FileRecord, found map[store.FileID][]store.OpenDiscrepancy, dependents map[string]int, opts Options) []Mode {
	modes := make([]Mode, len(held))
	if opts.Mode != Scrub {
		for i := range modes {
			modes[i] = opts.Mode
		}
		return modes
	}
	const (
		urgent = iota
		inTurn
		knownToFail
	)
	type candidate struct {
		index   int
		size    int64
		turn    int
		results int
		last    time.Time
	}
	now := time.Now()
	oldest := now
	var queue []candidate
	for i, f := range held {
		modes[i] = TrustMtime
		if f.Status == model.StatusStale {
			continue
		}
		if current, err := store.StatBaseline(f.Name); err == nil {
			turn := inTurn
			last, err := store.ParseTime(f.LastVerifiedAt)
			switch {
			case err != nil || last.After(now) || f.Baseline == nil || *f.Baseline != current:
				turn = urgent
			case len(failedBefore(found[f.ID])) > 0:
				turn = knownToFail
			case last.Before(oldest):
				oldest = last
			}
			queue = append(queue, candidate{index: i, size: current.Size, turn: turn, results: dependents[f.Root], last: last})
		}
	}
	for i, c := range queue {
		if c.turn == inTurn && now.Sub(c.last) < now.Sub(oldest)/2 {
			queue[i].results = 0
		}
	}
	slices.SortStableFunc(queue, func(a, b candidate) int {
		return cmp.Or(a.turn-b.turn, b.results-a.results, a.last.Compare(b.last))
	})
	room, first := opts.Ceiling, true
	for _, c := range queue {
		if !first && c.size > room {
			break
		}
		modes[c.index] = Deep
		file, err := openRegular(held[c.index].Name)
		if err != nil {
			continue
		}
		file.Close()
		room, first = room-c.size, false
	}
	return modes
}

const notReadAgain = "found by an earlier run and not read again: "

func verifyFile(ctx context.Context, st *store.Store, run *store.Run, f store.FileRecord, found []store.OpenDiscrepancy, mode Mode) (FileResult, error) {
	out := FileResult{ID: f.ID, Name: f.Name, Path: f.Path}
	if f.Status == model.StatusStale {
		out.Outcome, out.Severity, out.Reason = Stale, model.Fatal, notReadAgain+divergence(found)+"; "+repair(f)
		return out, nil
	}
	current, err := store.StatBaseline(f.Name)
	if err != nil {
		return unreadable(out, gone(f, err)), nil
	}
	unchanged := mode != Deep && f.Baseline != nil && *f.Baseline == current
	if failed := failedBefore(found); len(failed) > 0 && (unchanged || mode == TrustMtime) {
		out.Outcome, out.Severity, out.Failed = Invalid, failed[0].Severity, failed
		out.Reason = notReadAgain + "it fails " + failedIDs(failed) + "; colligo verify --deep reads it"
		return out, nil
	}
	if unchanged {
		out.Outcome = Unchanged
		out.Reason = "its stat equals the baseline of its last read, so it was not read"
		return out, nil
	}
	if mode == TrustMtime {
		out.Outcome, out.Severity, out.Reason = Changed, model.Blocking, changedReason(f.Baseline, current)
		return out, nil
	}
	stored, err := st.Facts(ctx, f.Root)
	if err != nil {
		return out, err
	}
	groups, size, err := st.Groups(ctx, f.ID)
	if err != nil {
		return out, err
	}
	reuse := f.Root != "" && facts.Reusable(stored)
	declared := declaredFormat(f)
	read, after, err := ReadOnce(ctx, f.Name, declared, reuse)
	out.BytesRead, out.Extracted = read.Size, !reuse
	switch {
	case ctx.Err() != nil:
		return out, ctx.Err()
	case errors.Is(err, ErrChanged):
		out.Outcome, out.Severity, out.Reason = Unreadable, model.Blocking, ErrChanged.Error()+"; nothing was recorded"
		return out, nil
	case err != nil:
		return unreadable(out, err.Error()), nil
	}
	if finding, diverging := Compare(f, groups, size, read); finding != nil {
		if err := run.MarkStale(ctx, f.ID, diverging, *finding); err != nil {
			return out, err
		}
		out.Outcome, out.Severity, out.Diverging = Stale, model.Fatal, diverging
		out.Reason = finding.Observed + "; it is now stale, and every result that used it is stale with it"
		return out, nil
	}
	full := read
	if reuse {
		full = facts.WithStored(read, stored)
	} else if err := run.SaveFacts(ctx, read); err != nil {
		return out, err
	}
	for _, a := range verifier.Evaluate(f.Name, full, expected(f.Expected), declared, true) {
		if a.Passed || a.Skipped || a.Severity.Rank() < model.Blocking.Rank() {
			continue
		}
		out.Failed = append(out.Failed, a)
		if a.Severity.Rank() > out.Severity.Rank() {
			out.Severity = a.Severity
		}
		if err := run.SaveFinding(ctx, f.ID, store.Finding{Field: a.ID, Declared: a.Declared, Observed: a.Observed}, a.Severity); err != nil {
			return out, err
		}
	}
	if len(out.Failed) > 0 {
		out.Outcome, out.Reason = Invalid, "its content is the one verified, but it fails "+failedIDs(out.Failed)
		return out, nil
	}
	if err := run.MarkVerified(ctx, f.ID, read.RootHex(), after); err != nil {
		return out, err
	}
	out.Outcome = Verified
	return out, nil
}

func divergence(found []store.OpenDiscrepancy) string {
	for _, d := range found {
		if d.Field == "groups_diverged" || d.Field == "root_mismatch" {
			return d.Observed
		}
	}
	return "it no longer matches what was verified"
}

func failedBefore(found []store.OpenDiscrepancy) []model.Assertion {
	var out []model.Assertion
	for _, d := range found {
		if d.Step == "verify" {
			out = append(out, model.Assertion{ID: d.Field, Severity: d.Severity, Declared: d.Declared, Observed: d.Observed})
		}
	}
	return out
}

func unreadable(out FileResult, reason string) FileResult {
	out.Outcome, out.Severity, out.Reason = Unreadable, model.Fatal, reason
	return out
}

func gone(f store.FileRecord, err error) string {
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Sprintf("it is gone: the study records it as %s, and no file is at its path", f.Status)
	}
	return "its stat failed: " + err.Error()
}

func changedReason(base *store.Baseline, now store.Baseline) string {
	if base == nil {
		return "it has no baseline: no read has verified it, and it was not read"
	}
	var what []string
	if base.Size != now.Size {
		what = append(what, "size")
	}
	if base.MTime != now.MTime {
		what = append(what, "modification time")
	}
	if base.Inode != now.Inode {
		what = append(what, "inode")
	}
	return "its " + strings.Join(what, " and ") + " changed since its last read, and it was not read"
}

func declaredFormat(f store.FileRecord) string {
	if f.Origin == store.OriginAdopted {
		return f.Format
	}
	container, content := format.FromName(f.Name)
	if container != format.ContainerNone {
		return container
	}
	return content
}

func expected(d store.Declared) verifier.Expected {
	exp := verifier.Expected{MD5: d.MD5, SHA256: d.SHA256, Reads: d.Reads, Bases: d.Bases}
	if d.Size > 0 {
		size := d.Size
		exp.Size = &size
	}
	return exp
}

// ErrChanged is a file that another program wrote while it was read.
var ErrChanged = errors.New("it changed during the read, so the read describes no single version of it")

func openRegular(name secret.Name) (*os.File, error) {
	info, err := fsaccess.Stat(name.Raw)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("it is not a regular file")
	}
	return fsaccess.Open(name.Raw)
}

// ReadOnce reads a file once, on one descriptor, and returns its facts and the
// baseline that read stands for. With reuse no extractor runs. A stat that
// differs before and after the read is ErrChanged.
func ReadOnce(ctx context.Context, name secret.Name, declared string, reuse bool) (facts.Result, store.Baseline, error) {
	file, err := openRegular(name)
	if err != nil {
		return facts.Result{}, store.Baseline{}, fmt.Errorf("cannot be opened: %w", err)
	}
	defer file.Close()
	before, err := file.Stat()
	if err != nil {
		return facts.Result{}, store.Baseline{}, fmt.Errorf("its stat failed: %w", err)
	}
	res, err := facts.Compute(ctx, file, facts.Options{Format: format.Uncompressed(declared), ComputeHashes: true, SkipExtractors: reuse})
	if err != nil {
		return res, store.Baseline{}, fmt.Errorf("the read failed: %w", err)
	}
	after, err := file.Stat()
	if err != nil {
		return res, store.Baseline{}, fmt.Errorf("its stat failed: %w", err)
	}
	baseline := store.BaselineOf(fsaccess.StampOf(after))
	if store.BaselineOf(fsaccess.StampOf(before)) != baseline || res.Size != after.Size() {
		return res, store.Baseline{}, ErrChanged
	}
	return res, baseline, nil
}

// Compare tells how a read differs from the content the study verified: the
// groups that diverge and the finding that says so, nil when nothing does.
func Compare(f store.FileRecord, groups []string, size int64, read facts.Result) (*store.Finding, []int) {
	verified := "downloaded"
	if f.Origin == store.OriginAdopted {
		verified = "adopted"
	}
	var diverging []int
	for g, cv := range groups {
		if g >= len(read.Groups) || cv != fmt.Sprintf("%x", read.Groups[g]) {
			diverging = append(diverging, g)
		}
	}
	switch {
	case read.Size != size:
		where := "the groups verified when it was " + verified + " still match, so bytes were added after them"
		if len(diverging) > 0 {
			where = facts.GroupList(diverging, len(groups)) + noLongerMatch(diverging, verified)
		}
		return &store.Finding{Field: "groups_diverged", Declared: fmt.Sprintf("%d bytes", size),
			Observed: fmt.Sprintf("its size is %d bytes instead of %d, and %s", read.Size, size, where)}, diverging
	case len(diverging) > 0:
		return &store.Finding{Field: "groups_diverged", Declared: "the chaining values of file_groups",
			Observed: facts.GroupList(diverging, len(groups)) + noLongerMatch(diverging, verified)}, diverging
	case f.Root != "" && read.RootHex() != f.Root:
		return &store.Finding{Field: "root_mismatch", Declared: f.Root, Observed: "its BLAKE3 root is " + read.RootHex() + ", not the root the study records"}, nil
	}
	return nil, nil
}

func noLongerMatch(groups []int, verified string) string {
	if len(groups) == 1 {
		return " no longer matches the chaining value verified when the file was " + verified
	}
	return " no longer match the chaining values verified when the file was " + verified
}

func failedIDs(as []model.Assertion) string {
	ids := make([]string, len(as))
	for i, a := range as {
		ids[i] = a.ID
	}
	return strings.Join(ids, ", ")
}
