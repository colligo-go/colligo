package downloader

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/colligo-go/colligo/internal/facts"
	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/internal/fsfake"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/transport"
)

const several = 3

var fourGroupContent = sync.OnceValue(func() []byte { return fastqOf(3*facts.GroupSize/314, 23) })

func (r *rig) partReads() int {
	reads := 0
	for _, op := range r.faulty.Ops() {
		if op.Kind == fsfake.OpRead && onPart(op) {
			reads++
		}
	}
	return reads
}

func (r *rig) asked(prefix string) int {
	n := 0
	for _, seen := range r.origin.seenRanges() {
		if strings.HasPrefix(seen, prefix) {
			n++
		}
	}
	return n
}

func (r *rig) meet(connections int) {
	var arrived atomic.Int32
	together := make(chan struct{})
	r.origin.beforeServe = func(n int) {
		if n == 1 || n > 1+connections {
			return
		}
		if int(arrived.Add(1)) == connections {
			close(together)
		}
		select {
		case <-together:
		case <-time.After(10 * time.Second):
			r.t.Error("the connections of one file never ran side by side")
		}
	}
}

func TestOneFileArrivesOverSeveralConnectionsSideBySide(t *testing.T) {
	t.Parallel()
	r := newRig(t, fiveGroupContent())
	r.meet(several)
	res, err := r.get(WithConnections(several))
	r.expectDone(res, err)
	if res.Facts.MD5Hex() != md5Hex(r.origin.content) || res.Facts.Size != int64(len(r.origin.content)) {
		t.Fatalf("facts %s %d", res.Facts.MD5Hex(), res.Facts.Size)
	}
	ranges := r.origin.seenRanges()
	if ranges[0] != "bytes=0-8388607" {
		t.Fatalf("the first request %q does not ask for one group alone", ranges[0])
	}
	slices.Sort(ranges)
	if want := []string{"bytes=0-8388607", "bytes=16777216-25165823", "bytes=25165824-33554431", "bytes=33554432-" + lastByte(r.origin.content), "bytes=8388608-16777215"}; !slices.Equal(ranges, want) {
		t.Fatalf("ranges %v, want %v", ranges, want)
	}
	if served := r.origin.bytesServed(); served != int64(len(r.origin.content)) {
		t.Fatalf("the source served %d bytes for a file of %d", served, len(r.origin.content))
	}
	for i, sent := range r.origin.seenIfRanges() {
		if want := map[bool]string{true: "", false: `"v1"`}[i == 0]; sent != want {
			t.Fatalf("request %d went out under the validator %q, want %q", i+1, sent, want)
		}
	}
	st := r.durableState()
	if want := []model.Status{model.StatusQueued, model.StatusDownloading, model.StatusVerifying, model.StatusValidating, model.StatusDone}; !equalStatuses(statusesOf(st), want) || st.Attempts != 0 {
		t.Fatalf("events %v, attempts %d", statusesOf(st), st.Attempts)
	}
}

func lastByte(content []byte) string { return strconv.Itoa(len(content) - 1) }

func TestAFileOfOneGroupTakesOneConnectionAndOneRead(t *testing.T) {
	t.Parallel()
	r := newRig(t, smallContent())
	r.expectDone(r.get(WithConnections(several)))
	if ranges := r.origin.seenRanges(); len(ranges) != 1 || r.partReads() != 0 {
		t.Fatalf("ranges %v, %d reads of the .part", ranges, r.partReads())
	}
	for _, content := range [][]byte{smallContent(), nil} {
		r = newRig(t, content)
		r.req.Expected.MD5 = md5Hex([]byte("another file"))
		res, err := r.get(WithConnections(several), WithMaxAttempts(1))
		var differs *ChecksumError
		if res.Status != model.StatusAbandoned || !errors.As(err, &differs) {
			t.Fatalf("%d bytes: status %s, error %v", len(content), res.Status, err)
		}
	}
}

