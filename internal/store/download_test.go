package store

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"errors"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/colligo-go/colligo/internal/downloader"
	"github.com/colligo-go/colligo/internal/facts"
	"github.com/colligo-go/colligo/internal/verifier"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
	"github.com/colligo-go/colligo/transport"
)

func fastqOf(records int) []byte {
	rng := rand.New(rand.NewSource(3))
	var buf bytes.Buffer
	seq := make([]byte, 150)
	qual := bytes.Repeat([]byte("I"), 150)
	for i := range records {
		rng.Read(seq)
		for j, b := range seq {
			seq[j] = "ACGT"[b&3]
		}
		buf.WriteString("@read" + strconv.Itoa(i) + "\n")
		buf.Write(seq)
		buf.WriteString("\n+\n")
		buf.Write(qual)
		buf.WriteByte('\n')
	}
	return buf.Bytes()
}

type stallingOrigin struct {
	content []byte
	stallAt int
	stalled chan struct{}
	once    sync.Once
	mu      sync.Mutex
	ranges  []string
}

func (o *stallingOrigin) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	o.mu.Lock()
	o.ranges = append(o.ranges, r.Header.Get("Range"))
	first := len(o.ranges) == 1
	o.mu.Unlock()
	w.Header().Set("ETag", `"v1"`)
	start := 0
	if spec, ok := strings.CutPrefix(r.Header.Get("Range"), "bytes="); ok {
		from, _, _ := strings.Cut(spec, "-")
		start, _ = strconv.Atoi(from)
	}
	body := o.content[start:]
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	if r.Header.Get("Range") != "" {
		w.Header().Set("Content-Range", "bytes "+strconv.Itoa(start)+"-"+strconv.Itoa(len(o.content)-1)+"/"+strconv.Itoa(len(o.content)))
		w.WriteHeader(http.StatusPartialContent)
	}
	if !first {
		_, _ = w.Write(body)
		return
	}
	_, _ = w.Write(body[:o.stallAt])
	w.(http.Flusher).Flush()
	o.once.Do(func() { close(o.stalled) })
	<-r.Context().Done()
}

func TestADownloadInterruptedResumesFromTheGroupsInTheStore(t *testing.T) {
	content := fastqOf(2*facts.GroupSize/330 + 4000)
	sum := md5.Sum(content)
	origin := &stallingOrigin{content: content, stallAt: facts.GroupSize + facts.GroupSize/2, stalled: make(chan struct{})}
	srv := httptest.NewServer(origin)
	defer srv.Close()
	net, err := transport.New([]string{"127.0.0.1"}, transport.WithDefaultRate(1000), transport.WithAttemptTimeout(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	var progressed atomic.Int64
	var pastFirstGroup sync.Once
	firstGroupClosed := make(chan struct{})
	d, err := downloader.New(net, downloader.WithProgress(func(n int64) {
		if progressed.Add(n) > facts.GroupSize {
			pastFirstGroup.Do(func() { close(firstGroupClosed) })
		}
	}))
	if err != nil {
		t.Fatal(err)
	}
	url, err := secret.NewEndpoint(srv.URL + "/SRR0000001_1.fastq")
	if err != nil {
		t.Fatal(err)
	}
	name := freshName(t)
	s, run := runOn(t, name)
	sample := Sample{Experiment: "PRJ1", Accession: "SRR0000001", Role: "run"}
	final := s.root.Join(secret.NewName("PRJ1/SRR0000001_1.fastq"))
	if err := os.MkdirAll(filepath.Dir(rawPath(final)), 0o755); err != nil {
		t.Fatal(err)
	}
	f := File{Sample: sample.ID(), URL: url, Name: final, Format: "fastq", Size: int64(len(content)), MD5: hex.EncodeToString(sum[:])}
	ctx := context.Background()
	for _, err := range []error{
		run.SaveSource(ctx, Source{ID: "ena", Classification: "public"}),
		run.SaveExperiment(ctx, Experiment{ID: "PRJ1", Source: "ena", Type: "rnaseq", ExpectedFileCount: 1}),
		run.SaveSample(ctx, sample),
		saved(run.SaveFile(ctx, f)),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	size := f.Size
	req := downloader.Request{URL: url, Name: final, Format: "fastq", Expected: verifier.Expected{MD5: f.MD5, Size: &size}}

	cancelled, cancel := context.WithCancel(ctx)
	go func() {
		<-origin.stalled
		<-firstGroupClosed
		cancel()
	}()
	if _, err := d.Get(cancelled, req, run.Journal(f.ID(), final)); !errors.Is(err, context.Canceled) {
		t.Fatalf("the interrupted download gave %v", err)
	}
	if err := run.End(4); err != nil {
		t.Fatal(err)
	}
	s.Close()

	s, run = runOn(t, name)
	if in := s.Interrupted(); in == nil || in.NotDone != 1 || !in.Cancelled {
		t.Fatalf("the interrupted run was reported as %+v", in)
	}
	if got, err := s.VerifiedFractions(ctx); err != nil || len(got) != 1 || got[f.ID()] != 1./3 {
		t.Fatalf("with one group of three: %v (%v)", got, err)
	}
	res, err := d.Get(ctx, req, run.Journal(f.ID(), final))
	if err != nil || res.Status != model.StatusDone {
		t.Fatalf("the resumed download ended %s: %v", res.Status, err)
	}
	if got := origin.ranges[len(origin.ranges)-1]; got != "bytes="+strconv.Itoa(facts.GroupSize)+"-" {
		t.Fatalf("the resume asked for %q, want the byte after the verified group", got)
	}
	written, err := os.ReadFile(rawPath(final))
	if err != nil || md5.Sum(written) != sum {
		t.Fatalf("the final file differs from the source (%v)", err)
	}
	var status string
	var verified int
	if err := s.db.QueryRow(`SELECT status, (SELECT count(*) FROM file_groups WHERE file_id = files.id AND state = 'verified') FROM files WHERE id = ?`, string(f.ID())).Scan(&status, &verified); err != nil {
		t.Fatal(err)
	}
	if status != "done" || verified != 3 {
		t.Fatalf("files.status %s with %d verified groups", status, verified)
	}
	if got, err := s.VerifiedFractions(ctx); err != nil || got[f.ID()] != 1 {
		t.Fatalf("with every group: %v (%v)", got, err)
	}
}
