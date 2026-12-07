package acquire

import (
	"errors"
	"fmt"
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

func TestAnOutputThatCannotBeRemovedStopsTheRun(t *testing.T) {
	mem := fsaccess.NewMem()
	mem.Put(fsaccess.Path(secret.NewName("/study/colligo.lock").Raw), []byte("stale lock\n"))
	faulty := fsaccess.NewFaulty(mem, func(op fsaccess.Op) error {
		if op.Kind == fsaccess.OpRemove {
			return syscall.EACCES
		}
		return nil
	})
	var r Result
	err := removeStale(Options{Dir: secret.NewName("/study"), FS: faulty}, &r)
	var disk *downloader.DiskError
	if !errors.As(err, &disk) || disk.Op != "remove" || len(r.Removed) != 0 {
		t.Fatalf("got %v, removed %v: a lock that no longer holds and cannot be removed must stop the run", err, r.Removed)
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