func TestWithoutADeclaredChecksumAFileWaitsForAValidatorBeforeItIsShared(t *testing.T) {
	t.Parallel()
	r := newRig(t, fourGroupContent())
	r.req.Expected.MD5 = ""
	r.origin.cutAt[1] = facts.GroupSize + 1000
	r.expectDone(r.get(WithConnections(several)))
	ranges := r.origin.seenRanges()
	if ranges[0] != "bytes=0-" || len(ranges) != 4 || r.asked("bytes=8388608-16777215") != 1 {
		t.Fatalf("ranges %v", ranges)
	}
	r = newRig(t, fourGroupContent())
	r.req.Expected.MD5, r.origin.etag = "", ""
	r.origin.cutAt[1] = facts.GroupSize + 1000
	r.expectDone(r.get(WithConnections(several)))
	if ranges := r.origin.seenRanges(); !slices.Equal(ranges, []string{"bytes=0-", "bytes=0-"}) {
		t.Fatalf("ranges %v: nothing tells that the slices are of one version", ranges)
	}
}

func TestAServerWithoutRangesSendsTheWholeFileOverOneConnection(t *testing.T) {
	t.Parallel()
	r := newRig(t, fourGroupContent())
	r.origin.ignoreRange = true
	r.expectDone(r.get(WithConnections(several)))
	if ranges := r.origin.seenRanges(); len(ranges) != 1 || r.partReads() != 0 {
		t.Fatalf("ranges %v, %d reads of the .part", ranges, r.partReads())
	}
}

func TestAServerWithoutRangesIsAskedAgainFromTheStartAfterACutInTheFirstGroup(t *testing.T) {
	t.Parallel()
	r := newRig(t, fourGroupContent())
	r.origin.ignoreRange = true
	r.origin.cutAt[1] = 1 << 20
	r.expectDone(r.get(WithConnections(several)))
	if ranges := r.origin.seenRanges(); !slices.Equal(ranges, []string{"bytes=0-8388607", "bytes=0-8388607"}) {
		t.Fatalf("ranges %v: a second connection was opened before the server showed that it serves ranges", ranges)
	}
}

func TestALostConnectionStopsNoOtherAndGoesOnFromWhereItStopped(t *testing.T) {
	t.Parallel()
	r := newRig(t, fourGroupContent())
	r.origin.cutFrom = cutOnce(2*facts.GroupSize, 1<<20)
	logger := &recordingLogger{}
	r.expectDone(r.get(WithConnections(several), WithLogger(logger)))
	st := r.durableState()
	if slices.Contains(statusesOf(st), model.StatusFailed) || st.Attempts != 0 {
		t.Fatalf("events %v: a lost connection ended the attempt", statusesOf(st))
	}
	if r.asked("bytes=16777216-") != 1 || r.asked("bytes=17825792-") != 1 {
		t.Fatalf("ranges %v: the lost connection did not go on from its byte", r.origin.seenRanges())
	}
	if served, want := r.origin.bytesServed(), int64(len(r.origin.content)); served != want {
		t.Fatalf("the source served %d bytes, want %d", served, want)
	}
	if !slices.Contains(r.clock.sleeps, time.Second) || !strings.Contains(logger.text(), "it goes on from where it stopped") {
		t.Fatalf("waits %v before the connection went on, log:\n%s", r.clock.sleeps, logger.text())
	}
}

func TestAFileArrivesThoughNoConnectionLastsAWholeGroup(t *testing.T) {
	t.Parallel()
	r := newRig(t, fourGroupContent())
	r.origin.cutFrom = func(int64) (int64, bool) { return 3 << 20, true }
	res, err := r.get(WithConnections(several), WithMaxAttempts(1))
	r.expectDone(res, err)
	if served, want := r.origin.bytesServed(), int64(len(r.origin.content)); served != want {
		t.Fatalf("the source served %d bytes for a file of %d", served, want)
	}
	if st := r.durableState(); slices.Contains(statusesOf(st), model.StatusFailed) {
		t.Fatalf("events %v", statusesOf(st))
	}
	if res.Facts.MD5Hex() != md5Hex(r.origin.content) {
		t.Fatalf("MD5 %s", res.Facts.MD5Hex())
	}
}

