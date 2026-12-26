//go:build darwin || dragonfly || freebsd || linux || netbsd || openbsd

package custody

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/secret"
)

func pipe(t *testing.T, path string) {
	t.Helper()
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Skipf("no pipes here: %v", err)
	}
}

func inTime(t *testing.T, read func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		read()
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("it waits for someone to write to the pipe")
	}
}

func TestAPipeInThePlaceOfTheCanaryIsRefusedWithoutBeingOpened(t *testing.T) {
	dir := t.TempDir()
	pipe(t, filepath.Join(dir, fsaccess.CanaryFileName))
	var err error
	inTime(t, func() { err = Canary(context.Background(), secret.NewName(dir)) })
	if err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Fatalf("error %v", err)
	}
}

func TestAPipeInThePlaceOfAFileOfTheStudyIsUnreadable(t *testing.T) {
	s := fetched(t)
	if err := os.Remove(s.path(big)); err != nil {
		t.Fatal(err)
	}
	pipe(t, s.path(big))
	for _, opts := range []Options{{}, {Mode: Deep}, {Mode: Scrub, Ceiling: 1 << 30}} {
		st, run := s.open("verify")
		var res Result
		var err error
		inTime(t, func() { res, err = Verify(context.Background(), st, run, opts) })
		if err != nil {
			t.Fatal(err)
		}
		if f := byPath(res)[big]; f.Outcome != Unreadable || !strings.Contains(f.Reason, "not a regular file") {
			t.Errorf("mode %v: %+v", opts.Mode, f)
		}
		if err := run.End(res.ExitCode(false)); err != nil {
			t.Fatal(err)
		}
		if err := st.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
