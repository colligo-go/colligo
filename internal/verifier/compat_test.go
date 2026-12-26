package verifier

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/secret"
)

func TestCompatStopsWhenItIsCancelled(t *testing.T) {
	path := filepath.Join(t.TempDir(), "genome.fa")
	if err := os.WriteFile(path, []byte(">chr1\nACGT\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Compat(ctx, []secret.Name{secret.NewName(path), secret.NewName(path)}, nil); !errors.Is(err, context.Canceled) {
		t.Errorf("error %v", err)
	}
}

func TestAFileThatChangesWhileCompatReadsItIsUnreadable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "genome.fa")
	if err := os.WriteFile(path, []byte(">chr1\nACGT\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	grow := NewProgress(func(done, _ int64) {
		if done > 0 {
			if err := os.WriteFile(path, []byte(">chr1\nACGTACGT\n"), 0o644); err != nil {
				t.Error(err)
			}
		}
	})
	report, err := Compat(context.Background(), []secret.Name{secret.NewName(path)}, grow)
	if err != nil || report.Files[0].Status != StatusUnreadable || !strings.Contains(report.Files[0].Reason, "run compat again") || report.ExitCode() != ExitFatal {
		t.Errorf("%+v %v", report.Files[0], err)
	}
}

func TestCompatStopsInTheMiddleOfAFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "genome.fa")
	if err := os.WriteFile(path, []byte(">chr1\n"+strings.Repeat("ACGT\n", 1<<20)), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	var read int64
	stop := NewProgress(func(done, _ int64) {
		if read = done; done > 0 {
			cancel()
		}
	})
	if _, err := Compat(ctx, []secret.Name{secret.NewName(path)}, stop); !errors.Is(err, context.Canceled) || read > 1<<20 {
		t.Errorf("read %d bytes, error %v", read, err)
	}
}