func TestAConnectionThatBringsNothingAsksAgainWhileAnotherIsAtWork(t *testing.T) {
	t.Parallel()
	r := newRig(t, fourGroupContent())
	var refused atomic.Int32
	served := make(chan struct{})
	r.origin.cutFrom = func(start int64) (int64, bool) {
		if start >= 2*facts.GroupSize {
			<-served
		}
		if start < facts.GroupSize || start >= 2*facts.GroupSize {
			return 0, false
		}
		if refused.Add(1) <= 10 {
			return minAdvance - 1, true
		}
		close(served)
		return 0, false
	}
	r.expectDone(r.get(WithConnections(several), WithMaxAttempts(0)))
	if st := r.durableState(); slices.Contains(statusesOf(st), model.StatusFailed) {
		t.Fatalf("events %v: one connection ended the attempt of the others", statusesOf(st))
	}
	if n := refused.Load(); n != 11 {
		t.Fatalf("the group was asked for %d times", n)
	}
	for _, wait := range []time.Duration{2 * time.Second, 4 * time.Second} {
		if !slices.Contains(r.clock.sleeps, wait) {
			t.Fatalf("waits %v: they do not grow while the connection brings nothing", r.clock.sleeps)
		}
	}
}

func TestAConnectionBackAtWorkKeepsTheAttemptOfAnother(t *testing.T) {
	t.Parallel()
	r := newRig(t, fourGroupContent())
	bothAsked, backAtWork, resumed := make(chan struct{}), make(chan struct{}), make(chan struct{})
	isBackAtWork, hasResumed := sync.OnceFunc(func() { close(backAtWork) }), sync.OnceFunc(func() { close(resumed) })
	t.Cleanup(hasResumed)
	var first, second atomic.Int32
	r.origin.cutFrom = func(start int64) (int64, bool) {
		switch start {
		case facts.GroupSize:
			<-bothAsked
			return 0, first.Add(1) == 1
		case 2 * facts.GroupSize:
			if second.Add(1) == 1 {
				close(bothAsked)
				<-backAtWork
				return 0, true
			}
			hasResumed()
		case 3 * facts.GroupSize:
			isBackAtWork()
			<-resumed
		}
		return 0, false
	}
	r.expectDone(r.get(WithConnections(2), WithMaxAttempts(0)))
	if st := r.durableState(); slices.Contains(statusesOf(st), model.StatusFailed) {
		t.Fatalf("events %v: the attempt ended while a connection was at work", statusesOf(st))
	}
}

func TestAConnectionTakesMoreGroupsAfterAQuickSlice(t *testing.T) {
	t.Parallel()
	r := newRig(t, fiveGroupContent())
	r.expectDone(r.get(WithConnections(2)))
	if ranges := r.origin.seenRanges(); len(ranges) != 4 {
		t.Fatalf("ranges %v: want the 5 groups in 4 requests, one of them for 2 groups", ranges)
	}
}

func TestAnAttemptEndsWhenNoConnectionBringsAnything(t *testing.T) {
	t.Parallel()
	for label, c := range map[string]struct {
		cut  func(start int64) (int64, bool)
		safe int64
	}{
		"the first group never comes": {func(start int64) (int64, bool) { return minAdvance - 1, start < facts.GroupSize }, 0},
		"one group never comes":       {func(start int64) (int64, bool) { return 0, start == facts.GroupSize }, facts.GroupSize},
		"nothing after the first":     {func(start int64) (int64, bool) { return 0, start >= facts.GroupSize }, facts.GroupSize},
	} {
		r := newRig(t, fourGroupContent())
		r.origin.cutFrom = c.cut
		res, err := r.get(WithConnections(several), WithMaxAttempts(2))
		var abandoned *AbandonedError
		if res.Status != model.StatusAbandoned || !errors.As(err, &abandoned) || abandoned.Attempts != 2 {
			t.Fatalf("%s: status %s, error %v", label, res.Status, err)
		}
		st := r.durableState()
		failed := 0
		for _, status := range statusesOf(st) {
			if status == model.StatusFailed {
				failed++
			}
		}
		if st.safeOffset() != c.safe || failed != 3 {
			t.Fatalf("%s: safe offset %d after %d attempts", label, st.safeOffset(), failed)
		}
		if n := r.asked("bytes=0-"); c.safe == 0 && (n != 3 || r.origin.requestCount() != 3) || c.safe > 0 && n != 1 {
			t.Fatalf("%s: the first group was asked for %d times in %d requests", label, n, r.origin.requestCount())
		}
		r.origin.stopCutting()
		r.expectDone(r.get(WithConnections(several)))
	}
}

