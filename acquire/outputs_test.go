package acquire

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/colligo-go/colligo/downloader"
	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/secret"
)

func TestAFailedWriteOfAnOutputLeavesTheOldOneOrTheNewOneWhole(t *testing.T) {
	const old, next = "sample,fastq_1,fastq_2,strandedness\nold,a.fastq.gz,,auto\n", "sample,fastq_1,fastq_2,strandedness\nnew,b.fastq.gz,,auto\n"
	name := secret.NewName("/study/samplesheet.csv")
	cases := []struct {
		kind fsaccess.OpKind
		base string
		err  error
		op   string
	}{
		{fsaccess.OpOpenWrite, "samplesheet.csv.tmp", syscall.EACCES, "open"},
		{fsaccess.OpTruncate, "samplesheet.csv.tmp", syscall.EIO, "truncate"},
		{fsaccess.OpWrite, "samplesheet.csv.tmp", syscall.ENOSPC, "write"},
		{fsaccess.OpWrite, "samplesheet.csv.tmp", fsaccess.ErrShortWrite, "write"},
		{fsaccess.OpSync, "samplesheet.csv.tmp", syscall.EIO, "fsync"},
		{fsaccess.OpReplace, "samplesheet.csv", syscall.EXDEV, "rename"},
		{fsaccess.OpSyncDir, "samplesheet.csv", syscall.EIO, "sync the directory of"},
	}
	for _, c := range cases {
		t.Run(string(c.kind)+" "+c.err.Error(), func(t *testing.T) {
			mem := fsaccess.NewMem()
			mem.Put(fsaccess.Path(name.Raw), []byte(old))
			faulty := fsaccess.NewFaulty(mem, func(op fsaccess.Op) error {
				if op.Kind == c.kind && op.Base == c.base {
					return c.err
				}
				return nil
			})
			err := writeAtomically(faulty, name, []byte(next))
			var disk *downloader.DiskError
			if !errors.As(err, &disk) || disk.Op != c.op {
				t.Fatalf("got %v, want a DiskError of %s", err, c.op)
			}
			if errors.Is(c.err, fsaccess.ErrShortWrite) && !strings.Contains(err.Error(), fmt.Sprintf("wrote %d of %d bytes", len(next)/2, len(next))) {
				t.Fatalf("a short write must say how much was written: %v", err)
			}
			for _, moment := range []string{"after the failure", "after a power loss"} {
				if moment == "after a power loss" {
					mem.PowerLoss()
				}
				got, ok := mem.Content(fsaccess.Path(name.Raw))
				if !ok || (string(got) != old && string(got) != next) {
					t.Fatalf("%s the samplesheet holds %q: never a part of one", moment, got)
				}
			}
		})
	}
}

