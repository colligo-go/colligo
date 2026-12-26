package downloader

import (
	"bytes"
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/colligo-go/colligo/internal/diagnoses"
	"github.com/colligo-go/colligo/internal/facts"
	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/internal/fsfake"
	"github.com/colligo-go/colligo/internal/verifier"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
	"github.com/colligo-go/colligo/transport"
)

func TestFreshDownloadReachesDoneReadingTheFileOnce(t *testing.T) {
	r := newRig(t, largeContent())
	res, err := r.get()
	r.expectDone(res, err)
	if res.Facts.MD5Hex() != md5Hex(r.origin.content) || res.Facts.Size != int64(len(r.origin.content)) {
		t.Fatalf("facts %s %d", res.Facts.MD5Hex(), res.Facts.Size)
	}
	if served := r.origin.bytesServed(); served != int64(len(r.origin.content)) {
		t.Fatalf("the source served %d bytes for a file of %d", served, len(r.origin.content))
	}
	for _, op := range r.faulty.Ops() {
		if op.Kind == fsfake.OpRead && onPart(op) {
			t.Fatalf("the uninterrupted download read its .part back: %+v", op)
		}
	}
	if got := r.origin.seenRanges(); len(got) != 1 || got[0] != "bytes=0-" {
		t.Fatalf("ranges %v", got)
	}
	st := r.durableState()
	if st.Validator != `"v1"` || st.Size != int64(len(r.origin.content)) || groupsVerified(st) != 3 {
		t.Fatalf("state %+v", st)
	}
	var statuses []model.Status
	for _, e := range st.Events {
		statuses = append(statuses, e.To)
	}
	want := []model.Status{model.StatusQueued, model.StatusDownloading, model.StatusVerifying, model.StatusValidating, model.StatusDone}
	if !equalStatuses(statuses, want) {
		t.Fatalf("events %v", statuses)
	}
}

func equalStatuses(a, b []model.Status) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestEveryGroupIsOnDiskBeforeItIsVerified(t *testing.T) {
	r := newRig(t, largeContent())
	r.expectDone(r.get())
	var dirSynced bool
	var lastSync, lastWrite int
	verified := 0
	for i, op := range r.faulty.Ops() {
		switch {
		case op.Kind == fsfake.OpSyncDir && onPart(op):
			dirSynced = true
		case op.Kind == fsfake.OpWrite && onPart(op):
			lastWrite = i
		case op.Kind == fsfake.OpSync && onPart(op):
			lastSync = i
		case op.Kind == fsfake.OpReplace:
			verified++
			if verified < 3 {
				continue
			}
			if !dirSynced {
				t.Fatalf("op %d: a commit before the directory of the .part was synced", i)
			}
			if lastSync < lastWrite {
				t.Fatalf("op %d: a commit after a write that no fsync covered", i)
			}
		}
	}
}

func TestSmallFileIsOneLoneGroup(t *testing.T) {
	r := newRig(t, smallContent())
	res, err := r.get()
	r.expectDone(res, err)
	st := r.durableState()
	if len(st.Groups) != 1 || st.Groups[0] != res.Facts.RootHex() {
		t.Fatalf("groups %v root %s", st.Groups, res.Facts.RootHex())
	}
}

func TestEmptyFileIsDone(t *testing.T) {
	r := newRig(t, nil)
	r.req.Format = ""
	r.req.Name = secret.NewName("/study/empty.fastq")
	res, err := r.get()
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != model.StatusDone && res.Status != model.StatusInvalid {
		t.Fatalf("status %s", res.Status)
	}
	if st := r.durableState(); len(st.Groups) != 1 || !st.verified(0) {
		t.Fatalf("state %+v", st)
	}
}

func TestCutBodyResumesFromTheSafePointWithIfRange(t *testing.T) {
	r := newRig(t, largeContent())
	r.origin.cutAt[1] = facts.GroupSize + facts.GroupSize/2
	r.expectDone(r.get())
	ranges := r.origin.seenRanges()
	if len(ranges) != 2 || ranges[1] != "bytes=8388608-" {
		t.Fatalf("ranges %v", ranges)
	}
	if ifRange := r.origin.seenIfRanges(); ifRange[1] != `"v1"` {
		t.Fatalf("if-range %v", ifRange)
	}
	st := r.durableState()
	if st.Attempts != 1 {
		t.Fatalf("attempts %d", st.Attempts)
	}
	var sawFailed bool
	for _, e := range st.Events {
		sawFailed = sawFailed || e.To == model.StatusFailed
	}
	if !sawFailed {
		t.Fatalf("events %+v", st.Events)
	}
	reads := 0
	for _, op := range r.faulty.Ops() {
		if op.Kind == fsfake.OpRead && onPart(op) {
			reads++
		}
	}
	if reads == 0 {
		t.Fatal("a resumed download never read the .part to feed MD5 and the extractors")
	}
}

