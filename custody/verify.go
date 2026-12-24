// Package custody is the heavy door's account of what the study holds:
// verify runs the funnel of SPEC §7 over the done files of a study, and
// status derives the custody state of each file from what the store holds
// (RELIABILITY.md §3). Neither keeps a custody column: the state is a
// function of the status, the last read that passed, the baseline and the
// window.
package custody

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"strings"

	"golang.org/x/sync/errgroup"

	"github.com/colligo-go/colligo/facts"
	"github.com/colligo-go/colligo/format"
	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
	"github.com/colligo-go/colligo/store"
	"github.com/colligo-go/colligo/verifier"
)

// Mode says what the stat gate decides. Gated reads every file whose stat
// differs from its baseline, or that has none. Deep reads every file.
// TrustMtime reads nothing: it only compares the stat, so it never
// produces Verified.
type Mode int

const (
	Gated Mode = iota
	Deep
	TrustMtime
)

func (m Mode) String() string {
	switch m {
	case Deep:
		return "deep"
	case TrustMtime:
		return "trust-mtime"
	}
	return "gated"
}

// Outcome is what verify did with one done file.
type Outcome string

const (
	// Verified: read in this run, and every check passed.
	Verified Outcome = "verified"
	// Unchanged: its stat equals the baseline of its last read, so it was
	// not read. A stat is not a verification.
	Unchanged Outcome = "unchanged"
	// Changed: under TrustMtime, a stat that differs from the baseline, or
	// no baseline; the file was not read.
	Changed Outcome = "changed"
	// Stale: read, and its groups or its root no longer match what was
	// verified: the file went from done to stale.
	Stale Outcome = "stale"
	// Invalid: read, the content is the one verified, but a check against
	// the declaration failed.
	Invalid Outcome = "invalid"
	// Unreadable: gone, not readable, or changed during the read.
	Unreadable Outcome = "unreadable"
)

// Outcomes are every outcome, in the order a report counts them.
var Outcomes = []Outcome{Verified, Unchanged, Changed, Stale, Invalid, Unreadable}

// Options of a verify. Workers is the number of files read at the same
// time ([verify] workers, 2 by default).
type Options struct {
	Mode    Mode
	Workers int
}

// FileResult is the outcome of one file. Diverging lists the groups whose
// chaining value no longer matches, Failed the checks that failed. Read is
// the number of bytes read; Extracted says the read ran the format
// extractors, because no facts of their current version were kept for the
// root, rather than reusing the facts kept.
type FileResult struct {
	ID        store.FileID
	Name      secret.Name
	Path      secret.Name
	Outcome   Outcome
	Severity  model.Severity
	Reason    string
	Diverging []int
	Failed    []model.Assertion
	Read      int64
	Extracted bool
}

// Result of a verify. NotDone counts the files of the study that are not
// done, which verify does not read.
type Result struct {
	Mode    Mode
	Files   []FileResult
	NotDone int
}

// Counts is how many files ended with each outcome.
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

// ExitCode follows RELIABILITY.md §1: 2 when anything is fatal, 3 when
// anything is blocking or the study has no done file (0 with permissive),
// and otherwise 0, or 5 under TrustMtime, which read no content.
// Permissive lowers blocking to 5 under TrustMtime, never to 0.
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

