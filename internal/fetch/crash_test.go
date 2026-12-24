package fetch

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/colligo-go/colligo/internal/crashtest"
	"github.com/colligo-go/colligo/internal/enafake"
	"github.com/colligo-go/colligo/internal/facts"
	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/internal/store"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
)

type crashStudy struct {
	*study
	mem     *fsaccess.Mem
	main    []byte
	sources map[string][]byte
}

type death struct {
	mem    *fsaccess.Mem
	main   []byte
	wal    []byte
	ops    []fsaccess.Op
	before int
	synced int
}

func newCrashStudy(t *testing.T) *crashStudy {
	t.Helper()
	c := &crashStudy{study: newStudy(t), mem: fsaccess.NewMem(), sources: map[string][]byte{}}
	st, run := c.open()
	if err := errors.Join(run.End(0), st.Close()); err != nil {
		t.Fatal(err)
	}
	c.main = c.read("")
	return c
}

func (c *crashStudy) read(suffix string) []byte {
	c.t.Helper()
	data, err := os.ReadFile(filepath.Join(c.root, "study.db"+suffix))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		c.t.Fatal(err)
	}
	return data
}

func (c *crashStudy) restore(main, wal []byte) {
	c.t.Helper()
	for suffix, data := range map[string][]byte{"": main, "-wal": wal, "-shm": nil, "-mutex": nil} {
		path := filepath.Join(c.root, "study.db"+suffix)
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			c.t.Fatal(err)
		}
		if len(data) == 0 {
			continue
		}
		if err := os.WriteFile(path, data, 0o600); err != nil {
			c.t.Fatal(err)
		}
	}
}

func commitEnds(wal []byte) []int {
	ends := []int{0}
	if len(wal) < 32 {
		return ends
	}
	frame := 24 + int(binary.BigEndian.Uint32(wal[8:12]))
	for at := 32; at+frame <= len(wal) && bytes.Equal(wal[at+8:at+16], wal[16:24]); at += frame {
		if binary.BigEndian.Uint32(wal[at+4:at+8]) != 0 {
			ends = append(ends, at+frame)
		}
	}
	return ends
}

func (c *crashStudy) begin(rule func(fsaccess.Op) error) (*store.Store, *store.Run) {
	c.t.Helper()
	st, err := store.Open(context.Background(), c.db, store.WithStudy("test", "public"), store.WithFS(fsaccess.NewFaulty(fsaccess.OS{}, rule)))
	if err != nil {
		c.t.Fatal(err)
	}
	run, err := st.BeginRun(context.Background(), store.RunMeta{Step: "fetch", ArgvShape: "fetch <accession>"})
	if err != nil {
		c.t.Fatal(err)
	}
	return st, run
}

func (c *crashStudy) fetch(run *store.Run, mem *fsaccess.Mem, rule func(fsaccess.Op) error) (Result, error) {
	c.t.Helper()
	return Fetch(context.Background(), run, c.net, c.enaRequest("PRJEB0001"), Options{Root: secret.NewName(c.root), Jobs: 1, FS: fsaccess.NewFaulty(mem, rule)})
}

func (c *crashStudy) die(when func(n int, op fsaccess.Op) bool) death {
	c.t.Helper()
	c.restore(c.main, nil)
	out := death{mem: c.mem.Clone()}
	var mu sync.Mutex
	rule := func(op fsaccess.Op) error {
		mu.Lock()
		defer mu.Unlock()
		if out.main != nil {
			return fsaccess.ErrHalted
		}
		if op.Seq == 0 {
			return nil
		}
		out.ops = append(out.ops, op)
		wal := c.read("-wal")
		if when(len(out.ops), op) {
			out.main, out.wal = c.read(""), wal
			return fsaccess.ErrHalted
		}
		out.before = len(commitEnds(wal)) - 1
		if op.Kind == fsaccess.OpSync && strings.HasSuffix(op.Base, "-wal") {
			out.synced = out.before
		}
		return nil
	}
	st, run := c.begin(rule)
	defer st.Close()
	if res, err := c.fetch(run, out.mem, rule); err == nil {
		run.End(res.ExitCode(false))
	}
	return out
}