func TestResetBeforeAnyByteIsRetried(t *testing.T) {
	r := newRig(t, smallContent())
	r.origin.cutAt[1] = 0
	r.expectDone(r.get())
	if ranges := r.origin.seenRanges(); len(ranges) != 2 || ranges[1] != "bytes=0-" {
		t.Fatalf("ranges %v", ranges)
	}
	if sleeps := r.clock.sleeps; len(sleeps) == 0 {
		t.Fatal("no wait before the retry")
	}
}

func TestRangeIgnoredOnResumeAbandonsAtOnceAndNeverCutsThePart(t *testing.T) {
	r := newRig(t, largeContent())
	r.origin.cutAt[1] = facts.GroupSize + facts.GroupSize/2
	r.origin.ignoreRange = true
	for run := 1; run <= 2; run++ {
		res, err := r.get()
		var unsupported *transport.RangeUnsupportedError
		var abandoned *AbandonedError
		if res.Status != model.StatusAbandoned || !errors.As(err, &abandoned) || !errors.As(err, &unsupported) {
			t.Fatalf("run %d: status %s, error %v", run, res.Status, err)
		}
		if !strings.Contains(err.Error(), "abandoned, the bytes already verified are kept") {
			t.Fatalf("run %d: message %q", run, err)
		}
		st := r.durableState()
		if st.Status() != model.StatusAbandoned || groupsVerified(st) != 1 {
			t.Fatalf("run %d: state %s, %d groups", run, st.Status(), groupsVerified(st))
		}
		part, _ := r.part()
		if int64(len(part)) != facts.GroupSize {
			t.Fatalf("run %d: the .part holds %d bytes after the refused answer", run, len(part))
		}
		if ranges := r.origin.seenRanges(); len(ranges) != run+1 {
			t.Fatalf("run %d: requests %v: a server that does not resume was asked again in the same run", run, ranges)
		}
	}
}

func TestAbandonedDownloadNamesTheFailureOfAnEarlierRun(t *testing.T) {
	r := newRig(t, largeContent())
	r.origin.cutAt[1] = facts.GroupSize + facts.GroupSize/2
	r.origin.ignoreRange = true
	var res Result
	var err error
	for run := 0; run < 6 && res.Status != model.StatusAbandoned; run++ {
		res, err = r.get()
	}
	var abandoned *AbandonedError
	if res.Status != model.StatusAbandoned || !errors.As(err, &abandoned) {
		t.Fatalf("status %s error %v", res.Status, err)
	}
	if !strings.Contains(err.Error(), "ignored the range") {
		t.Fatalf("the abandoned download does not name its last failure: %v", err)
	}
	if got := (&AbandonedError{Name: r.req.Name, Attempts: 3}).Error(); got != "/study/reads.fastq: abandoned after 3 attempts in a row that verified no new data" {
		t.Fatalf("message %q", got)
	}
}

func TestPreconditionFailedOnResumeIsSuperseded(t *testing.T) {
	r := newRig(t, largeContent())
	r.origin.cutAt[1] = facts.GroupSize + 10
	r.origin.status[2] = 412
	res, err := r.get()
	var swapped *transport.SupersededError
	if !errors.As(err, &swapped) || res.Status != model.StatusSuperseded {
		t.Fatalf("status %s error %v", res.Status, err)
	}
	if r.durableState().Status() != model.StatusSuperseded {
		t.Fatal("superseded was not committed")
	}
	if _, ok := r.final(); ok {
		t.Fatal("a superseded file got its final name")
	}
}

func TestNewValidatorOnResumeIsSupersededAndNothingIsWritten(t *testing.T) {
	r := newRig(t, largeContent())
	r.origin.cutAt[1] = facts.GroupSize + 10
	changed := append([]byte(nil), largeContent()...)
	changed[len(changed)-2] = 'A'
	r.origin.beforeServe = func(n int) {
		if n == 2 {
			r.origin.replace(changed, `"v2"`)
		}
	}
	res, err := r.get()
	var swapped *transport.SupersededError
	if !errors.As(err, &swapped) || res.Status != model.StatusSuperseded {
		t.Fatalf("status %s error %v", res.Status, err)
	}
	part, _ := r.part()
	if int64(len(part)) != facts.GroupSize {
		t.Fatalf("the .part holds %d bytes", len(part))
	}
	if why := r.durableState().LastError; !strings.Contains(why, "the source replaced the file") {
		t.Fatalf("the journal gives as the reason %q", why)
	}
	again, err := r.get()
	if again.Status != model.StatusSuperseded || err != nil {
		t.Fatalf("a superseded file was downloaded again: %s %v", again.Status, err)
	}
}

