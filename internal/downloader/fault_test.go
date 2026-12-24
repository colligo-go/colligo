package downloader

import (
	"bytes"
	"context"
	"errors"
	"io"
	"sync/atomic"
	"syscall"
	"testing"

	"github.com/colligo-go/colligo/internal/facts"
	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/model"
)

func writeAt(from int64) func(fsaccess.Op) bool {
	return func(op fsaccess.Op) bool { return op.Kind == fsaccess.OpWrite && onPart(op) && op.Offset >= from }
}

func once(match func(fsaccess.Op) bool, err error) func(fsaccess.Op) error {
	var fired atomic.Bool
	return func(op fsaccess.Op) error {
		if match(op) && fired.CompareAndSwap(false, true) {
			return err
		}
		return nil
	}
}

func TestENOSPCCommitsEverySyncedGroupBeforeTheError(t *testing.T) {
	r := newRig(t, largeContent())
	r.rule = once(writeAt(2*facts.GroupSize+1<<20), syscall.ENOSPC)
	_, err := r.get()
	var full *DiskSpaceError
	if !errors.As(err, &full) || !errors.Is(err, syscall.ENOSPC) || full.Severity() != model.Fatal {
		t.Fatalf("error %v", err)
	}
	r.mem.PowerLoss()
	st := r.durableState()
	if st.Status() != model.StatusDownloading || groupsVerified(st) != 2 || st.Validator != `"v1"` {
		t.Fatalf("state %s, %d groups, validator %q", st.Status(), groupsVerified(st), st.Validator)
	}
	r.expectDone(r.get())
	if ranges := r.origin.seenRanges(); ranges[len(ranges)-1] != "bytes=16777216-" {
		t.Fatalf("ranges %v", ranges)
	}
}

func TestENOSPCInTheFirstGroupStillSavesSizeAndValidator(t *testing.T) {
	r := newRig(t, largeContent())
	r.rule = once(writeAt(facts.GroupSize/2), syscall.ENOSPC)
	_, err := r.get()
	if !errors.Is(err, syscall.ENOSPC) {
		t.Fatalf("error %v", err)
	}
	r.mem.PowerLoss()
	st := r.durableState()
	if st.Size != int64(len(r.origin.content)) || st.Validator != `"v1"` || groupsVerified(st) != 0 {
		t.Fatalf("state %+v", st)
	}
}

func TestFailedFsyncEndsTheSessionAndItsGroupIsNeverVerified(t *testing.T) {
	r := newRig(t, largeContent())
	syncs := 0
	r.rule = func(op fsaccess.Op) error {
		if op.Kind == fsaccess.OpSync && onPart(op) {
			syncs++
			if syncs == 2 {
				return syscall.EIO
			}
		}
		return nil
	}
	_, err := r.get()
	var disk *DiskError
	if !errors.As(err, &disk) || disk.Op != "fsync" || !errors.Is(err, syscall.EIO) {
		t.Fatalf("error %v", err)
	}
	if syncs != 2 {
		t.Fatalf("the session went on after a failed fsync: %d fsyncs", syncs)
	}
	r.mem.PowerLoss()
	if st := r.durableState(); groupsVerified(st) != 1 {
		t.Fatalf("%d groups verified after the fsync of the second failed", groupsVerified(st))
	}
	r.rule = nil
	r.expectDone(r.get())
}

func TestFailedFsyncInTheFirstGroupStillSavesSizeAndValidator(t *testing.T) {
	r := newRig(t, largeContent())
	r.rule = once(func(op fsaccess.Op) bool { return op.Kind == fsaccess.OpSync && onPart(op) }, syscall.EIO)
	_, err := r.get()
	var disk *DiskError
	if !errors.As(err, &disk) || disk.Op != "fsync" {
		t.Fatalf("error %v", err)
	}
	r.mem.PowerLoss()
	st := r.durableState()
	if st.Size != int64(len(r.origin.content)) || st.Validator != `"v1"` || groupsVerified(st) != 0 {
		t.Fatalf("state %+v", st)
	}
	r.rule = nil
	r.expectDone(r.get())
}