func (c *crashStudy) startFrom(d death) {
	c.t.Helper()
	if d.main == nil {
		c.t.Fatalf("the run ended after %d operations without the crash to start from", len(d.ops))
	}
	c.restore(d.main, d.wal)
	c.settle(d.mem.Clone())
}

func (c *crashStudy) settle(mem *fsaccess.Mem) {
	c.t.Helper()
	st, err := store.Open(context.Background(), c.db)
	if err != nil {
		c.t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		c.t.Fatal(err)
	}
	c.main, c.mem = c.read(""), mem
}

func (c *crashStudy) check(st *store.Store, run *store.Run, mem *fsaccess.Mem, label string) []store.FileRecord {
	c.t.Helper()
	files, err := st.Files(context.Background())
	if err != nil {
		c.t.Fatalf("%s: %v", label, err)
	}
	for _, f := range files {
		state, err := run.Journal(f.ID, f.Name).Load(context.Background())
		if err != nil {
			c.t.Fatalf("%s: %s: %v", label, f.Path, err)
		}
		file := crashtest.File{Status: state.Status(), Size: state.Size, Groups: state.Groups, Source: c.sources[f.Expected.MD5]}
		file.Final, _ = mem.View(f.Name.Raw)
		file.Part, _ = mem.View(f.Name.WithSuffix(".part").Raw)
		if err := file.Broken(); err != nil {
			c.t.Fatalf("%s: %s: %v", label, f.Path, err)
		}
		if f.LastVerifiedAt != "" && (file.Final == nil || f.Root == "" || f.Baseline == nil) {
			c.t.Fatalf("%s: %s is recorded as verified in %s, with root %q and baseline %+v", label, f.Path, f.Status, f.Root, f.Baseline)
		}
	}
	return files
}

func (c *crashStudy) complete(mem *fsaccess.Mem, label string, runs int) {
	c.t.Helper()
	for n := 1; ; n++ {
		st, run := c.begin(nil)
		c.check(st, run, mem, label)
		res, err := c.fetch(run, mem, nil)
		if err != nil {
			c.t.Fatalf("%s: run %d after it: %v", label, n, err)
		}
		files := c.check(st, run, mem, label+", after the resume")
		if err := errors.Join(run.End(res.ExitCode(false)), st.Close()); err != nil {
			c.t.Fatalf("%s: %v", label, err)
		}
		if !res.Complete && n < runs {
			continue
		}
		if !res.Complete || res.ExitCode(false) != 0 {
			c.t.Fatalf("%s: not complete after %d runs: %+v", label, n, res.Files)
		}
		for _, f := range files {
			if f.Status != model.StatusSuperseded && (f.Status != model.StatusDone || f.LastVerifiedAt == "") {
				c.t.Fatalf("%s: a complete study has %s in %s, verified at %q", label, f.Path, f.Status, f.LastVerifiedAt)
			}
		}
		return
	}
}

func crashPoints(ops []fsaccess.Op) []int {
	every := os.Getenv("COLLIGO_SLOW") != ""
	points := []int{1}
	for i, op := range ops[:len(ops)-1] {
		partSynced := op.Kind == fsaccess.OpSync && strings.HasSuffix(op.Base, ".part")
		renamed := op.Kind == fsaccess.OpSyncDir && strings.HasSuffix(op.Base, ".gz")
		if every || partSynced || renamed {
			points = append(points, i+2)
		}
	}
	return points
}