func TestSizeChangedUnderTheSameValidatorIsSuperseded(t *testing.T) {
	r := newRig(t, largeContent())
	r.origin.cutAt[1] = facts.GroupSize + 10
	r.origin.beforeServe = func(n int) {
		if n == 2 {
			r.origin.replace(append(append([]byte(nil), largeContent()...), largeContent()[:330]...), `"v1"`)
		}
	}
	res, err := r.get()
	var resized *SizeChangedError
	if !errors.As(err, &resized) || res.Status != model.StatusSuperseded {
		t.Fatalf("status %s error %v", res.Status, err)
	}
}

func TestServedSizeOtherThanTheDeclaredOneFailsBeforeAnyByteAndIsAskedForAgain(t *testing.T) {
	r := newRig(t, smallContent())
	served := int64(len(r.origin.content))
	declared := served + 313
	r.req.Expected.Size = &declared
	res, err := r.get()
	var size *DeclaredSizeError
	if !errors.As(err, &size) || size.Declared != declared || size.Served != served || size.Severity() != model.Blocking {
		t.Fatalf("error %v", err)
	}
	if res.Status != model.StatusFailed || r.durableState().Status() != model.StatusFailed {
		t.Fatalf("status %s, journal %s", res.Status, r.durableState().Status())
	}
	if part, _ := r.part(); len(part) != 0 {
		t.Fatalf("%d bytes were written to the .part", len(part))
	}
	if n := r.origin.requestCount(); n != 1 {
		t.Fatalf("%d requests for a file the source does not describe", n)
	}
	r.req.Expected.Size = &served
	r.expectDone(r.get())
}

func TestThrottlingIsRetriedUntilDone(t *testing.T) {
	r := newRig(t, smallContent())
	r.origin.status[1] = 429
	r.origin.status[2] = 503
	r.origin.retryAfter = "2"
	r.expectDone(r.get())
	if st := r.durableState(); st.Attempts != 2 {
		t.Fatalf("attempts %d", st.Attempts)
	}
}

func TestAttemptsRunOutIntoAbandoned(t *testing.T) {
	r := newRig(t, smallContent())
	for n := 1; n <= 10; n++ {
		r.origin.status[n] = 503
	}
	res, err := r.get(WithMaxAttempts(2))
	var abandoned *AbandonedError
	if !errors.As(err, &abandoned) || res.Status != model.StatusAbandoned || abandoned.Attempts != 2 {
		t.Fatalf("status %s error %v", res.Status, err)
	}
	var exhausted *transport.RetryExhaustedError
	if !errors.As(err, &exhausted) {
		t.Fatalf("the cause is lost: %v", err)
	}
	again, err := r.get(WithMaxAttempts(2))
	if again.Status != model.StatusAbandoned || !errors.As(err, &abandoned) {
		t.Fatalf("again %s %v", again.Status, err)
	}
	if n := r.origin.requestCount(); n != 6 {
		t.Fatalf("%d requests: the second call did not resume the abandoned file", n)
	}
}

func TestPermanentErrorsStopTheCall(t *testing.T) {
	for _, code := range []int{404, 403, 400} {
		r := newRig(t, smallContent())
		r.origin.status[1] = code
		res, err := r.get()
		if err == nil || res.Status != model.StatusFailed {
			t.Fatalf("%d: status %s error %v", code, res.Status, err)
		}
		if strings.Contains(err.Error(), "SENTINEL-QUERY") {
			t.Fatalf("%d: error leaks the query: %v", code, err)
		}
		r.expectDone(r.get())
	}
}

func TestARefusedAddressIsNotTriedAgain(t *testing.T) {
	for _, err := range []error{&transport.InsecureRedirectError{}, &transport.ForeignHostError{}} {
		if !permanent(err) {
			t.Errorf("%T: the same server answers the same redirect", err)
		}
	}
}

