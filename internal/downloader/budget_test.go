package downloader

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/colligo-go/colligo/internal/facts"
	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/model"
)

var (
	fiveOnce   sync.Once
	fiveGroups []byte
)

func fiveGroupContent() []byte {
	fiveOnce.Do(func() {
		fiveGroups = fastqOf(9*facts.GroupSize/2/330, 17)
	})
	return fiveGroups
}

func statusesOf(st State) []model.Status {
	var out []model.Status
	for _, e := range st.Events {
		out = append(out, e.To)
	}
	return out
}

func TestCutsThatEachVerifyAGroupNeverAbandonTheFile(t *testing.T) {
	r := newRig(t, fiveGroupContent())
	if groups := facts.GroupCount(int64(len(r.origin.content))); groups != 5 {
		t.Fatalf("%d groups", groups)
	}
	for n := 1; n <= 4; n++ {
		r.origin.cutAt[n] = facts.GroupSize + 1000
	}
	r.expectDone(r.get())
	ranges := r.origin.seenRanges()
	if len(ranges) != 5 || ranges[4] != "bytes=33554432-" {
		t.Fatalf("ranges %v", ranges)
	}
	st := r.durableState()
	if st.Attempts != 1 {
		t.Fatalf("attempts %d: each cut moved the safe offset, so the count starts again", st.Attempts)
	}
	failures := 0
	for _, s := range statusesOf(st) {
		if s == model.StatusFailed {
			failures++
		}
	}
	if failures != 4 {
		t.Fatalf("events %v", statusesOf(st))
	}
}

func TestCutsThatVerifyNoGroupStillAbandonTheFile(t *testing.T) {
	r := newRig(t, largeContent())
	for n := 1; n <= 10; n++ {
		r.origin.cutAt[n] = facts.GroupSize / 2
	}
	res, err := r.get(WithMaxAttempts(2))
	var abandoned *AbandonedError
	if !errors.As(err, &abandoned) || res.Status != model.StatusAbandoned || abandoned.Attempts != 2 {
		t.Fatalf("status %s error %v", res.Status, err)
	}
	if n := r.origin.requestCount(); n != 3 {
		t.Fatalf("%d requests for 2 attempts after the first", n)
	}
}

func TestNewGetResumesAnAbandonedFileWithoutFetchingItsGroupsAgain(t *testing.T) {
	r := newRig(t, largeContent())
	r.origin.cutAt[1] = facts.GroupSize + facts.GroupSize/2
	r.origin.cutAt[2] = facts.GroupSize / 2
	res, err := r.get(WithMaxAttempts(1))
	var abandoned *AbandonedError
	if res.Status != model.StatusAbandoned || !errors.As(err, &abandoned) {
		t.Fatalf("status %s error %v", res.Status, err)
	}
	if !strings.Contains(err.Error(), "in a row that verified no new data") {
		t.Fatalf("message %q", err)
	}
	servedBefore := r.origin.bytesServed()
	r.expectDone(r.get(WithMaxAttempts(1)))
	ranges := r.origin.seenRanges()
	if len(ranges) != 3 || ranges[2] != "bytes=8388608-" {
		t.Fatalf("ranges %v", ranges)
	}
	if served := r.origin.bytesServed() - servedBefore; served != int64(len(r.origin.content))-facts.GroupSize {
		t.Fatalf("the resumed download fetched %d bytes", served)
	}
	st := r.durableState()
	var revived bool
	for _, e := range st.Events {
		revived = revived || (e.From == model.StatusAbandoned && e.To == model.StatusRetrying)
	}
	if !revived || st.Attempts != 0 {
		t.Fatalf("events %v, attempts %d", statusesOf(st), st.Attempts)
	}
}

func TestAbandonedInThisCallIsNotRevivedInTheSameCall(t *testing.T) {
	r := newRig(t, smallContent())
	for n := 1; n <= 10; n++ {
		r.origin.status[n] = 503
	}
	res, _ := r.get(WithMaxAttempts(0))
	if res.Status != model.StatusAbandoned || r.origin.requestCount() != 1 {
		t.Fatalf("status %s after %d requests", res.Status, r.origin.requestCount())
	}
}

func TestDoneIsReadAgainAndNeverFetchedAgain(t *testing.T) {
	r := newRig(t, largeContent())
	r.expectDone(r.get())
	requests := r.origin.requestCount()
	res, err := r.get()
	if err != nil || res.Status != model.StatusDone {
		t.Fatalf("status %s error %v", res.Status, err)
	}
	if r.origin.requestCount() != requests {
		t.Fatal("a file already done was requested again")
	}
	if res.Facts.Size != int64(len(r.origin.content)) || res.Facts.MD5Hex() != md5Hex(r.origin.content) {
		t.Fatalf("facts of the second run: %d bytes, %s", res.Facts.Size, res.Facts.MD5Hex())
	}
	reads := int64(0)
	for _, op := range r.faulty.Ops() {
		if op.Kind == fsaccess.OpRead && op.Base == "reads.fastq" {
			reads += int64(op.Len)
		}
	}
	if reads != int64(len(r.origin.content)) {
		t.Fatalf("the second run read %d bytes of the final file, not all of it once", reads)
	}
}

