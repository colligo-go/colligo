//go:build darwin || dragonfly || freebsd || linux || netbsd || openbsd

package request_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/colligo-go/colligo/internal/request"
	"github.com/colligo-go/colligo/secret"
)

func TestAPipeInAFolderIsSkippedWithoutBeingOpened(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, "reads.fastq", fastqRead)
	pipe := filepath.Join(dir, "stream.fastq")
	if err := syscall.Mkfifo(pipe, 0o644); err != nil {
		t.Skipf("no pipes here: %v", err)
	}
	if err := os.Symlink(pipe, filepath.Join(dir, "link.fastq")); err != nil {
		t.Fatal(err)
	}
	type walk struct {
		found   []secret.Name
		skipped []string
		err     error
	}
	done := make(chan walk, 1)
	go func() {
		found, skipped, _, err := request.Discover(context.Background(), secret.NewName(dir), false)
		done <- walk{found, skipped, err}
	}()
	select {
	case w := <-done:
		if w.err != nil || len(w.found) != 1 || filepath.Base(w.found[0].String()) != "reads.fastq" || !strings.HasSuffix(strings.Join(w.skipped, " "), "link.fastq "+pipe) {
			t.Fatalf("found %v, skipped %v, error %v", w.found, w.skipped, w.err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the walk waits for someone to write to the pipe")
	}
}