func TestAFileSwappedBetweenTwoSlicesIsSuperseded(t *testing.T) {
	t.Parallel()
	r := newRig(t, fourGroupContent())
	other := bytes.Clone(r.origin.content)
	other[len(other)-10] ^= 1
	r.origin.beforeServe = func(n int) {
		if n == 3 {
			r.origin.replace(other, `"v2"`)
		}
	}
	res, err := r.get(WithConnections(several))
	var swapped *transport.SupersededError
	if res.Status != model.StatusSuperseded || !errors.As(err, &swapped) {
		t.Fatalf("status %s, error %v", res.Status, err)
	}
	if _, there := r.final(); there {
		t.Fatal("a file of two versions got its final name")
	}
}

func TestAFileSwappedInTheMiddleOfAGroupIsSuperseded(t *testing.T) {
	t.Parallel()
	r := newRig(t, fourGroupContent())
	cut := cutOnce(facts.GroupSize, 1<<20)
	r.origin.cutFrom = func(start int64) (int64, bool) {
		after, now := cut(start)
		if now {
			r.origin.replace(bytes.Clone(r.origin.content), `"v2"`)
		}
		return after, now
	}
	logger := &recordingLogger{}
	res, err := r.get(WithConnections(2), WithLogger(logger))
	var swapped *transport.SupersededError
	if res.Status != model.StatusSuperseded || !errors.As(err, &swapped) {
		t.Fatalf("status %s, error %v", res.Status, err)
	}
	if n := strings.Count(logger.text(), "a connection was lost"); n > 1 {
		t.Fatalf("%d connections went on, want at most the one that was cut:\n%s", n, logger.text())
	}
}

func TestSlicesOfTwoVersionsAreCaughtByTheChecksum(t *testing.T) {
	t.Parallel()
	r := newRig(t, fourGroupContent())
	r.origin.etag = ""
	other := bytes.Clone(r.origin.content)
	for at := facts.GroupSize + 1000; at < len(other); at += facts.GroupSize {
		other[at] ^= 1
	}
	r.origin.beforeServe = func(n int) {
		if n == 3 {
			r.origin.replace(other, "")
		}
	}
	res, err := r.get(WithConnections(several), WithMaxAttempts(1))
	var differs *ChecksumError
	if res.Status != model.StatusAbandoned || !errors.As(err, &differs) {
		t.Fatalf("status %s, error %v", res.Status, err)
	}
	if _, there := r.final(); there || groupsVerified(r.durableState()) != 0 {
		t.Fatalf("final name %t, %d groups still claimed", there, groupsVerified(r.durableState()))
	}
}