func TestDoneWhoseBytesChangedIsARecheckError(t *testing.T) {
	r := newRig(t, largeContent())
	r.expectDone(r.get())
	before := r.durableState()
	if !r.mem.Damage(r.req.Name.Raw, facts.GroupSize+100) {
		t.Fatal("cannot damage the final file")
	}
	res, err := r.get()
	var recheck *RecheckError
	if !errors.As(err, &recheck) || recheck.Severity() != model.Fatal || res.Status != model.StatusDone {
		t.Fatalf("status %s error %v", res.Status, err)
	}
	if !strings.Contains(err.Error(), "no longer matches the groups") || !strings.Contains(err.Error(), "(group 1 of 3)") || !strings.Contains(err.Error(), "MD5") {
		t.Fatalf("message %q", err)
	}
	if recheck.Change == "" || !slices.Equal(recheck.Diverging, []int{1}) {
		t.Fatalf("change %q in the groups %v", recheck.Change, recheck.Diverging)
	}
	if got := r.durableState(); len(got.Events) != len(before.Events) {
		t.Fatalf("the journal changed: %v", statusesOf(got))
	}

	shorter := newRig(t, largeContent())
	shorter.expectDone(shorter.get())
	shorter.mem.Shorten(shorter.req.Name.Raw, int64(len(shorter.origin.content))-10)
	if _, err := shorter.get(); !errors.As(err, &recheck) || !strings.Contains(err.Error(), "size changed") {
		t.Fatalf("shortened: %v", err)
	}
}

func TestDoneWhoseFileChangesDuringTheReadIsNotJudged(t *testing.T) {
	r := newRig(t, smallContent())
	r.expectDone(r.get())
	var once sync.Once
	r.rule = func(op fsaccess.Op) error {
		if op.Kind == fsaccess.OpRead && op.Base == "reads.fastq" {
			once.Do(func() {
				f, err := r.mem.OpenWrite(r.req.Name.Raw)
				if err != nil {
					t.Error(err)
					return
				}
				defer f.Close()
				if _, err := f.WriteAt(r.origin.content[:1], 0); err != nil {
					t.Error(err)
				}
			})
		}
		return nil
	}
	res, err := r.get()
	var disk *DiskError
	if !errors.As(err, &disk) || !strings.Contains(err.Error(), "changed while it was read") || res.Facts.Size != 0 {
		t.Fatalf("facts of %d bytes, error %v", res.Facts.Size, err)
	}
}

func TestDoneWhoseFileIsGoneIsDownloadedAgainUnderANewJournal(t *testing.T) {
	r := newRig(t, smallContent())
	r.expectDone(r.get())
	if err := r.mem.Remove(r.req.Name.Raw); err != nil {
		t.Fatal(err)
	}
	r.expectDone(r.get())
	if n := r.origin.requestCount(); n != 2 {
		t.Fatalf("%d requests", n)
	}
	want := []model.Status{model.StatusQueued, model.StatusDownloading, model.StatusVerifying, model.StatusValidating, model.StatusDone}
	if got := statusesOf(r.durableState()); !equalStatuses(got, want) {
		t.Fatalf("events %v: the journal of the lost file was kept", got)
	}
}

func (r *rig) markStale() {
	r.t.Helper()
	st, err := r.durableState().transition(model.StatusStale, time.Unix(0, 0))
	if err != nil {
		r.t.Fatal(err)
	}
	if err := r.journal().Commit(context.Background(), st, Durable); err != nil {
		r.t.Fatal(err)
	}
}

func TestStaleIsNeverRepairedWhileTheFileIsThere(t *testing.T) {
	r := newRig(t, largeContent())
	r.expectDone(r.get())
	if !r.mem.Damage(r.req.Name.Raw, facts.GroupSize+100) {
		t.Fatal("cannot damage the final file")
	}
	damaged, _ := r.final()
	damaged = append([]byte(nil), damaged...)
	r.markStale()
	before := r.durableState()
	requests := r.origin.requestCount()
	res, err := r.get()
	var stale *StaleError
	if !errors.As(err, &stale) || stale.Severity() != model.Fatal || res.Status != model.StatusStale {
		t.Fatalf("status %s error %v", res.Status, err)
	}
	if r.origin.requestCount() != requests {
		t.Fatal("a stale file was requested")
	}
	if got, _ := r.final(); !bytes.Equal(got, damaged) {
		t.Fatal("the stale file changed")
	}
	if _, there := r.part(); there {
		t.Fatal("a .part was written for a stale file")
	}
	if got := r.durableState(); len(got.Events) != len(before.Events) {
		t.Fatalf("the journal changed: %v", statusesOf(got))
	}
	for _, op := range r.faulty.Ops() {
		if op.Kind == fsaccess.OpRead && op.Base == "reads.fastq" {
			t.Fatal("a stale file was read: there is nothing to check it against until it is downloaded again")
		}
	}
}

func TestStaleWhoseFileWasRemovedIsDownloadedAgainUnderANewJournal(t *testing.T) {
	r := newRig(t, smallContent())
	r.expectDone(r.get())
	r.markStale()
	if err := r.mem.Remove(r.req.Name.Raw); err != nil {
		t.Fatal(err)
	}
	r.expectDone(r.get())
	want := []model.Status{model.StatusQueued, model.StatusDownloading, model.StatusVerifying, model.StatusValidating, model.StatusDone}
	if got := statusesOf(r.durableState()); !equalStatuses(got, want) {
		t.Fatalf("events %v", got)
	}
}