// Verify runs the funnel of SPEC §7 over every done file of the study, at
// most opts.Workers at a time. Each file goes through the stat gate; a
// file it lets through is read once, its chaining values compared with
// file_groups and its root with blake3_root, its facts reused by the root
// or, for a newer extractor, taken in the same read, and its assertions
// evaluated against its declaration. Only a read that passed updates
// last_verified_at and the baseline; groups that diverge take the file
// from done to stale. It returns an error only when the run cannot go on:
// a write failed, or ctx was cancelled.
func Verify(ctx context.Context, st *store.Store, run *store.Run, opts Options) (Result, error) {
	if opts.Workers < 1 {
		opts.Workers = 2
	}
	all, err := st.Files(ctx)
	if err != nil {
		return Result{Mode: opts.Mode}, err
	}
	var done []store.FileRecord
	res := Result{Mode: opts.Mode}
	for _, f := range all {
		switch f.Status {
		case model.StatusDone:
			done = append(done, f)
		case model.StatusSuperseded:
		default:
			res.NotDone++
		}
	}
	res.Files = make([]FileResult, len(done))
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(opts.Workers)
	for i, f := range done {
		g.Go(func() error {
			out, err := verifyFile(gctx, st, run, f, opts.Mode)
			res.Files[i] = out
			return err
		})
	}
	if err := g.Wait(); err != nil {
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

func verifyFile(ctx context.Context, st *store.Store, run *store.Run, f store.FileRecord, mode Mode) (FileResult, error) {
	out := FileResult{ID: f.ID, Name: f.Name, Path: f.Path}
	current, err := store.StatBaseline(f.Name)
	if err != nil {
		return unreadable(out, gone(err)), nil
	}
	if mode != Deep && f.Baseline != nil && *f.Baseline == current {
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
	declared := declaredFormat(f.Name)
	read, after, err := readOnce(ctx, f.Name, declared, reuse)
	out.Read, out.Extracted = read.Size, !reuse
	switch {
	case ctx.Err() != nil:
		return out, ctx.Err()
	case errors.Is(err, errChanged):
		out.Outcome, out.Severity, out.Reason = Unreadable, model.Blocking, "it changed during the read, so the read describes no single version of it; nothing was recorded"
		return out, nil
	case err != nil:
		return unreadable(out, err.Error()), nil
	}
	if finding, diverging := integrity(f.Root, groups, size, read); finding != nil {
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

func unreadable(out FileResult, reason string) FileResult {
	out.Outcome, out.Severity, out.Reason = Unreadable, model.Fatal, reason
	return out
}

func gone(err error) string {
	if errors.Is(err, fs.ErrNotExist) {
		return "it is gone: the study records it as done, and no file is at its path"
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

func declaredFormat(name secret.Name) string {
	container, content := format.FromName(name)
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

var errChanged = errors.New("changed during the read")

func readOnce(ctx context.Context, name secret.Name, declared string, reuse bool) (facts.Result, store.Baseline, error) {
	file, err := fsaccess.Open(name.Raw)
	if err != nil {
		return facts.Result{}, store.Baseline{}, fmt.Errorf("cannot be opened: %w", err)
	}
	defer file.Close()
	before, err := file.Stat()
	if err != nil {
		return facts.Result{}, store.Baseline{}, fmt.Errorf("its stat failed: %w", err)
	}
	content := ""
	if v, ok := format.Lookup(declared); ok && !v.Compressed() {
		content = declared
	}
	res, err := facts.Compute(ctx, file, facts.Options{Format: content, Hashes: true, SkipExtractors: reuse})
	if err != nil {
		return res, store.Baseline{}, fmt.Errorf("the read failed: %w", err)
	}
	after, err := file.Stat()
	if err != nil {
		return res, store.Baseline{}, fmt.Errorf("its stat failed: %w", err)
	}
	baseline := store.BaselineOf(fsaccess.StampOf(after))
	if store.BaselineOf(fsaccess.StampOf(before)) != baseline || res.Size != after.Size() {
		return res, store.Baseline{}, errChanged
	}
	return res, baseline, nil
}

func integrity(root string, groups []string, size int64, read facts.Result) (*store.Finding, []int) {
	var diverging []int
	for g, cv := range groups {
		if g >= len(read.Groups) || cv != fmt.Sprintf("%x", read.Groups[g]) {
			diverging = append(diverging, g)
		}
	}
	switch {
	case read.Size != size:
		where := "the groups verified when it was downloaded still match, so bytes were added after them"
		if len(diverging) > 0 {
			where = store.GroupList(diverging, len(groups)) + noLongerMatch(diverging)
		}
		return &store.Finding{Field: "groups_diverged", Declared: fmt.Sprintf("%d bytes", size),
			Observed: fmt.Sprintf("its size is %d bytes instead of %d, and %s", read.Size, size, where)}, diverging
	case len(diverging) > 0:
		return &store.Finding{Field: "groups_diverged", Declared: "the chaining values of file_groups",
			Observed: store.GroupList(diverging, len(groups)) + noLongerMatch(diverging)}, diverging
	case root != "" && read.RootHex() != root:
		return &store.Finding{Field: "root_mismatch", Declared: root, Observed: "its BLAKE3 root is " + read.RootHex() + ", not the root the study records"}, nil
	}
	return nil, nil
}

func noLongerMatch(groups []int) string {
	if len(groups) == 1 {
		return " no longer matches the chaining value verified when the file was downloaded"
	}
	return " no longer match the chaining values verified when the file was downloaded"
}

func failedIDs(as []model.Assertion) string {
	ids := make([]string, len(as))
	for i, a := range as {
		ids[i] = a.ID
	}
	return strings.Join(ids, ", ")
}
