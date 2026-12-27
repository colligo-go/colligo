package verifier

import (
	"context"
	"errors"
	"io"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/colligo-go/colligo/internal/diagnoses"
	"github.com/colligo-go/colligo/internal/facts"
	"github.com/colligo-go/colligo/internal/format"
	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/internal/guard"
	"github.com/colligo-go/colligo/internal/identity"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
)

type Options struct {
	Format        string
	Expected      Expected
	StructureOnly bool
	// Identity, when set, names a FASTA or a GTF by its content in the same
	// read, in the Identity of its report.
	Identity *identity.Table
	// Unread accepts a file of no format colligo reads, when its name does
	// not promise one: only its hashes are taken.
	Unread bool
	// Quick reads the magic bytes, the tail and a sample of the start. Its
	// result is never verified.
	Quick bool
	Jobs  int
	// Progress, when set, counts the bytes read. It never changes what is read.
	Progress *Progress
}

const defaultJobs = 2

func newReport(name secret.Name, passStatus string) *FileReport {
	return &FileReport{Name: name, passStatus: passStatus}
}

// CheckFile returns an error only for cancellation: every other failure
// becomes an assertion.
func CheckFile(ctx context.Context, name secret.Name, opts Options) (*FileReport, error) {
	if opts.Quick {
		return checkQuick(ctx, name, opts)
	}
	pass := StatusVerified
	if opts.StructureOnly {
		pass = StatusValid
	}
	rep := newReport(name, pass)
	f, err := fsaccess.Open(name.Raw)
	if err != nil {
		return unreadable(rep, err), nil
	}
	defer f.Close()
	return checkSource(ctx, rep, countingSource{readSource: f, progress: opts.Progress}, opts)
}

func checkSource(ctx context.Context, rep *FileReport, f readSource, opts Options) (*FileReport, error) {
	res, err := readOnce(ctx, rep.Name, f, facts.Options{Format: format.Uncompressed(opts.Format), ComputeHashes: !opts.StructureOnly, ComputeBSDSum: opts.Expected.BSDSum != "", Identify: opts.Identity != nil})
	var changed *changedError
	switch {
	case err != nil && ctx.Err() != nil:
		return nil, ctx.Err()
	case errors.As(err, &changed):
		rep.Result = res
		rep.Container, rep.Content, rep.Size = res.Container, res.Content, res.Size
		rep.Assertions = append(
			[]model.Assertion{newAssertion(diagnoses.ChangedDuringRead, false, diagnoses.Values{Declared: "unchanged", Observed: changed.observed})},
			skipped(evaluatedIDs(), diagnoses.ChangedDuringRead)...)
		rep.finalize()
		return rep, nil
	case err != nil:
		return unreadable(rep, err), nil
	}
	return reportFromFacts(rep, res, opts.Expected, opts), nil
}

func reportFromFacts(rep *FileReport, res facts.Result, exp Expected, opts Options) *FileReport {
	rep.Result = res
	rep.Container, rep.Content, rep.Size = res.Container, res.Content, res.Size
	if opts.StructureOnly {
		exp = Expected{}
	}
	if !opts.StructureOnly {
		rep.BLAKE3, rep.MD5, rep.SHA256 = res.RootHex(), res.MD5Hex(), res.SHA256Hex()
	}
	if opts.Identity != nil {
		rep.Identity = resolveIdentity(&Identification{Name: rep.Name, Content: res.Content, Size: res.Size}, res, *opts.Identity)
	}
	declared := opts.Format
	if opts.Unread && declared == "" {
		declared = unreadContent(rep.Name, res)
	}
	rep.Assertions = Evaluate(rep.Name, res, exp, declared, !opts.StructureOnly)
	if exp.Lock != nil {
		rep.Assertions = append(rep.Assertions, lockedFields(*exp.Lock, LockEntry(rep.Name, res, rep.Identity), failedAtOrAbove(rep.Assertions, model.Blocking))...)
	}
	rep.publishCounts()
	rep.finalize()
	return rep
}

