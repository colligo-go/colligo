package acquire

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/internal/downloader"
	"github.com/colligo-go/colligo/internal/enafake"
	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/internal/fsfake"
	"github.com/colligo-go/colligo/logf"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
)

func TestASecondGetInTheSameDirectoryIsRefusedAndTheFirstArrivesWhole(t *testing.T) {
	s := newStudy(t)
	data := enafake.Large(t, "SRR0000002", 2)
	s.ena.AddRun("PRJEB0001", "SRR0000002", "SINGLE", enafake.File{Base: "SRR0000002.fastq.gz", Data: data})
	decl := s.declaration("PRJEB0001")
	dir := t.TempDir()
	opts := Options{Dir: secret.NewName(dir), Jobs: 1}
	reached, resume := s.ena.Pause("SRR0000002", "SRR0000002.fastq.gz", 9<<20)
	defer resume()
	type ended struct {
		res Result
		err error
	}
	first := make(chan ended, 1)
	go func() {
		res, err := Get(context.Background(), s.net, decl, opts)
		first <- ended{res, err}
	}()
	<-reached
	requests := len(s.ena.Requests())
	_, err := Get(context.Background(), s.net, decl, opts)
	resume()
	var busy *BusyError
	if !errors.As(err, &busy) || !strings.Contains(err.Error(), dir) {
		t.Fatalf("a second get in the same directory: %v", err)
	}
	if n := len(s.ena.Requests()); n != requests {
		t.Fatalf("the refused get made %d requests", n-requests)
	}
	got := <-first
	if got.err != nil || !got.res.Complete {
		t.Fatalf("the first get: complete %v (%v)", got.res.Complete, got.err)
	}
	written, err := os.ReadFile(filepath.Join(dir, "SRR0000002.fastq.gz"))
	if err != nil || !bytes.Equal(written, data) {
		t.Fatalf("the file on disk is not the one of the source (%v)", err)
	}
	if _, err := os.Stat(filepath.Join(dir, fsaccess.LockFileName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the lock file stayed after the get ended (%v)", err)
	}
	if _, err := Get(context.Background(), s.net, decl, opts); err != nil {
		t.Fatalf("a get after the first ended: %v", err)
	}
}

type noLockFS struct {
	fsaccess.FS
	err error
}

func (f noLockFS) Lock(fsaccess.Path) (io.Closer, error) { return nil, f.err }

type warnings struct {
	silent
	seen []string
}

func (w *warnings) Warn(msg string, _ ...logf.Field) { w.seen = append(w.seen, msg) }

func TestADirectoryWithoutLocksIsUsedWithAWarning(t *testing.T) {
	log := &warnings{}
	release, err := Hold(Options{Dir: secret.NewName("/study"), FS: noLockFS{FS: fsfake.NewMem(), err: errors.ErrUnsupported}, Logger: log})
	if err != nil {
		t.Fatal(err)
	}
	release()
	if len(log.seen) != 1 || !strings.Contains(log.seen[0], "no locks") {
		t.Fatalf("warnings %q", log.seen)
	}
}

func TestADirectoryWhoseLockCannotBeTakenIsNotWritten(t *testing.T) {
	s := newStudy(t)
	s.singleRun("SRR0000002", 15)
	_, err := Get(context.Background(), s.net, s.declaration("PRJEB0001"), Options{Dir: secret.NewName("/study"), FS: noLockFS{FS: s.mem, err: os.ErrPermission}})
	var disk *downloader.DiskError
	if !errors.As(err, &disk) || disk.Severity() != model.Fatal || !errors.Is(err, os.ErrPermission) {
		t.Fatalf("got %v", err)
	}
	if n := len(s.ena.Requests()); n != 0 {
		t.Fatalf("%d files were requested", n)
	}
}