func TestPartGoneWhileVerifyingSendsEveryGroupBackAndDownloadsAgain(t *testing.T) {
	r := newRig(t, largeContent())
	r.rule = func(op fsaccess.Op) error {
		if op.Kind == fsaccess.OpReplace {
			if st, err := r.journal().Load(context.Background()); err == nil && st.Status() == model.StatusVerifying {
				return fsaccess.ErrHalted
			}
		}
		return nil
	}
	_, _ = r.get()
	if st := r.durableState(); st.Status() != model.StatusVerifying {
		t.Fatalf("status %s", st.Status())
	}
	if err := r.mem.Remove(r.req.Name.WithSuffix(".part").Raw); err != nil {
		t.Fatal(err)
	}
	r.rule = nil
	r.expectDone(r.get())
	if st := r.durableState(); st.Attempts != 1 {
		t.Fatalf("attempts %d", st.Attempts)
	}
	if ranges := r.origin.seenRanges(); ranges[len(ranges)-1] != "bytes=0-" {
		t.Fatalf("ranges %v", ranges)
	}
}

func TestShortWriteWithoutAnErrorIsCaught(t *testing.T) {
	r := newRig(t, largeContent())
	r.rule = once(writeAt(3<<20), fsaccess.ErrShortWrite)
	_, err := r.get()
	if !errors.Is(err, io.ErrShortWrite) {
		t.Fatalf("error %v", err)
	}
	r.rule = nil
	r.expectDone(r.get())
}

func TestWriteErrorSavesTheSafeOffset(t *testing.T) {
	r := newRig(t, largeContent())
	r.rule = once(writeAt(facts.GroupSize+1<<20), syscall.EIO)
	_, err := r.get()
	var disk *DiskError
	if !errors.As(err, &disk) || disk.Op != "write" {
		t.Fatalf("error %v", err)
	}
	r.mem.PowerLoss()
	if st := r.durableState(); groupsVerified(st) != 1 {
		t.Fatalf("%d groups", groupsVerified(st))
	}
	r.expectDone(r.get())
}

func TestEachFailingDiskOperationEndsTheSessionAndAResumeFinishes(t *testing.T) {
	cases := map[string]func(fsaccess.Op) bool{
		"open the part":      func(op fsaccess.Op) bool { return op.Kind == fsaccess.OpOpenWrite && onPart(op) },
		"sync the directory": func(op fsaccess.Op) bool { return op.Kind == fsaccess.OpSyncDir && onPart(op) },
		"rename":             func(op fsaccess.Op) bool { return op.Kind == fsaccess.OpRename },
		"final sync":         func(op fsaccess.Op) bool { return op.Kind == fsaccess.OpSyncDir && op.Base == "reads.fastq" },
		"journal":            func(op fsaccess.Op) bool { return op.Kind == fsaccess.OpReplace },
	}
	for name, match := range cases {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, largeContent())
			r.rule = once(match, syscall.EIO)
			if _, err := r.get(); !errors.Is(err, syscall.EIO) {
				t.Fatalf("error %v", err)
			}
			r.expectDone(r.get())
		})
	}
}

func TestTruncateAndReadFailuresDuringTheReconciliation(t *testing.T) {
	for name, kind := range map[string]fsaccess.OpKind{"truncate": fsaccess.OpTruncate, "read": fsaccess.OpRead} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, largeContent())
			r.origin.cutAt[1] = facts.GroupSize + facts.GroupSize/2
			r.rule = once(func(op fsaccess.Op) bool { return op.Kind == kind && onPart(op) }, syscall.EIO)
			if _, err := r.get(); !errors.Is(err, syscall.EIO) {
				t.Fatalf("error %v", err)
			}
			r.rule = nil
			r.expectDone(r.get())
		})
	}
}