func TestMagicMismatchIsFatalAndKeepsThePart(t *testing.T) {
	r := newRig(t, smallContent())
	r.req.Format = "gzip"
	r.req.Name = secret.NewName("/study/reads.fastq.gz")
	_, err := r.get()
	var magic *MagicError
	if !errors.As(err, &magic) || magic.Severity() != model.Fatal || !strings.Contains(err.Error(), "expected gzip") {
		t.Fatalf("error %v", err)
	}
	if st := r.durableState(); st.Status() != model.StatusFailed || groupsVerified(st) != 0 {
		t.Fatalf("state %+v", st)
	}
	if part, ok := r.part(); !ok || !bytes.HasPrefix(r.origin.content, part[:4]) {
		t.Fatal("the .part was not kept for inspection")
	}
}

func TestHTMLPageIsRefusedWhateverTheDeclaredFormat(t *testing.T) {
	page := []byte("<!DOCTYPE html>\n<html><body>Service temporarily unavailable</body></html>\n")
	for _, declared := range []string{"", "gtf"} {
		r := newRig(t, page)
		r.req.Format = declared
		r.req.Expected = verifier.Expected{}
		_, err := r.get()
		var magic *MagicError
		if !errors.As(err, &magic) || !strings.Contains(err.Error(), "HTML") {
			t.Fatalf("%q: error %v", declared, err)
		}
	}
}

func TestFinalPathAlreadyThereIsNeverTouched(t *testing.T) {
	r := newRig(t, smallContent())
	r.mem.Put(r.req.Name.Raw, []byte("somebody else's file"))
	res, err := r.get()
	var exists *FinalExistsError
	if !errors.As(err, &exists) || res.Status != model.StatusPending || exists.Severity() != model.Blocking {
		t.Fatalf("status %s error %v", res.Status, err)
	}
	if got, _ := r.final(); string(got) != "somebody else's file" {
		t.Fatal("the existing file changed")
	}
	if r.origin.requestCount() != 0 {
		t.Fatal("a request was made for a file already in place")
	}
}

func TestAPartialFileOfAnotherProgramIsNeverCut(t *testing.T) {
	r := newRig(t, smallContent())
	foreign := bytes.Repeat([]byte("half of another download\n"), 100)
	part := r.req.Name.WithSuffix(".part")
	r.mem.Put(part.Raw, foreign)
	for _, run := range []string{"first run", "second run"} {
		res, err := r.get()
		var exists *PartExistsError
		if !errors.As(err, &exists) || res.Status != model.StatusQueued || exists.Severity() != model.Blocking {
			t.Fatalf("%s: status %s error %v", run, res.Status, err)
		}
	}
	if got, _ := r.part(); !bytes.Equal(got, foreign) {
		t.Fatalf("the partial file changed: %d bytes of %d", len(got), len(foreign))
	}
	if r.origin.requestCount() != 0 {
		t.Fatal("a request was made for a file that cannot be written")
	}
	if err := r.mem.Remove(part.Raw); err != nil {
		t.Fatal(err)
	}
	r.expectDone(r.get())
}

type spyJournal struct {
	Journal
	seen map[model.Status]Durability
}

func (j spyJournal) Commit(ctx context.Context, st State, d Durability) error {
	if _, again := j.seen[st.Status()]; !again {
		j.seen[st.Status()] = d
	}
	return j.Journal.Commit(ctx, st, d)
}

func TestAPartIsCreatedOnlyAfterADurableCommitSaysSo(t *testing.T) {
	r := newRig(t, smallContent())
	spy := spyJournal{Journal: r.journal(), seen: map[model.Status]Durability{}}
	r.expectDone(r.downloader().Get(context.Background(), r.req, spy))
	if d, ok := spy.seen[model.StatusDownloading]; !ok || d != Durable {
		t.Fatalf("the first commit of downloading was durable: %v (seen %v): after a power loss its own .part would look like another program's", d == Durable, ok)
	}
}

func TestFinalPathFilledDuringTheDownloadIsNeverOverwritten(t *testing.T) {
	r := newRig(t, smallContent())
	r.rule = func(op fsfake.Op) error {
		if op.Kind == fsfake.OpRename {
			if ok, _ := r.mem.Exists(r.req.Name.Raw); !ok {
				r.mem.Put(r.req.Name.Raw, []byte("arrived meanwhile"))
			}
		}
		return nil
	}
	res, err := r.get()
	var exists *FinalExistsError
	if !errors.As(err, &exists) || res.Status != model.StatusValidating {
		t.Fatalf("status %s error %v", res.Status, err)
	}
	if got, _ := r.final(); string(got) != "arrived meanwhile" {
		t.Fatal("the file at the final path was overwritten")
	}
	if part, ok := r.part(); !ok || !bytes.Equal(part, r.origin.content) {
		t.Fatal("the validated .part was lost")
	}

	r.rule = nil
	res, err = r.get()
	if !errors.As(err, &exists) || res.Status != model.StatusValidating {
		t.Fatalf("second run: status %s error %v", res.Status, err)
	}
	if got, _ := r.final(); string(got) != "arrived meanwhile" {
		t.Fatal("the second run changed the file at the final path")
	}
	if st := r.durableState(); !st.allVerified() {
		t.Fatal("the second run took the other file for the download and withdrew its groups")
	}
}

