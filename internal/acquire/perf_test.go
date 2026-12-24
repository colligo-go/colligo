package acquire

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/colligo-go/colligo/internal/verifier"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
	"github.com/colligo-go/colligo/transport"
)

type throttled struct {
	http.ResponseWriter
	rate  float64
	start time.Time
	sent  int64
}

func (w *throttled) Write(p []byte) (int, error) {
	written := 0
	for len(p) > 0 {
		chunk := p[:min(len(p), 64<<10)]
		n, err := w.ResponseWriter.Write(chunk)
		written += n
		w.sent += int64(n)
		if err != nil {
			return written, err
		}
		if due := time.Duration(float64(w.sent) / w.rate * float64(time.Second)); due > time.Since(w.start) {
			time.Sleep(due - time.Since(w.start))
		}
		p = p[n:]
	}
	return written, nil
}

func perfServer(t *testing.T, path string, megabytesPerSecond float64) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		f, err := os.Open(path)
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		defer f.Close()
		w.Header().Set("ETag", `"perf-1"`)
		if megabytesPerSecond > 0 {
			w = &throttled{ResponseWriter: w, rate: megabytesPerSecond * (1 << 20), start: time.Now()}
		}
		http.ServeContent(w, req, "", time.Time{}, f)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func md5Of(t *testing.T, path string) string {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	h := md5.New()
	if _, err := io.Copy(h, f); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func median(d []time.Duration) time.Duration {
	s := slices.Clone(d)
	slices.Sort(s)
	return s[len(s)/2]
}

func TestPerformanceGetAgainstCurl(t *testing.T) {
	if os.Getenv("COLLIGO_PERF") == "" {
		t.Skip("set COLLIGO_PERF=1 to run the performance benchmark")
	}
	if _, err := exec.LookPath("curl"); err != nil {
		t.Fatal("curl not found: the floor of get cannot be measured")
	}
	path := filepath.Join(os.Getenv("COLLIGO_PERF_DIR"), "perf_1024mb.fastq.gz")
	info, err := os.Stat(path)
	if err != nil {
		t.Skipf("no %s: run TestPerformanceFloor in facts with the same COLLIGO_PERF_DIR first, which writes it", path)
	}
	rate := 0.0
	if v := os.Getenv("COLLIGO_PERF_RATE_MB"); v != "" {
		if rate, err = strconv.ParseFloat(v, 64); err != nil {
			t.Fatal(err)
		}
	}
	rounds := 3
	if v := os.Getenv("COLLIGO_PERF_ROUNDS"); v != "" {
		if rounds, err = strconv.Atoi(v); err != nil {
			t.Fatal(err)
		}
	}
	srv := perfServer(t, path, rate)
	url := srv.URL + "/perf.fastq.gz"
	endpoint, err := secret.NewEndpoint(url)
	if err != nil {
		t.Fatal(err)
	}
	decl := verifier.Declaration{Source: "ena", Accession: "SRR0000009", Samples: []model.Sample{{
		Accession: "SRR0000009", Layout: "SINGLE", SourceStatus: "public",
		Artifacts: []model.Artifact{{URL: endpoint, Name: secret.NewName("SRR0000009.fastq.gz"), Size: info.Size(), MD5: md5Of(t, path)}},
	}}}
	net, err := transport.New([]string{"127.0.0.1"}, transport.WithDefaultRate(1000))
	if err != nil {
		t.Fatal(err)
	}

	var curls, gets []time.Duration
	for round := 0; round < rounds; round++ {
		dir := t.TempDir()
		start := time.Now()
		var stderr bytes.Buffer
		cmd := exec.Command("curl", "-sS", "-o", filepath.Join(dir, "curl.fastq.gz"), url)
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			t.Fatalf("curl: %v %s", err, stderr.String())
		}
		curls = append(curls, time.Since(start))

		dir = t.TempDir()
		start = time.Now()
		res, err := Get(context.Background(), net, decl, Options{Dir: secret.NewName(dir), Jobs: 1})
		if err != nil || !res.Complete {
			t.Fatalf("get: complete %v, error %v, files %+v", res.Complete, err, res.Files)
		}
		gets = append(gets, time.Since(start))
		t.Logf("round %d: curl %.2fs, get %.2fs", round+1, curls[round].Seconds(), gets[round].Seconds())
	}
	c, g := median(curls), median(gets)
	limit := "no limit"
	if rate > 0 {
		limit = fmt.Sprintf("%.0f MiB/s", rate)
	}
	t.Logf("file %.0f MiB compressed, server %s, %d rounds alternating: curl %.2fs, get %.2fs (medians), get = %.1f%% of curl (target <= 105%% when the network is the bottleneck)",
		float64(info.Size())/(1<<20), limit, rounds, c.Seconds(), g.Seconds(), 100*float64(g)/float64(c))
}
