package verifier

import (
	"bytes"
	"context"
	"io"
	"os"
	"strings"
	"syscall"
	"testing"

	"github.com/colligo-go/colligo/internal/diagnoses"
	"github.com/colligo-go/colligo/internal/identity"
	"github.com/colligo-go/colligo/secret"
)

const readCanary = "READ-PATH-CANARY"

type failingMidway struct {
	r     io.Reader
	info  os.FileInfo
	limit int
	read  int
}

func (f *failingMidway) Read(p []byte) (int, error) {
	if f.read >= f.limit {
		return 0, &os.PathError{Op: "read", Path: "/data/" + readCanary + "/sample.fastq", Err: syscall.EIO}
	}
	p = p[:min(len(p), f.limit-f.read)]
	n, err := f.r.Read(p)
	f.read += n
	return n, err
}

func (f *failingMidway) Stat() (os.FileInfo, error) { return f.info, nil }

func midwayFailure(t *testing.T) (*failingMidway, secret.Name) {
	t.Helper()
	path := t.TempDir() + "/sample.fastq"
	data := fastqText("SRR1", 20000, "ACGTACGTAC")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return &failingMidway{r: bytes.NewReader(data), info: info, limit: len(data) / 2}, secret.NewName(path)
}

func TestReadFailingMidwayIsUnreadableWithoutThePath(t *testing.T) {
	src, name := midwayFailure(t)
	rep, err := checkSource(context.Background(), newReport(name, StatusVerified), src, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Status != StatusUnreadable || rep.BLAKE3 != "" || rep.MD5 != "" {
		t.Fatalf("status %s hashes %q %q", rep.Status, rep.BLAKE3, rep.MD5)
	}
	if got := failed(rep); len(got) != 1 || got[0] != diagnoses.ReadFailed {
		t.Fatalf("failed %v", got)
	}
	for _, a := range rep.Assertions {
		for _, text := range []string{a.Observation, a.Declared, a.Observed, a.Cause, a.Action} {
			if strings.Contains(text, readCanary) {
				t.Fatalf("the report carries the path: %q", text)
			}
		}
		if a.ID == diagnoses.ReadFailed && !strings.Contains(a.Observation, "input/output error") {
			t.Fatalf("observation %q lost the cause", a.Observation)
		}
	}
}

func TestIdentifyReadFailingMidwayIsUnreadableWithoutThePath(t *testing.T) {
	src, name := midwayFailure(t)
	answer, err := identifySource(context.Background(), &Identification{Name: name}, src, identity.Table{})
	if err != nil {
		t.Fatal(err)
	}
	if answer.Status != StatusUnreadable {
		t.Fatalf("status %s", answer.Status)
	}
	if strings.Contains(answer.Reason, readCanary) || !strings.Contains(answer.Reason, "input/output error") {
		t.Fatalf("reason %q", answer.Reason)
	}
}
