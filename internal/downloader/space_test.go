package downloader

import (
	"errors"
	"strings"
	"syscall"
	"testing"

	"github.com/colligo-go/colligo/internal/facts"
	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/internal/fsfake"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
)

type unsupportedSpace struct{ *fsfake.Mem }

func (unsupportedSpace) Space(fsaccess.Path) (fsaccess.Space, error) {
	return fsaccess.Space{}, errors.ErrUnsupported
}

func TestSpaceCheckWantsWhatRemainsWithAFivePercentMargin(t *testing.T) {
	mem := fsfake.NewMem()
	at := secret.NewName("/study/x")
	mem.SetSpace(fsaccess.Space{Free: 1050, Total: 1 << 40})
	if err := NewSpaceGuard(mem, at, 1000, nil).Check(); err != nil {
		t.Fatalf("1050 bytes free for 1000 to write: %v", err)
	}
	mem.SetSpace(fsaccess.Space{Free: 1049, Total: 1 << 40})
	err := NewSpaceGuard(mem, at, 1000, nil).Check()
	var low *LowSpaceError
	if !errors.As(err, &low) || low.Need != 1050 || low.Free != 1049 || !errors.Is(err, syscall.ENOSPC) {
		t.Fatalf("error %v", err)
	}
	if !strings.HasPrefix(err.Error(), "/study: 1049 bytes free, 1050 needed") {
		t.Fatalf("message %q", err)
	}
	var none *SpaceGuard
	if none.Check() != nil || none.wrote(5) != nil {
		t.Fatal("a nil guard checked something")
	}
}

func TestSpaceWarnsOnceAboveNinetyFivePercentAndWhenItCannotTell(t *testing.T) {
	mem := fsfake.NewMem()
	mem.SetSpace(fsaccess.Space{Free: 40, Total: 1000})
	log := &recordingLogger{}
	g := NewSpaceGuard(mem, secret.NewName("/study/x"), 10, log)
	g.every = 5
	for i := 0; i < 4; i++ {
		if err := g.wrote(3); err != nil {
			t.Fatal(err)
		}
	}
	if n := strings.Count(log.text(), "more than 95% full"); n != 1 {
		t.Fatalf("%d warnings:\n%s", n, log.text())
	}

	log = &recordingLogger{}
	if err := NewSpaceGuard(unsupportedSpace{mem}, secret.NewName("/study/x"), 10, log).Check(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(log.text(), "cannot be checked") || strings.Contains(log.text(), "/study/x") {
		t.Fatalf("log %q", log.text())
	}
}

func TestSpaceRecheckEndsTheDownloadBeforeTheDiskFillsAndKeepsWhatWasVerified(t *testing.T) {
	r := newRig(t, largeContent())
	size := int64(len(r.origin.content))
	guard := NewSpaceGuard(r.mem, r.req.Name, size, nil)
	guard.every = facts.GroupSize
	r.rule = func(op fsfake.Op) error {
		if op.Kind == fsfake.OpWrite && onPart(op) && op.Offset >= facts.GroupSize {
			r.mem.SetSpace(fsaccess.Space{Free: 1 << 20, Total: 1 << 40})
		}
		return nil
	}
	_, err := r.get(WithSpaceGuard(guard))
	var full *DiskSpaceError
	var low *LowSpaceError
	if !errors.As(err, &full) || !errors.As(err, &low) || full.Severity() != model.Fatal {
		t.Fatalf("error %v", err)
	}
	if !strings.Contains(err.Error(), "needed for what is still to download") || !strings.Contains(err.Error(), "kept for the next run") {
		t.Fatalf("message %q", err)
	}
	st := r.durableState()
	if st.Status() != model.StatusDownloading || groupsVerified(st) != 1 {
		t.Fatalf("state %s with %d groups: the verified group was not kept", st.Status(), groupsVerified(st))
	}
	if part, _ := r.part(); int64(len(part)) >= size {
		t.Fatalf("the download went on to %d bytes after the space ran short", len(part))
	}
	r.mem.SetSpace(fsaccess.Space{Free: 1 << 40, Total: 1 << 40})
	r.rule = nil
	r.expectDone(r.get())
}

func TestSpaceRecheckWantsOnlyWhatIsStillToWrite(t *testing.T) {
	mem := fsfake.NewMem()
	g := NewSpaceGuard(mem, secret.NewName("/study/x"), 1000, nil)
	g.every = 100
	mem.SetSpace(fsaccess.Space{Free: 1050, Total: 1 << 40})
	if err := g.Check(); err != nil {
		t.Fatal(err)
	}
	mem.SetSpace(fsaccess.Space{Free: 210, Total: 1 << 40})
	if err := g.wrote(800); err != nil {
		t.Fatalf("210 bytes free with 200 left to write: %v", err)
	}
	mem.SetSpace(fsaccess.Space{Free: 100, Total: 1 << 40})
	var low *LowSpaceError
	if err := g.wrote(100); !errors.As(err, &low) || low.Need != 105 {
		t.Fatalf("100 bytes free with 100 left to write: %v", err)
	}
}
