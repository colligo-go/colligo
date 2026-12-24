package downloader

import (
	"context"
	"fmt"
	"math/rand"
	"os"
	"sort"
	"strconv"
	"sync/atomic"
	"testing"

	"github.com/colligo-go/colligo/internal/crashtest"
	"github.com/colligo-go/colligo/internal/facts"
	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
)

type crashMode string

const (
	processKilled crashMode = "killed"
	powerLost     crashMode = "power-loss"
)

func referenceOps(t *testing.T, content []byte, prepare func(*rig)) []fsaccess.Op {
	t.Helper()
	r := newRig(t, content)
	if prepare != nil {
		prepare(r)
	}
	r.expectDone(r.get())
	var ops []fsaccess.Op
	for _, op := range r.faulty.Ops() {
		if op.Seq > 0 {
			ops = append(ops, op)
		}
	}
	return ops
}

func crashPoints(ops []fsaccess.Op, sample, limit int, seed int64) []int {
	total := len(ops)
	if os.Getenv("COLLIGO_SLOW") != "" || total <= sample {
		points := make([]int, total)
		for i := range points {
			points[i] = i + 1
		}
		return points
	}
	chosen := map[int]bool{1: true, total: true}
	for _, op := range ops {
		ordering := op.Kind == fsaccess.OpRename ||
			(onPart(op) && (op.Kind == fsaccess.OpSync || op.Kind == fsaccess.OpSyncDir || op.Kind == fsaccess.OpTruncate))
		if ordering {
			chosen[op.Seq] = true
			if op.Seq < total {
				chosen[op.Seq+1] = true
			}
		}
	}
	rng := rand.New(rand.NewSource(seed))
	for extra := 0; extra < sample; extra++ {
		chosen[1+rng.Intn(total)] = true
	}
	points := make([]int, 0, len(chosen))
	for p := range chosen {
		points = append(points, p)
	}
	sort.Ints(points)
	if limit > 0 && len(points) > limit {
		rng.Shuffle(len(points), func(i, j int) { points[i], points[j] = points[j], points[i] })
		points = points[:limit]
		sort.Ints(points)
	}
	return points
}

type crash struct {
	label string
	match func(fsaccess.Op) bool
	nth   int
	after bool
}

func (c crash) halt() func(fsaccess.Op) error {
	var seen atomic.Int32
	var halted atomic.Bool
	return func(op fsaccess.Op) error {
		if halted.Load() {
			return fsaccess.ErrHalted
		}
		if c.match(op) && int(seen.Add(1)) == max(c.nth, 1) {
			halted.Store(true)
			if !c.after {
				return fsaccess.ErrHalted
			}
		}
		return nil
	}
}

var steps = []struct {
	label string
	match func(fsaccess.Op) bool
}{
	{"first write of a group", func(op fsaccess.Op) bool {
		return op.Kind == fsaccess.OpWrite && onPart(op) && op.Offset > 0 && op.Offset%facts.GroupSize == 0
	}},
	{"sync of the part", func(op fsaccess.Op) bool { return op.Kind == fsaccess.OpSync && onPart(op) }},
	{"sync of the journal", func(op fsaccess.Op) bool { return op.Kind == fsaccess.OpSync && !onPart(op) }},
	{"commit", func(op fsaccess.Op) bool { return op.Kind == fsaccess.OpReplace }},
	{"sync of a directory", func(op fsaccess.Op) bool { return op.Kind == fsaccess.OpSyncDir }},
	{"rename", func(op fsaccess.Op) bool { return op.Kind == fsaccess.OpRename }},
}

func crashesAtEachStep(ops []fsaccess.Op, seed int64) []crash {
	rng := rand.New(rand.NewSource(seed))
	var out []crash
	for _, step := range steps {
		var at []crash
		for _, op := range ops {
			if step.match(op) {
				n := len(at)/2 + 1
				at = append(at,
					crash{fmt.Sprintf("at %s %d", step.label, n), step.match, n, false},
					crash{fmt.Sprintf("after %s %d", step.label, n), step.match, n, true})
			}
		}
		if os.Getenv("COLLIGO_SLOW") == "" {
			one := rng.Intn(len(at))
			at = at[one : one+1]
		}
		out = append(out, at...)
	}
	return out
}

func checkModelInvariants(t *testing.T, r *rig, label string) {
	t.Helper()
	st, err := r.journal().Load(context.Background())
	if err != nil {
		t.Fatalf("%s: the journal cannot be read after the crash: %v", label, err)
	}
	file := crashtest.File{Status: st.Status(), Size: st.Size, Groups: st.Groups, Source: r.origin.content}
	file.Final, _ = r.final()
	file.Part, _ = r.part()
	if err := file.Broken(); err != nil {
		t.Fatalf("%s: %v", label, err)
	}
}