func TestDownloadOnTheRealDiskReachesDoneAndNeverReplacesAFile(t *testing.T) {
	r := newRig(t, smallContent())
	dir := t.TempDir()
	d, err := New(r.client())
	if err != nil {
		t.Fatal(err)
	}
	req := r.req
	req.Name = secret.NewName(dir + "/reads.fastq")
	res, err := d.Get(context.Background(), req, NewStateFile(fsaccess.OS{}, StateFileFor(req.Name)))
	if err != nil || res.Status != model.StatusDone {
		t.Fatalf("status %s error %v", res.Status, err)
	}
	if got, err := os.ReadFile(dir + "/reads.fastq"); err != nil || !bytes.Equal(got, r.origin.content) {
		t.Fatalf("final file: %v", err)
	}
	if _, err := os.Stat(dir + "/reads.fastq.part"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the .part remains: %v", err)
	}

	taken := r.req
	taken.Name = secret.NewName(dir + "/taken.fastq")
	if err := os.WriteFile(dir+"/taken.fastq", []byte("somebody else's file"), 0o644); err != nil {
		t.Fatal(err)
	}
	before := r.origin.requestCount()
	_, err = d.Get(context.Background(), taken, NewStateFile(fsaccess.OS{}, StateFileFor(taken.Name)))
	var exists *FinalExistsError
	if !errors.As(err, &exists) {
		t.Fatalf("error %v", err)
	}
	if got, _ := os.ReadFile(dir + "/taken.fastq"); string(got) != "somebody else's file" {
		t.Fatal("the file already at the final path changed")
	}
	if r.origin.requestCount() != before {
		t.Fatal("a request was made for a file already in place")
	}
}

func TestChecksumMismatchSendsEveryGroupBackAndEndsAbandoned(t *testing.T) {
	for algorithm, expected := range map[string]verifier.Expected{"MD5": {MD5: strings.Repeat("0", 32)}, "SHA-256": {SHA256: strings.Repeat("0", 64)}, "BSD sum": {BSDSum: "00000 1"}} {
		r := newRig(t, largeContent())
		r.req.Expected = expected
		res, err := r.get(WithMaxAttempts(1))
		var abandoned *AbandonedError
		var checksum *ChecksumError
		if !errors.As(err, &abandoned) || !errors.As(err, &checksum) || res.Status != model.StatusAbandoned || checksum.Algorithm != algorithm {
			t.Fatalf("%s: status %s error %v", algorithm, res.Status, err)
		}
		if ranges := r.origin.seenRanges(); len(ranges) != 2 || ranges[1] != "bytes=0-" {
			t.Fatalf("%s: the retry did not start from byte 0: %v", algorithm, ranges)
		}
		if st := r.durableState(); groupsVerified(st) != 0 {
			t.Fatalf("%s: %d groups still verified after a checksum mismatch", algorithm, groupsVerified(st))
		}
		if _, ok := r.final(); ok {
			t.Fatalf("%s: a file that failed its checksum got its final name", algorithm)
		}
	}
}

func TestAFileWithTheBSDSumOfItsSourceIsDoneAndKeepsItAsAFact(t *testing.T) {
	r := newRig(t, largeContent())
	read, err := facts.Compute(context.Background(), bytes.NewReader(largeContent()), facts.Options{ComputeBSDSum: true})
	if err != nil {
		t.Fatal(err)
	}
	r.req.Expected = verifier.Expected{BSDSum: read.BSDSum()}
	for _, what := range []string{"downloaded", "read again"} {
		res, err := r.get()
		r.expectDone(res, err)
		if got := res.Facts.BSDSum(); got != read.BSDSum() {
			t.Errorf("%s: the facts have %q, and the source declares %q", what, got, read.BSDSum())
		}
	}
}

func TestInvalidContentNeverGetsItsFinalName(t *testing.T) {
	cut := smallContent()
	cut = cut[:len(cut)-40]
	r := newRig(t, cut)
	res, err := r.get()
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != model.StatusInvalid || r.durableState().Status() != model.StatusInvalid {
		t.Fatalf("status %s", res.Status)
	}
	if _, ok := r.final(); ok {
		t.Fatal("an invalid file got its final name")
	}
	if !failed(res.Assertions, diagnoses.StructureInvalid) {
		t.Fatalf("assertions %+v", res.Assertions)
	}
}

