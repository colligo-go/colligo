//go:build darwin || dragonfly || freebsd || linux || netbsd || openbsd

package adopt

import (
	"strings"
	"syscall"
	"testing"
)

func TestAPipeIsRefusedWithoutBeingOpened(t *testing.T) {
	s := newStudy(t)
	pipe := s.name("stream.fastq")
	if err := syscall.Mkfifo(pipe.String(), 0o644); err != nil {
		t.Skipf("no pipes here: %v", err)
	}
	for _, format := range []string{"", "fastq"} {
		if got := reasons(t, Check(s.db, Request{Experiment: "EGAD1", Files: []File{{Name: pipe, Sample: "S1", Format: format}}})); !strings.HasSuffix(got[0], "it is a pipe or a device, not a file") {
			t.Fatalf("got %q", got)
		}
	}
}