func outputsIn(t *testing.T, fsys fsaccess.FS, r *Result) *outputs {
	t.Helper()
	out, err := openOutputs(Options{Dir: secret.NewName("/study"), FS: fsys}, r)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestAnOutputThatCannotBeRemovedStopsTheRun(t *testing.T) {
	mem := fsaccess.NewMem()
	var r Result
	if err := outputsIn(t, mem, &r).write("colligo.lock", []byte("stale lock\n")); err != nil {
		t.Fatal(err)
	}
	faulty := fsaccess.NewFaulty(mem, func(op fsaccess.Op) error {
		if op.Kind == fsaccess.OpRemove {
			return syscall.EACCES
		}
		return nil
	})
	err := outputsIn(t, faulty, &r).remove("colligo.lock")
	var disk *downloader.DiskError
	if !errors.As(err, &disk) || disk.Op != "remove" || len(r.Removed) != 0 {
		t.Fatalf("got %v, removed %v: a lock that no longer holds and cannot be removed must stop the run", err, r.Removed)
	}
}

func TestAnOutputLeftByAKilledRunIsStillItsOwn(t *testing.T) {
	mem := fsaccess.NewMem()
	killed := false
	faulty := fsaccess.NewFaulty(mem, func(op fsaccess.Op) error {
		if killed {
			return fsaccess.ErrHalted
		}
		killed = op.Kind == fsaccess.OpReplace && op.Base == SamplesheetName
		return nil
	})
	var r Result
	if err := outputsIn(t, faulty, &r).write(SamplesheetName, []byte("first\n")); !errors.Is(err, fsaccess.ErrHalted) {
		t.Fatalf("the run was not killed: %v", err)
	}
	if err := outputsIn(t, mem, &r).write(SamplesheetName, []byte("second\n")); err != nil {
		t.Fatal(err)
	}
	if got, _ := mem.Content(secret.NewName("/study/samplesheet.csv").Raw); string(got) != "second\n" || len(r.Kept) != 0 {
		t.Fatalf("the samplesheet holds %q and %v was kept as if someone else wrote it", got, r.Kept)
	}
}

func TestAnOutputWrittenWholeSurvivesAPowerLoss(t *testing.T) {
	const old, next = "sample,fastq_1,fastq_2,strandedness\nold,a.fastq.gz,,auto\n", "sample,fastq_1,fastq_2,strandedness\nnew,b.fastq.gz,,auto\n"
	name := secret.NewName("/study/samplesheet.csv")
	mem := fsaccess.NewMem()
	mem.Put(fsaccess.Path(name.Raw), []byte(old))
	if err := writeAtomically(mem, name, []byte(next)); err != nil {
		t.Fatal(err)
	}
	mem.PowerLoss()
	if got, ok := mem.Content(fsaccess.Path(name.Raw)); !ok || string(got) != next {
		t.Fatalf("after a power loss the samplesheet holds %q: a write that returned must be on disk", got)
	}
}

func TestOnlyWhatGetWroteIsReplacedOrRemoved(t *testing.T) {
	name := fsaccess.Path(secret.NewName("/study/samplesheet.csv").Raw)
	const first, second, mine = "first\n", "second\n", "mine\n"
	for _, c := range []struct {
		label  string
		before func(t *testing.T, mem *fsaccess.Mem)
		act    func(*outputs) error
		want   string
		kept   []Kept
	}{
		{"nothing there", nil, writing(first), first, nil},
		{"its own older one", wrote(first), writing(second), second, nil},
		{"the same content without a record", put(first), writing(first), first, nil},
		{"one of the user", put(mine), writing(first), mine, []Kept{{Name: secret.NewName("/study/samplesheet.csv")}}},
		{"an edit of the one it would write", then(wrote(first), put(mine)), writing(first), mine, []Kept{{Name: secret.NewName("/study/samplesheet.csv"), Edited: true}}},
		{"an edit of an older one", then(wrote(first), put(mine)), writing(second), mine, []Kept{{Name: secret.NewName("/study/samplesheet.csv")}}},
		{"a record that cannot be read", then(wrote(first), damageRecord), writing(second), first, []Kept{{Name: secret.NewName("/study/samplesheet.csv")}}},
		{"removes its own", wrote(first), removing, "", nil},
		{"removes nothing of the user", put(mine), removing, mine, []Kept{{Name: secret.NewName("/study/samplesheet.csv")}}},
		{"removes nothing when there is nothing", nil, removing, "", nil},
	} {
		t.Run(c.label, func(t *testing.T) {
			mem := fsaccess.NewMem()
			if c.before != nil {
				c.before(t, mem)
			}
			var r Result
			if err := c.act(outputsIn(t, mem, &r)); err != nil {
				t.Fatal(err)
			}
			if got, _ := mem.Content(name); string(got) != c.want {
				t.Errorf("the file holds %q, want %q", got, c.want)
			}
			if !slices.Equal(r.Kept, c.kept) {
				t.Errorf("kept %+v, want %+v", r.Kept, c.kept)
			}
			if wrote := len(r.Written) == 1; wrote != (c.kept == nil && c.want != "") {
				t.Errorf("written %v", r.Written)
			}
		})
	}
}

func writing(data string) func(*outputs) error {
	return func(o *outputs) error { return o.write(SamplesheetName, []byte(data)) }
}

func removing(o *outputs) error { return o.remove(SamplesheetName) }

func wrote(data string) func(*testing.T, *fsaccess.Mem) {
	return func(t *testing.T, mem *fsaccess.Mem) {
		if err := outputsIn(t, mem, &Result{}).write(SamplesheetName, []byte(data)); err != nil {
			t.Fatal(err)
		}
	}
}

func put(data string) func(*testing.T, *fsaccess.Mem) {
	return func(_ *testing.T, mem *fsaccess.Mem) {
		mem.Put(fsaccess.Path(secret.NewName("/study/samplesheet.csv").Raw), []byte(data))
	}
}

func damageRecord(_ *testing.T, mem *fsaccess.Mem) {
	mem.Put(fsaccess.Path(secret.NewName("/study/"+recordName).Raw), []byte("{"))
}

func then(steps ...func(*testing.T, *fsaccess.Mem)) func(*testing.T, *fsaccess.Mem) {
	return func(t *testing.T, mem *fsaccess.Mem) {
		for _, step := range steps {
			step(t, mem)
		}
	}
}

func TestACrashWhileAnOutputIsWrittenNeverMakesItSomeoneElses(t *testing.T) {
	const first, second = "first\n", "second\n"
	reference := fsaccess.NewMem()
	wrote(first)(t, reference)
	counting := fsaccess.NewFaulty(reference, nil)
	if err := outputsIn(t, counting, &Result{}).write(SamplesheetName, []byte(second)); err != nil {
		t.Fatal(err)
	}
	total := 0
	for _, op := range counting.Ops() {
		total = max(total, op.Seq)
	}
	for point := 1; point <= total; point++ {
		for _, power := range []bool{false, true} {
			mem := fsaccess.NewMem()
			wrote(first)(t, mem)
			halted := fsaccess.NewFaulty(mem, func(op fsaccess.Op) error {
				if op.Seq >= point {
					return fsaccess.ErrHalted
				}
				return nil
			})
			if err := outputsIn(t, halted, &Result{}).write(SamplesheetName, []byte(second)); err == nil {
				t.Fatalf("point %d: the write survived", point)
			}
			if power {
				mem.PowerLoss()
			}
			var r Result
			if err := outputsIn(t, mem, &r).write(SamplesheetName, []byte(second)); err != nil {
				t.Fatal(err)
			}
			got, _ := mem.Content(fsaccess.Path(secret.NewName("/study/samplesheet.csv").Raw))
			if len(r.Kept) != 0 || string(got) != second {
				t.Errorf("crash at operation %d of %d, power lost %v: kept %v, the file holds %q", point, total, power, r.Kept, got)
			}
		}
	}
}
