package downloader

import (
	"bytes"
	"context"
	"encoding/hex"
	"math/rand"
	"os"
	"sort"
	"strconv"
	"testing"

	"github.com/colligo-go/colligo/facts"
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

func haltAt(point int) func(fsaccess.Op) error {
	halted := false
	return func(op fsaccess.Op) error {
		if op.Seq == point {
			halted = true
		}
		if halted {
			return fsaccess.ErrHalted
		}
		return nil
	}
}

func checkModelInvariants(t *testing.T, r *rig, label string) {
	t.Helper()
	st, err := r.journal().Load(context.Background())
	if err != nil {
		t.Fatalf("%s: the journal cannot be read after the crash: %v", label, err)
	}
	final, finalThere := r.final()
	part, partThere := r.part()
	status := st.Status()

	if finalThere {
		if status != model.StatusValidating && status != model.StatusDone {
			t.Fatalf("%s: FinalNameOnlyAfterAssertions: final name with the journal in %s", label, status)
		}
		if !bytes.Equal(final, r.origin.content) {
			t.Fatalf("%s: FinalFileIsSourceContent: the final file is not the source", label)
		}
	}

	surviving, survivor := part, partThere
	if !partThere && finalThere {
		surviving, survivor = final, true
	}
	for g := range st.Groups {
		if !st.verified(g) {
			continue
		}
		start, end := int64(g)*facts.GroupSize, min(int64(g+1)*facts.GroupSize, st.Size)
		if !survivor || int64(len(surviving)) < end {
			t.Fatalf("%s: VerifiedGroupsMatchDisk: group %d verified, but the file on disk is shorter", label, g)
		}
		h := facts.NewGroupHasher(g, len(st.Groups) == 1)
		_, _ = h.Write(surviving[start:end])
		cv := h.Sum()
		if hex.EncodeToString(cv[:]) != st.Groups[g] {
			t.Fatalf("%s: VerifiedGroupsMatchDisk: group %d verified, but its bytes on disk differ", label, g)
		}
	}

	switch status {
	case model.StatusVerifying, model.StatusValidating, model.StatusDone:
		if !st.allVerified() {
			t.Fatalf("%s: DiaryClaimsSustained: %s with groups still pending", label, status)
		}
	}
	switch status {
	case model.StatusValidating, model.StatusDone:
		if !survivor || !bytes.Equal(surviving, r.origin.content) {
			t.Fatalf("%s: DiaryClaimsSustained: %s but the file on disk does not match the checksum", label, status)
		}
	}
	if status == model.StatusDone && !finalThere {
		t.Fatalf("%s: DiaryClaimsSustained: done without the final name", label)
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
	for _, point := range points {
		for _, mode := range []crashMode{processKilled, powerLost} {
			r := newRig(t, content)
			if prepare != nil {
				prepare(r)
			}
			r.rule = haltAt(point)
			_, _ = r.get()
			if mode == powerLost {
				r.mem.PowerLoss()
			}
			label := string(mode) + " at operation " + strconv.Itoa(point)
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
	content := largeContent()
	rng := rand.New(rand.NewSource(42))
	runs := 6
	if os.Getenv("COLLIGO_SLOW") != "" {
		runs = 40
	}
	for run := 0; run < runs; run++ {
		r := newRig(t, content)
		for kills := 0; kills < 3; kills++ {
			offset := rng.Int63n(int64(len(content)))
			halted := false
			r.rule = func(op fsaccess.Op) error {
				if op.Kind == fsaccess.OpWrite && onPart(op) && op.Offset >= offset {
					halted = true
				}
				if halted {
					return fsaccess.ErrHalted
				}
				return nil
			}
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