func TestInvalidFileIsReadAgainOnTheNextGetAndStaysInvalid(t *testing.T) {
	cut := smallContent()
	cut = cut[:len(cut)-40]
	r := newRig(t, cut)
	if res, err := r.get(); err != nil || res.Status != model.StatusInvalid {
		t.Fatalf("status %s, error %v", res.Status, err)
	}
	events := len(r.durableState().Events)
	requests := len(r.origin.seenRanges())
	res, err := r.get()
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != model.StatusInvalid || !failed(res.Assertions, diagnoses.StructureInvalid) || res.Facts.Size != int64(len(cut)) {
		t.Fatalf("status %s, %d bytes, assertions %+v", res.Status, res.Facts.Size, res.Assertions)
	}
	if n := len(r.origin.seenRanges()); n != requests {
		t.Fatalf("%d requests after the reread, %d before", n, requests)
	}
	if st := r.durableState(); len(st.Events) != events || st.Status() != model.StatusInvalid {
		t.Fatalf("journal %s with %d events, %d before", st.Status(), len(st.Events), events)
	}
	if _, ok := r.part(); !ok {
		t.Fatal("the .part of an invalid file is gone")
	}
}

func TestInvalidFileKeptOnlyUnderItsFinalNameIsReadThere(t *testing.T) {
	cut := smallContent()
	cut = cut[:len(cut)-40]
	r := newRig(t, cut)
	if res, err := r.get(); err != nil || res.Status != model.StatusInvalid {
		t.Fatalf("status %s, error %v", res.Status, err)
	}
	part := r.req.Name.WithSuffix(".part")
	kept, _ := r.mem.Content(part.Raw)
	r.mem.Put(r.req.Name.Raw, kept)
	if err := r.mem.Remove(part.Raw); err != nil {
		t.Fatal(err)
	}
	requests := len(r.origin.seenRanges())
	res, err := r.get()
	if err != nil || res.Status != model.StatusInvalid || !failed(res.Assertions, diagnoses.StructureInvalid) {
		t.Fatalf("status %s, error %v, assertions %+v", res.Status, err, res.Assertions)
	}
	if n := len(r.origin.seenRanges()); n != requests {
		t.Fatalf("%d requests, %d before", n, requests)
	}
}

func TestInvalidFileWithoutItsBytesIsDownloadedAgain(t *testing.T) {
	cut := smallContent()
	cut = cut[:len(cut)-40]
	r := newRig(t, cut)
	if res, err := r.get(); err != nil || res.Status != model.StatusInvalid {
		t.Fatalf("status %s, error %v", res.Status, err)
	}
	if err := r.mem.Remove(r.req.Name.WithSuffix(".part").Raw); err != nil {
		t.Fatal(err)
	}
	r.origin.replace(smallContent(), `"v2"`)
	r.req.Expected.MD5 = md5Hex(r.origin.content)
	r.expectDone(r.get())
	if st := r.durableState(); st.Events[0].From != model.StatusPending {
		t.Fatalf("first event %+v: the old journal was kept", st.Events[0])
	}
}

func TestInvalidFileWhoseKeptBytesPassNowIsAStateError(t *testing.T) {
	cut := smallContent()
	cut = cut[:len(cut)-40]
	r := newRig(t, cut)
	if res, err := r.get(); err != nil || res.Status != model.StatusInvalid {
		t.Fatalf("status %s, error %v", res.Status, err)
	}
	r.mem.Put(r.req.Name.WithSuffix(".part").Raw, smallContent())
	r.req.Expected.MD5 = md5Hex(smallContent())
	res, err := r.get()
	var state *StateError
	if !errors.As(err, &state) || state.Status != model.StatusInvalid || res.Status != model.StatusInvalid {
		t.Fatalf("status %s, error %v", res.Status, err)
	}
}

func failed(as []model.Assertion, id string) bool {
	for _, a := range as {
		if a.ID == id && !a.Passed && !a.Skipped {
			return true
		}
	}
	return false
}

func passed(as []model.Assertion, id string) bool {
	for _, a := range as {
		if a.ID == id && a.Passed {
			return true
		}
	}
	return false
}