func TestAFailedFsyncStopsTheCommitsOfEveryConnection(t *testing.T) {
	t.Parallel()
	r := newRig(t, fiveGroupContent())
	r.meet(several)
	var syncs, written atomic.Int32
	r.rule = func(op fsfake.Op) error {
		if !onPart(op) {
			return nil
		}
		if op.Kind == fsfake.OpWrite && op.Offset >= facts.GroupSize && (op.Offset+int64(op.Len))%facts.GroupSize == 0 {
			written.Add(1)
		}
		if op.Kind != fsfake.OpSync || syncs.Add(1) != 2 {
			return nil
		}
		for limit := time.Now().Add(10 * time.Second); written.Load() < several && time.Now().Before(limit); {
			time.Sleep(time.Millisecond)
		}
		return syscall.EIO
	}
	_, err := r.get(WithConnections(several))
	var disk *DiskError
	if !errors.As(err, &disk) || disk.Op != "fsync" {
		t.Fatalf("error %v", err)
	}
	if written.Load() < several {
		t.Fatalf("only %d connections had a whole group when the fsync failed", written.Load())
	}
	if n := syncs.Load(); n != 2 {
		t.Fatalf("%d fsyncs: a group was synced after one failed", n)
	}
	r.mem.PowerLoss()
	if n := groupsVerified(r.durableState()); n != 1 {
		t.Fatalf("%d groups verified after the fsync of the second failed", n)
	}
	r.rule = nil
	r.expectDone(r.get(WithConnections(several)))
}

func TestAFailedFsyncEndsTheSessionEvenAfterAnotherConnectionFailed(t *testing.T) {
	t.Parallel()
	r := newRig(t, fiveGroupContent())
	syncing, stopped := make(chan struct{}), make(chan struct{})
	base := r.server.Config.Handler
	r.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch asked := req.Header.Get("Range"); {
		case strings.HasPrefix(asked, "bytes=8388608-"):
			<-syncing
			http.NotFound(w, req)
		case strings.HasPrefix(asked, "bytes=16777216-"):
			<-req.Context().Done()
			close(stopped)
		default:
			base.ServeHTTP(w, req)
		}
	})
	var syncs atomic.Int32
	r.rule = func(op fsfake.Op) error {
		if op.Kind != fsfake.OpSync || !onPart(op) || syncs.Add(1) != 2 {
			return nil
		}
		close(syncing)
		<-stopped
		return syscall.EIO
	}
	res, err := r.get(WithConnections(several))
	var disk *DiskError
	if !errors.As(err, &disk) || disk.Op != "fsync" || res.Status != model.StatusDownloading {
		t.Fatalf("status %s, error %v", res.Status, err)
	}
}

func TestAFailureOfThisMachineOnOneConnectionEndsTheSessionAndKeepsTheGroupsOfTheOthers(t *testing.T) {
	t.Parallel()
	var commits atomic.Int32
	for label, c := range map[string]struct {
		rule func(fsfake.Op) error
		is   func(error) bool
	}{
		"a full disk":         {once(writeAt(2*facts.GroupSize+1<<20), syscall.ENOSPC), func(err error) bool { return errors.Is(err, syscall.ENOSPC) }},
		"a write that fails":  {once(writeAt(2*facts.GroupSize+1<<20), syscall.EIO), isA[*DiskError]},
		"a commit that fails": {once(func(op fsfake.Op) bool { return op.Kind == fsfake.OpReplace && commits.Add(1) == 4 }, syscall.EIO), isA[*JournalError]},
	} {
		r := newRig(t, fourGroupContent())
		r.rule = c.rule
		if _, err := r.get(WithConnections(several)); !c.is(err) {
			t.Fatalf("%s: error %v", label, err)
		}
		r.mem.PowerLoss()
		checkModelInvariants(t, r, label)
		if st := r.durableState(); st.Status() != model.StatusDownloading || !st.verified(0) || st.Validator != `"v1"` {
			t.Fatalf("%s: status %s, %d groups, validator %q", label, st.Status(), groupsVerified(st), st.Validator)
		}
		r.rule = nil
		r.expectDone(r.get(WithConnections(several)))
	}
}