func TestReadFailureOfThePartWhileVerifyingIsReported(t *testing.T) {
	r := newRig(t, largeContent())
	r.origin.cutAt[1] = facts.GroupSize + facts.GroupSize/2
	reads := 0
	r.rule = func(op fsaccess.Op) error {
		if op.Kind == fsaccess.OpRead && onPart(op) {
			reads++
			if reads > 8 {
				return syscall.EIO
			}
		}
		return nil
	}
	_, err := r.get()
	var disk *DiskError
	if !errors.As(err, &disk) || disk.Op != "read" {
		t.Fatalf("error %v", err)
	}
	if st := r.durableState(); st.Status() != model.StatusVerifying {
		t.Fatalf("status %s", st.Status())
	}
	r.rule = nil
	r.expectDone(r.get())
}

func TestDamageToThePartBetweenRunsIsFoundByTheReconciliation(t *testing.T) {
	cases := map[string]struct {
		damage    func(r *rig)
		wantRange string
	}{
		"byte flipped in the first group": {func(r *rig) { r.mem.Damage(r.req.Name.WithSuffix(".part").Raw, 100) }, "bytes=0-"},
		"byte flipped in the second group": {func(r *rig) {
			r.mem.Damage(r.req.Name.WithSuffix(".part").Raw, facts.GroupSize+100)
		}, "bytes=8388608-"},
		"part shortened into the second group": {func(r *rig) {
			r.mem.Shorten(r.req.Name.WithSuffix(".part").Raw, facts.GroupSize+facts.GroupSize/2)
		}, "bytes=8388608-"},
		"part removed": {func(r *rig) { _ = r.mem.Remove(r.req.Name.WithSuffix(".part").Raw) }, "bytes=0-"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, largeContent())
			r.rule = once(writeAt(2*facts.GroupSize+1<<20), syscall.ENOSPC)
			if _, err := r.get(); !errors.Is(err, syscall.ENOSPC) {
				t.Fatalf("error %v", err)
			}
			if st := r.durableState(); groupsVerified(st) != 2 {
				t.Fatalf("%d groups before the damage", groupsVerified(st))
			}
			tc.damage(r)
			r.rule = nil
			r.expectDone(r.get())
			ranges := r.origin.seenRanges()
			if len(ranges) != 2 || ranges[1] != tc.wantRange {
				t.Fatalf("ranges %v, want the resume at %s", ranges, tc.wantRange)
			}
		})
	}
}

func TestWithdrawalIsDurableBeforeTheTruncation(t *testing.T) {
	r := newRig(t, largeContent())
	r.rule = once(writeAt(2*facts.GroupSize+1<<20), syscall.ENOSPC)
	if _, err := r.get(); !errors.Is(err, syscall.ENOSPC) {
		t.Fatal(err)
	}
	r.mem.Damage(r.req.Name.WithSuffix(".part").Raw, facts.GroupSize+100)
	var withdrawn bool
	r.rule = func(op fsaccess.Op) error {
		if op.Kind == fsaccess.OpTruncate && onPart(op) {
			st, err := r.journal().Load(context.Background())
			if err != nil {
				return err
			}
			withdrawn = groupsVerified(st) == 1
			return fsaccess.ErrHalted
		}
		return nil
	}
	_, _ = r.get()
	if !withdrawn {
		t.Fatal("the .part was truncated before the journal stopped claiming the damaged group")
	}
}

func TestUninterruptedPathNeverReadsThePartEvenWithFaultsElsewhere(t *testing.T) {
	r := newRig(t, smallContent())
	r.rule = once(func(op fsaccess.Op) bool { return op.Kind == fsaccess.OpReplace && op.Seq > 10 }, syscall.EIO)
	_, _ = r.get()
	r.rule = nil
	r.expectDone(r.get())
	final, _ := r.final()
	if !bytes.Equal(final, r.origin.content) {
		t.Fatal("content differs")
	}
}