func TestAdvisoryDoesNotStopDoneAndAMatchingMD5PassesIt(t *testing.T) {
	raw, err := os.ReadFile("../../testdata/synthetic/bgzf-no-eof.fastq.bgz")
	if err != nil {
		t.Fatal(err)
	}
	for _, withMD5 := range []bool{false, true} {
		r := newRig(t, raw)
		r.req.Format = "bgzf"
		r.req.Name = secret.NewName("/study/reads.fastq.bgz")
		r.req.Expected = verifier.Expected{}
		if withMD5 {
			r.req.Expected.MD5 = md5Hex(raw)
		}
		res, err := r.get()
		r.expectDone(res, err)
		if withMD5 != passed(res.Assertions, diagnoses.BGZFEOFMissing) || withMD5 == failed(res.Assertions, diagnoses.BGZFEOFMissing) {
			t.Fatalf("md5 %v: assertions %+v", withMD5, res.Assertions)
		}
	}
}

func TestWithoutChecksumOrValidatorEveryResumeStartsFromZero(t *testing.T) {
	r := newRig(t, largeContent())
	r.origin.etag = ""
	r.req.Expected = verifier.Expected{}
	r.origin.cutAt[1] = facts.GroupSize + facts.GroupSize/2
	r.expectDone(r.get())
	if ranges := r.origin.seenRanges(); len(ranges) != 2 || ranges[1] != "bytes=0-" {
		t.Fatalf("ranges %v", ranges)
	}
}

func TestWithAValidatorButNoChecksumTheResumeKeepsTheGroups(t *testing.T) {
	r := newRig(t, largeContent())
	r.req.Expected = verifier.Expected{}
	r.origin.cutAt[1] = facts.GroupSize + facts.GroupSize/2
	r.expectDone(r.get())
	if ranges := r.origin.seenRanges(); len(ranges) != 2 || ranges[1] != "bytes=8388608-" {
		t.Fatalf("ranges %v", ranges)
	}
}

func TestJournalThatCannotBeReadStopsBeforeAnyRequest(t *testing.T) {
	r := newRig(t, smallContent())
	r.mem.Put(StateFileFor(r.req.Name).Raw, []byte("{"))
	_, err := r.get()
	var journal *JournalError
	if !errors.As(err, &journal) || r.origin.requestCount() != 0 {
		t.Fatalf("error %v after %d requests", err, r.origin.requestCount())
	}
}

func TestStatusWithoutADownloadPathIsAStateError(t *testing.T) {
	r := newRig(t, smallContent())
	st := stateWith(t, model.StatusAdopted)
	if err := r.journal().Commit(context.Background(), st, Durable); err != nil {
		t.Fatal(err)
	}
	_, err := r.get()
	var state *StateError
	if !errors.As(err, &state) || state.Severity() != model.Fatal {
		t.Fatalf("error %v", err)
	}
}

func TestValidatingWithNeitherNameIsAStateError(t *testing.T) {
	r := newRig(t, smallContent())
	st := stateWith(t, model.StatusQueued, model.StatusDownloading)
	st.Size = int64(len(r.origin.content))
	st.Groups = []string{strings.Repeat("00", 32)}
	for _, to := range []model.Status{model.StatusVerifying, model.StatusValidating} {
		next, err := st.transition(to, someTime)
		if err != nil {
			t.Fatal(err)
		}
		st = next
	}
	if err := r.journal().Commit(context.Background(), st, Durable); err != nil {
		t.Fatal(err)
	}
	_, err := r.get()
	var state *StateError
	if !errors.As(err, &state) || !strings.Contains(err.Error(), "neither") {
		t.Fatalf("error %v", err)
	}
}

func TestCancelledDownloadSavesTheSafeOffset(t *testing.T) {
	r := newRig(t, largeContent())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r.rule = func(op fsfake.Op) error {
		if op.Kind == fsfake.OpWrite && onPart(op) && op.Offset >= facts.GroupSize+facts.GroupSize/2 {
			cancel()
			return context.Canceled
		}
		return nil
	}
	_, err := r.downloader().Get(ctx, r.req, NewStateFile(r.faulty, StateFileFor(r.req.Name)))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error %v", err)
	}
	r.mem.PowerLoss()
	st := r.durableState()
	if st.Status() != model.StatusDownloading || groupsVerified(st) != 1 || st.Validator != `"v1"` {
		t.Fatalf("state %s, %d groups, validator %q", st.Status(), groupsVerified(st), st.Validator)
	}
	r.rule = nil
	r.expectDone(r.get())
}