func evaluatedIDs() []string {
	var ids []string
	for _, id := range AssertionIDs() {
		switch id {
		case diagnoses.ReadFailed, diagnoses.ChangedDuringRead,
			diagnoses.PairCount, diagnoses.PairIDs, diagnoses.PairOrder, diagnoses.PairSameReads, diagnoses.PairSameMate, diagnoses.PairMissing, diagnoses.MateCollapsed,
			diagnoses.SheetRemotePath, diagnoses.SheetSharedFile, diagnoses.SheetDuplicateRow, diagnoses.SheetMatesSwapped,
			diagnoses.LockMismatch, diagnoses.LockFieldMismatch,
			diagnoses.SourceStatus, diagnoses.SourceArchived, diagnoses.SourceRunReplaced, diagnoses.SourceRunsSetAside, diagnoses.SourceAccessionUnlisted,
			diagnoses.SourceFileMissing, diagnoses.SourceFileUnlisted, diagnoses.SourceFileAmbiguous,
			diagnoses.ReadCountUnexplained, diagnoses.LayoutMismatch, diagnoses.SourceRowRejected, diagnoses.SourceFieldEmpty, diagnoses.SourceRunFailed, diagnoses.LibraryMismatch,
			diagnoses.BarcodeReadMissing, diagnoses.ChemistryMismatch,
			diagnoses.InputPartial, diagnoses.InputSRA, diagnoses.InputAlignment, diagnoses.InputArchive:
		default:
			ids = append(ids, id)
		}
	}
	return ids
}

func unreadable(rep *FileReport, err error) *FileReport {
	rep.Status = StatusUnreadable
	rep.Assertions = []model.Assertion{newAssertion(diagnoses.ReadFailed, false, diagnoses.Values{Detail: err.Error()})}
	return rep
}

func checkFiles(ctx context.Context, names []secret.Name, opts Options, expected []Expected) ([]*FileReport, error) {
	jobs := opts.Jobs
	if jobs <= 0 {
		jobs = defaultJobs
	}
	reports := make([]*FileReport, len(names))
	if !opts.Quick {
		opts.Progress.Expect(names)
	}
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(jobs)
	for i, name := range names {
		fileOpts := opts
		if expected != nil {
			fileOpts.Expected = expected[i]
		}
		guard.Go(g, func() error {
			rep, err := CheckFile(gctx, name, fileOpts)
			reports[i] = rep
			return err
		})
	}
	if err := g.Wait(); err != nil {
		return nil, err
	}
	return reports, nil
}

func CheckAll(ctx context.Context, names []secret.Name, opts Options) (report Report, err error) {
	start := time.Now()
	defer func() { report.Elapsed = time.Since(start) }()
	reports, err := checkFiles(ctx, names, opts, nil)
	if err != nil {
		return Report{}, err
	}
	if !opts.StructureOnly && !opts.Quick {
		EvaluatePairs(reports)
	}
	return Report{Files: reports, Quick: opts.Quick}, nil
}

const quickSample = 64 << 10

func checkQuick(ctx context.Context, name secret.Name, opts Options) (*FileReport, error) {
	rep := newReport(name, StatusQuick)
	f, err := fsaccess.Open(name.Raw)
	if err != nil {
		return unreadable(rep, err), nil
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return unreadable(rep, err), nil
	}
	head := make([]byte, min(info.Size(), quickSample))
	if _, err := io.ReadFull(f, head); err != nil {
		return unreadable(rep, err), nil
	}
	res := facts.Result{Size: info.Size()}
	res.Container, res.Content = format.Sniff(head)
	if opts.Format != "" {
		if v, ok := format.Lookup(opts.Format); ok && !v.Compressed() && res.Content != format.ContentHTML {
			res.Content = opts.Format
		}
	}
	if res.Container == format.ContainerBgzf && info.Size() >= 28 {
		tail := make([]byte, min(info.Size(), format.BGZFMaxBlock))
		if _, err := f.ReadAt(tail, info.Size()-int64(len(tail))); err != nil {
			return unreadable(rep, err), nil
		}
		res.Facts = append(res.Facts, bgzfTailFact(tail))
	}
	if _, _, binaryInput := commonMistake(res.Content); res.Container == format.ContainerNone && res.Content != format.ContentHTML && !binaryInput && info.Size() > 0 {
		tail := make([]byte, min(info.Size(), quickSample))
		if _, err := f.ReadAt(tail, info.Size()-int64(len(tail))); err != nil {
			return unreadable(rep, err), nil
		}
		res.Facts = append(res.Facts, textTailFact(res.Content, tail))
	}
	rep.Result = res
	rep.Container, rep.Content, rep.Size = res.Container, res.Content, res.Size
	rep.Assertions = Evaluate(rep.Name, res, Expected{}, opts.Format, false)
	rep.finalize()
	return rep, ctx.Err()
}