func TestTooLittleSpaceStopsEveryConnection(t *testing.T) {
	t.Parallel()
	r := newRig(t, fourGroupContent())
	guard := NewSpaceGuard(r.mem, r.req.Name, int64(len(r.origin.content)), nil)
	guard.every = facts.GroupSize
	r.rule = func(op fsfake.Op) error {
		if writeAt(facts.GroupSize)(op) {
			r.mem.SetSpace(fsaccess.Space{Free: 1 << 20, Total: 1 << 40})
		}
		return nil
	}
	logger := &recordingLogger{}
	_, err := r.get(WithConnections(several), WithSpaceGuard(guard), WithLogger(logger))
	if !isA[*LowSpaceError](err) || strings.Contains(logger.text(), "a connection was lost") {
		t.Fatalf("error %v, log:\n%s", err, logger.text())
	}
	if st := r.durableState(); st.Status() != model.StatusDownloading || !st.verified(0) || st.allVerified() {
		t.Fatalf("status %s with %d groups", st.Status(), groupsVerified(st))
	}
	r.mem.SetSpace(fsaccess.Space{Free: 1 << 40, Total: 1 << 40})
	r.rule = nil
	r.expectDone(r.get(WithConnections(several)))
}

func isA[E error](err error) bool {
	var target E
	return errors.As(err, &target)
}

func TestAFileGoneBetweenTwoSlicesIsNotAskedForAgain(t *testing.T) {
	t.Parallel()
	r := newRig(t, fourGroupContent())
	r.origin.status[3] = http.StatusNotFound
	res, err := r.get(WithConnections(several))
	if res.Status != model.StatusFailed || !isA[*transport.NotFoundError](err) || r.origin.requestCount() > 1+several {
		t.Fatalf("status %s after %d requests, error %v", res.Status, r.origin.requestCount(), err)
	}
}

func TestAnHTMLPageIsRefusedBeforeASecondConnection(t *testing.T) {
	t.Parallel()
	page := append([]byte("<!DOCTYPE html><html><body>please log in</body></html>\n"), bytes.Repeat([]byte("x"), 3*facts.GroupSize)...)
	for _, firstPiece := range []int{len(page), 1} {
		r := newRig(t, page)
		var requests atomic.Int32
		r.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			requests.Add(1)
			w.Header().Set("Content-Range", "bytes 0-8388607/"+strconv.Itoa(len(page)))
			w.WriteHeader(http.StatusPartialContent)
			group := page[:facts.GroupSize]
			w.Write(group[:min(firstPiece, len(group))])
			w.(http.Flusher).Flush()
			time.Sleep(20 * time.Millisecond)
			w.Write(group[min(firstPiece, len(group)):])
		})
		_, err := r.get(WithConnections(several))
		var magic *MagicError
		if !errors.As(err, &magic) || requests.Load() != 1 {
			t.Fatalf("error %v after %d requests, the first piece had %d bytes", err, requests.Load(), firstPiece)
		}
	}
}

func TestACancelledDownloadLeavesNoConnectionWriting(t *testing.T) {
	t.Parallel()
	r := newRig(t, fourGroupContent())
	ctx, cancel := context.WithCancel(context.Background())
	r.rule = func(op fsfake.Op) error {
		if writeAt(2*facts.GroupSize + 1<<20)(op) {
			cancel()
		}
		return nil
	}
	logger := &recordingLogger{}
	_, err := r.downloader(WithConnections(several), WithLogger(logger)).Get(ctx, r.req, NewStateFile(r.faulty, r.journalName()))
	if !errors.Is(err, context.Canceled) || strings.Contains(logger.text(), "a connection was lost") {
		t.Fatalf("error %v, log:\n%s", err, logger.text())
	}
	before := len(r.faulty.Ops())
	time.Sleep(50 * time.Millisecond)
	if after := len(r.faulty.Ops()); after != before {
		t.Fatalf("%d operations on the disk after Get returned", after-before)
	}
	checkModelInvariants(t, r, "cancelled")
	r.rule = nil
	r.expectDone(r.get(WithConnections(several)))
}