func TestNewRejectsInvalidOptions(t *testing.T) {
	c, _ := transport.New([]string{"ebi.ac.uk"})
	if _, err := New(nil); err == nil {
		t.Error("nil transport accepted")
	}
	for name, opt := range map[string]Option{
		"fs":          WithFS(nil),
		"clock":       WithClock(nil),
		"logger":      WithLogger(nil),
		"attempts":    WithMaxAttempts(-1),
		"connections": WithConnections(0),
		"delay":       WithRetryDelay(0, 0),
	} {
		if _, err := New(c, opt); err == nil {
			t.Errorf("%s: invalid option accepted", name)
		}
	}
}

func TestRetryDelayDoublesUpToTheCap(t *testing.T) {
	d, err := New(fakeTransport{}, WithRetryDelay(time.Second, 5*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	var got []time.Duration
	for attempt := 0; attempt < 5; attempt++ {
		got = append(got, d.retryDelay(attempt))
	}
	want := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 5 * time.Second, 5 * time.Second}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("delays %v", got)
		}
	}
}

type fakeTransport struct{}

func (fakeTransport) Get(context.Context, secret.Endpoint, *transport.ByteRange) (*transport.Response, error) {
	return nil, errors.New("unused")
}

func TestUnknownSizeIsPermanentAndNoGroupIsVerified(t *testing.T) {
	r := newRig(t, largeContent())
	r.origin.noLength = true
	_, err := r.get()
	var unknown *SizeUnknownError
	if !errors.As(err, &unknown) {
		t.Fatalf("error %v", err)
	}
	st := r.durableState()
	if st.Status() != model.StatusFailed || st.Size != -1 || len(st.Groups) != 0 {
		t.Fatalf("state %s, size %d, %d groups", st.Status(), st.Size, len(st.Groups))
	}
	if r.origin.requestCount() != 1 {
		t.Fatalf("%d requests: a permanent error was retried", r.origin.requestCount())
	}
}

func TestCancelInTheFirstGroupStillSavesSizeAndValidator(t *testing.T) {
	r := newRig(t, largeContent())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r.rule = func(op fsfake.Op) error {
		if op.Kind == fsfake.OpWrite && onPart(op) && op.Offset >= facts.GroupSize/2 {
			cancel()
			return context.Canceled
		}
		return nil
	}
	_, err := r.downloader().Get(ctx, r.req, NewStateFile(r.faulty, StateFileFor(r.req.Name)))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error %v", err)
	}
	r.mem.PowerLoss()
	st := r.durableState()
	if st.Size != int64(len(r.origin.content)) || st.Validator != `"v1"` || groupsVerified(st) != 0 {
		t.Fatalf("state %s, size %d, %d groups, validator %q", st.Status(), st.Size, groupsVerified(st), st.Validator)
	}
}

func TestAGroupIsNeverCommittedBeforeTheDirectorySync(t *testing.T) {
	s := &session{state: NewState()}
	var stateErr *StateError
	if err := s.commitGroup(context.Background(), 0, [32]byte{}); !errors.As(err, &stateErr) {
		t.Fatalf("error %v", err)
	}
}

func TestGroupThatDivergesWhileValidatingIsSentBackAndTheFileIsInvalid(t *testing.T) {
	r := newRig(t, largeContent())
	r.req.Expected.MD5 = ""
	r.rule = func(op fsfake.Op) error {
		if op.Kind == fsfake.OpRename {
			return fsfake.ErrHalted
		}
		return nil
	}
	_, _ = r.get()
	if st := r.durableState(); st.Status() != model.StatusValidating {
		t.Fatalf("status %s", st.Status())
	}
	part := r.req.Name.WithSuffix(".part")
	swapped, _ := r.mem.Content(part.Raw)
	record := facts.GroupSize + bytes.Index(swapped[facts.GroupSize:], []byte("\n@read"))
	base := record + bytes.IndexByte(swapped[record+1:], '\n') + 2
	swapped[base] = map[byte]byte{'A': 'C', 'C': 'G', 'G': 'T', 'T': 'A'}[swapped[base]]
	r.mem.Put(part.Raw, swapped)
	r.rule = nil
	res, err := r.get()
	if err != nil {
		t.Fatal(err)
	}
	st := r.durableState()
	if res.Status != model.StatusInvalid || st.Status() != model.StatusInvalid {
		t.Fatalf("status %s, journal %s", res.Status, st.Status())
	}
	if st.verified(1) || !st.verified(0) || !st.verified(2) {
		t.Fatalf("groups %v: only the damaged group goes back to pending", st.Groups)
	}
	if _, ok := r.final(); ok {
		t.Fatal("a file with a diverging group got its final name")
	}
}