func runCrashHarness(t *testing.T, content []byte, prepare func(*rig), sample, limit int, seed int64) {
	t.Parallel()
	ops := referenceOps(t, content, prepare)
	if len(ops) < 10 {
		t.Fatalf("the reference run made only %d operations", len(ops))
	}
	points := crashPoints(ops, sample, limit, seed)
	t.Logf("%d operations in the reference run, crashing at %d of them", len(ops), len(points))
	var crashes []crash
	for _, point := range points {
		crashes = append(crashes, crash{label: "at operation " + strconv.Itoa(point), match: func(op fsaccess.Op) bool { return op.Seq == point }})
	}
	crashAtEach(t, content, prepare, crashes)
}

func crashAtEach(t *testing.T, content []byte, prepare func(*rig), crashes []crash) {
	t.Helper()
	for _, c := range crashes {
		for _, mode := range []crashMode{processKilled, powerLost} {
			r := newRig(t, content)
			if prepare != nil {
				prepare(r)
			}
			r.rule = c.halt()
			_, _ = r.get()
			if mode == powerLost {
				r.mem.PowerLoss()
			}
			label := string(mode) + " " + c.label
			checkModelInvariants(t, r, label)
			r.rule = nil
			res, err := r.get()
			if err != nil {
				t.Fatalf("%s: resume: %v", label, err)
			}
			if res.Status != model.StatusDone {
				t.Fatalf("%s: resume ended in %s", label, res.Status)
			}
			r.expectDone(res, err)
			checkModelInvariants(t, r, label+", after the resume")
		}
	}
}

func TestCrashAtAnyOperationKeepsTheModelInvariantsAndResumesToTheSourceContent(t *testing.T) {
	runCrashHarness(t, largeContent(), nil, 2, 0, 1)
}

func TestCrashDuringAResumedDownloadKeepsTheModelInvariants(t *testing.T) {
	cut := func(r *rig) { r.origin.cutAt[1] = facts.GroupSize + facts.GroupSize/2 }
	runCrashHarness(t, largeContent(), cut, 1, 6, 2)
}

func TestCrashWithoutChecksumKeepsTheModelInvariants(t *testing.T) {
	noChecksum := func(r *rig) { r.req.Expected.MD5 = "" }
	runCrashHarness(t, smallContent(), noChecksum, 4, 0, 3)
}

func TestCrashWithNeitherChecksumNorValidatorKeepsTheModelInvariants(t *testing.T) {
	bare := func(r *rig) {
		r.req.Expected.MD5 = ""
		r.origin.etag = ""
		r.origin.cutAt[1] = facts.GroupSize + facts.GroupSize/2
	}
	runCrashHarness(t, largeContent(), bare, 1, 6, 4)
}

func TestCrashWithTheJournalInAnotherDirectoryKeepsTheModelInvariants(t *testing.T) {
	elsewhere := func(r *rig) { r.ledger = secret.NewName("/journal/reads.fastq.colligo.json") }
	runCrashHarness(t, largeContent(), elsewhere, 1, 6, 5)
}

func TestCrashWithSeveralConnectionsKeepsTheModelInvariantsAndResumesToTheSourceContent(t *testing.T) {
	t.Parallel()
	three := func(r *rig) { r.opts = []Option{WithConnections(3)} }
	crashAtEach(t, fourGroupContent(), three, crashesAtEachStep(referenceOps(t, fourGroupContent(), three), 6))
}

func TestCrashAfterAConnectionIsCutKeepsTheModelInvariants(t *testing.T) {
	t.Parallel()
	cut := func(r *rig) {
		r.opts = []Option{WithConnections(3)}
		r.origin.cutFrom = cutOnce(2*facts.GroupSize, facts.GroupSize/2)
	}
	crashAtEach(t, fourGroupContent(), cut, crashesAtEachStep(referenceOps(t, fourGroupContent(), cut), 7))
}

func TestDamageWhileVerifyingWithoutAChecksumIsCaughtByTheRoot(t *testing.T) {
	r := newRig(t, largeContent())
	r.req.Expected.MD5 = ""
	r.origin.cutAt[1] = facts.GroupSize + facts.GroupSize/2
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
	r.mem.Damage(r.req.Name.WithSuffix(".part").Raw, facts.GroupSize+7)
	r.rule = nil
	r.expectDone(r.get())
}

func TestResumePropertyKillAtRandomOffsetsAndTheChecksumAlwaysMatches(t *testing.T) {
	killAtRandomOffsets(t, largeContent(), 1)
}

func TestResumePropertyHoldsOverSeveralConnections(t *testing.T) {
	t.Parallel()
	killAtRandomOffsets(t, fourGroupContent(), 3)
}

func killAtRandomOffsets(t *testing.T, content []byte, connections int) {
	t.Helper()
	rng := rand.New(rand.NewSource(42))
	runs := 6
	if os.Getenv("COLLIGO_SLOW") != "" {
		runs = 40
	}
	for run := 0; run < runs; run++ {
		r := newRig(t, content)
		r.opts = []Option{WithConnections(connections)}
		for kills := 0; kills < 3; kills++ {
			offset := rng.Int63n(int64(len(content)))
			r.rule = crash{match: writeAt(offset)}.halt()
			_, _ = r.get()
			if rng.Intn(2) == 0 {
				r.mem.PowerLoss()
			}
			checkModelInvariants(t, r, "random kill")
		}
		r.rule = nil
		r.expectDone(r.get())
	}
}