func TestTheConnectionsOfAFileStayInsideTheLimitOfTheDomain(t *testing.T) {
	t.Parallel()
	r := newRig(t, fourGroupContent())
	a := newTestAIMD(t, r.clock, WithDefaultCeiling(2))
	earlier, _, _ := a.TryAcquire(r.client().Domain(r.req.URL))
	growOnce(r.clock, earlier, 1<<20)
	earlier.Release(false)
	var inFlight, peak atomic.Int32
	base := r.server.Config.Handler
	r.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		now := inFlight.Add(1)
		for old := peak.Load(); now > old && !peak.CompareAndSwap(old, now); old = peak.Load() {
		}
		first := strings.HasPrefix(req.Header.Get("Range"), "bytes=0-")
		for deadline := time.Now().Add(5 * time.Second); !first && peak.Load() < 2 && time.Now().Before(deadline); {
			time.Sleep(time.Millisecond)
		}
		time.Sleep(20 * time.Millisecond)
		inFlight.Add(-1)
		base.ServeHTTP(w, req)
	})
	r.expectDone(r.get(WithConnections(4), WithAIMD(a)))
	if p := peak.Load(); p != 2 {
		t.Fatalf("%d requests at once under a limit of 2", p)
	}
}

func TestAFileEndsWhileItsOtherConnectionsWaitForTheDomain(t *testing.T) {
	t.Parallel()
	r := newRig(t, fourGroupContent())
	a := newTestAIMD(t, r.clock, WithDefaultCeiling(2))
	domain := r.client().Domain(r.req.URL)
	another, _, _ := a.TryAcquire(domain)
	growOnce(r.clock, another, 1<<20)
	r.rule = func(op fsfake.Op) error {
		if writeAt(3 * facts.GroupSize)(op) {
			a.Observe(transport.Signal{Domain: domain, Kind: transport.Throttled})
		}
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	r.expectDone(r.downloader(WithConnections(several), WithAIMD(a)).Get(ctx, r.req, NewStateFile(r.faulty, r.journalName())))
	if got := a.Connections(domain); got != 1 {
		t.Fatalf("%d connections allowed: the others were not left waiting", got)
	}
	if st := r.durableState(); slices.Contains(statusesOf(st), model.StatusFailed) {
		t.Fatalf("events %v: the end of the wait was taken for a failure", statusesOf(st))
	}
}

func TestEachConnectionTakesTheFirstGroupsNobodyHas(t *testing.T) {
	s := &session{state: State{Size: 10*facts.GroupSize - 5, Groups: make([]string, 10)}, taken: make([]bool, 10)}
	s.state.Groups[0], s.state.Groups[4] = "verified", "verified"
	expect := func(groups int, from, to int64) {
		t.Helper()
		if w := s.take(nil, groups); w == nil || w.off != from*facts.GroupSize || w.end != min(to*facts.GroupSize, s.state.Size) || w.group != int(from) {
			t.Fatalf("took %+v, want groups %d to %d", w, from, to)
		}
	}
	expect(1, 1, 2)
	expect(4, 2, 4)
	expect(2, 5, 7)
	if !s.anyGroup(s.free) {
		t.Fatal("groups 7 to 9 are free")
	}
	expect(8, 7, 10)
	if s.anyGroup(s.free) || !s.anyGroup(s.pending) || s.take(nil, 1) != nil {
		t.Fatal("every group is taken, and most are not verified yet")
	}
	for g := range s.state.Groups {
		s.state.Groups[g] = "verified"
	}
	if s.anyGroup(s.pending) {
		t.Fatal("every group is verified")
	}
}

func TestASliceGrowsWhileItIsQuickAndShrinksWhenItIsSlow(t *testing.T) {
	for _, c := range []struct {
		groups int
		took   time.Duration
		want   int
	}{
		{1, 0, 2}, {2, sliceTarget/2 - 1, 4}, {4, time.Second, 8}, {8, time.Second, 8},
		{4, sliceTarget / 2, 4}, {4, sliceTarget, 4},
		{8, sliceTarget + 1, 4}, {2, time.Hour, 1}, {1, time.Hour, 1},
	} {
		if got := nextSlice(c.groups, c.took); got != c.want {
			t.Errorf("%d groups in %s: %d next, want %d", c.groups, c.took, got, c.want)
		}
	}
}