func (c *crashStudy) dieEverywhere(runs int) {
	c.t.Helper()
	ops := c.die(func(int, fsaccess.Op) bool { return false }).ops
	points := crashPoints(ops)
	resumed := 0
	for _, point := range points {
		d := c.die(func(n int, _ fsaccess.Op) bool { return n == point })
		ends := commitEnds(d.wal)
		resume := func(mem *fsaccess.Mem, commit int, label string) {
			c.restore(d.main, d.wal[:ends[commit]])
			c.complete(mem, fmt.Sprintf("%s at operation %d of %d, the database at commit %d", label, point, len(ops), commit), runs)
			resumed++
		}
		powerLost := func(commit int) {
			mem := d.mem.Clone()
			mem.PowerLoss()
			resume(mem, commit, "power lost")
		}
		if d.synced < d.before {
			powerLost(d.synced)
		}
		for commit := d.before; commit < len(ends); commit++ {
			resume(d.mem.Clone(), commit, "killed")
			powerLost(commit)
		}
	}
	c.t.Logf("crashed at %d of the %d operations of the run and resumed %d times", len(points), len(ops), resumed)
}

func (c *crashStudy) serve(run, layout string, files ...enafake.File) {
	c.ena.AddRun("PRJEB0001", run, layout, files...)
	for _, f := range files {
		c.sources[md5Of(f.Data)] = f.Data
	}
}

func (c *crashStudy) swap(data []byte) {
	c.ena.Swap("SRR0000002", single, data)
	c.sources[md5Of(data)] = data
}

func insideTheSecondGroup(_ int, op fsaccess.Op) bool {
	return op.Kind == fsaccess.OpWrite && op.Offset > facts.GroupSize
}

func TestACrashAnywhereInAFetchKeepsTheInvariantsAndTheNextRunCompletesTheStudy(t *testing.T) {
	t.Parallel()
	c := newCrashStudy(t)
	c.serve("SRR0000001", "PAIRED",
		enafake.File{Base: "SRR0000001_1.fastq.gz", Data: enafake.Gzip(t, enafake.FASTQ("SRR0000001", 40, 50, 'A'))},
		enafake.File{Base: "SRR0000001_2.fastq.gz", Data: enafake.Gzip(t, enafake.FASTQ("SRR0000001", 40, 50, 'C'))})
	c.dieEverywhere(1)
}

func TestACrashWhileAFetchResumesKeepsTheInvariants(t *testing.T) {
	t.Parallel()
	c := newCrashStudy(t)
	c.serve("SRR0000002", "SINGLE", enafake.File{Base: single, Data: enafake.Large(t, "SRR0000002", 2)})
	c.startFrom(c.die(insideTheSecondGroup))
	c.dieEverywhere(1)
}

func TestACrashWhileASwappedFileIsReplacedKeepsTheOldFileAndBringsTheNewOne(t *testing.T) {
	t.Parallel()
	c := newCrashStudy(t)
	c.serve("SRR0000002", "SINGLE", enafake.File{Base: single, Data: enafake.Gzip(t, enafake.FASTQ("SRR0000002", 30, 70, 'G'))})
	c.complete(c.mem, "the first fetch", 1)
	c.settle(c.mem)
	c.swap(enafake.Gzip(t, enafake.FASTQ("SRR0000002", 31, 70, 'T')))
	c.dieEverywhere(2)
	if rows := c.rows(t); len(rows) != 2 {
		t.Fatalf("%d rows for one file swapped once", len(rows))
	}
}

func TestACrashWhenADownloadFindsItsFileReplacedKeepsTheInvariants(t *testing.T) {
	t.Parallel()
	c := newCrashStudy(t)
	c.serve("SRR0000002", "SINGLE", enafake.File{Base: single, Data: enafake.Large(t, "SRR0000002", 2)})
	c.startFrom(c.die(insideTheSecondGroup))
	c.swap(enafake.Gzip(t, enafake.FASTQ("SRR0000002", 31, 70, 'T')))
	c.dieEverywhere(2)
	if rows := c.rows(t); len(rows) != 2 {
		t.Fatalf("%d rows for one file replaced once", len(rows))
	}
}
