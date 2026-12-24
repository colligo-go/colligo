// Package enafake is an ENA for tests: the filereport of the Portal API and
// the FASTQ files under ftp.sra.ebi.ac.uk, served over HTTPS paths by one
// httptest server, with Range, If-Range and an ETag as the real one has.
// Only tests import it.
package enafake

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"crypto/md5"
	"encoding/hex"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// File is one FASTQ of a run, gzipped as ENA serves it, under its base name.
type File struct {
	Base string
	Data []byte
}

type run struct {
	accession string
	layout    string
	status    string
	files     []File
	readCount string
	baseCount string
}

type Server struct {
	t        *testing.T
	srv      *httptest.Server
	mu       sync.Mutex
	runs     []*run
	groups   map[string][]string
	content  map[string][]byte
	etag     map[string]string
	status   map[string]int
	cut      map[string]int
	pauses   map[string]*pause
	noRange  map[string]bool
	requests []string
	ranges   []string
}

func New(t *testing.T) *Server {
	t.Helper()
	s := &Server{t: t, groups: map[string][]string{}, content: map[string][]byte{}, etag: map[string]string{}, status: map[string]int{}, cut: map[string]int{}, pauses: map[string]*pause{}, noRange: map[string]bool{}}
	s.srv = httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(s.srv.Close)
	return s
}

// Gzip compresses plain FASTQ as a file of ENA is.
func Gzip(t *testing.T, plain []byte) []byte {
	t.Helper()
	var b bytes.Buffer
	w, err := gzip.NewWriterLevel(&b, gzip.BestSpeed)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(plain); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// FASTQ makes n reads of the given length whose IDs carry the run accession
// and the spot number, as ENA writes them.
func FASTQ(accession string, n, length int, base byte) []byte {
	var b bytes.Buffer
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&b, "@%s.%d %d/1\n%s\n+\n%s\n", accession, i, i, strings.Repeat(string(base), length), strings.Repeat("F", length))
	}
	return b.Bytes()
}

// RandomFASTQ makes n reads of random bases and qualities, so the gzip of
// it stays large: about 0.9 byte per base. The reads are slices of a pool
// far larger than the 32 KiB gzip looks back over.
func RandomFASTQ(accession string, n, length int, seed uint64) []byte {
	const pool = 1 << 20
	rng := rand.New(rand.NewPCG(seed, seed))
	seq, qual := make([]byte, pool), make([]byte, pool)
	for j := range pool {
		seq[j] = "ACGT"[rng.IntN(4)]
		qual[j] = byte('!' + rng.IntN(41))
	}
	var b bytes.Buffer
	b.Grow(n * (2*length + 32))
	for i := 1; i <= n; i++ {
		at, from := rng.IntN(pool-length), rng.IntN(pool-length)
		fmt.Fprintf(&b, "@%s.%d %d/1\n%s\n+\n%s\n", accession, i, i, seq[at:at+length], qual[from:from+length])
	}
	return b.Bytes()
}

// AddRun publishes a run of the study with its files. The declared
// read_count is the reads of the first file, as ENA declares for a pair;
// base_count is the bases of every file.
func (s *Server) AddRun(study, accession, layout string, files ...File) {
	s.t.Helper()
	r := &run{accession: accession, layout: layout, status: "public", files: files}
	var reads, bases int64
	for i, f := range files {
		n, b := count(s.t, f.Data)
		if i == 0 {
			reads = n
		}
		bases += b
		s.content[filePath(accession, f.Base)] = f.Data
		s.etag[filePath(accession, f.Base)] = fmt.Sprintf(`"%x-%x"`, len(f.Data), i+1)
	}
	r.readCount, r.baseCount = fmt.Sprint(reads), fmt.Sprint(bases)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.runs = append(s.runs, r)
	s.groups[study] = append(s.groups[study], accession)
	s.groups[accession] = []string{accession}
}

// Publish gives a declared run the files it lists from now on, as a source
// that starts to publish the FASTQ of a run it declared without any.
func (s *Server) Publish(accession string, files ...File) {
	s.t.Helper()
	var reads, bases int64
	for i, f := range files {
		n, b := count(s.t, f.Data)
		if i == 0 {
			reads = n
		}
		bases += b
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.runs {
		if r.accession != accession {
			continue
		}
		r.files, r.readCount, r.baseCount = files, fmt.Sprint(reads), fmt.Sprint(bases)
		for i, f := range files {
			s.content[filePath(accession, f.Base)] = f.Data
			s.etag[filePath(accession, f.Base)] = fmt.Sprintf(`"%x-%x"`, len(f.Data), i+1)
		}
	}
}

// RemoveRun takes the run out of the filereport of the study, as a source
// that no longer declares it; its files are still served.
func (s *Server) RemoveRun(study, accession string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.groups[study] = slices.DeleteFunc(s.groups[study], func(a string) bool { return a == accession })
}

// Declare changes what the filereport says about a run without changing
// what is served: column is status or base_count.
func (s *Server) Declare(accession, column, value string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.runs {
		if r.accession == accession {
			switch column {
			case "status":
				r.status = value
			case "base_count":
				r.baseCount = value
			default:
				s.t.Fatalf("enafake: cannot declare %s", column)
			}
		}
	}
}

// Fail makes every request for a file answer with the status code.
func (s *Server) Fail(accession, base string, status int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.status[filePath(accession, base)] = status
}

// CutOnce ends the next response for a file after the given number of body
// bytes, as a dropped connection does.
func (s *Server) CutOnce(accession, base string, after int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cut[filePath(accession, base)] = after
}

type pause struct {
	after   int
	reached chan struct{}
	resume  chan struct{}
}

// Pause holds the next response for a file after the given number of body
// bytes: reached is closed when it gets there, and resume lets it go on.
func (s *Server) Pause(accession, base string, after int) (reached <-chan struct{}, resume func()) {
	p := &pause{after: after, reached: make(chan struct{}), resume: make(chan struct{})}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pauses[filePath(accession, base)] = p
	return p.reached, sync.OnceFunc(func() { close(p.resume) })
}

// IgnoreRanges answers every request for a file with the whole file and a
// 200, as a server that does not resume does.
func (s *Server) IgnoreRanges(accession, base string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.noRange[filePath(accession, base)] = true
}

// Replace serves new bytes under a new ETag for a file, as a source that
// swapped the file does; the filereport is left as it was.
func (s *Server) Replace(accession, base string, data []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.content[filePath(accession, base)] = data
	s.etag[filePath(accession, base)] = fmt.Sprintf(`"%x-swapped"`, len(data))
}

// Swap serves new bytes for a file under a new ETag and declares them in
// the filereport, with the MD5, size and counts of the new bytes, as a
// source that published another file under the same URL does.
func (s *Server) Swap(accession, base string, data []byte) {
	s.t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.runs {
		if r.accession != accession {
			continue
		}
		var reads, bases int64
		for i := range r.files {
			if r.files[i].Base == base {
				r.files[i].Data = data
			}
			n, b := count(s.t, r.files[i].Data)
			if i == 0 {
				reads = n
			}
			bases += b
		}
		r.readCount, r.baseCount = fmt.Sprint(reads), fmt.Sprint(bases)
	}
	s.content[filePath(accession, base)] = data
	s.etag[filePath(accession, base)] = fmt.Sprintf(`"%x-swapped-%x"`, len(data), md5.Sum(data))
}

// Requests lists the path of every file request, in order.
func (s *Server) Requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.requests...)
}

// Ranges lists the Range header of every file request, in order, empty
// for a request of the whole file.
func (s *Server) Ranges() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.ranges...)
}

// Address is the address of the server, for a test whose requests leave
// the process, such as a child process: send them there with the original
// host in X-Original-Host, as HTTPClient does.
func (s *Server) Address() string { return s.srv.URL }

// HTTPClient sends every request, whatever its host and scheme, to this
// server, so the adapter's real Portal API address and the HTTPS addresses
// of fastq_ftp reach it.
func (s *Server) HTTPClient() *http.Client {
	target, err := url.Parse(s.srv.URL)
	if err != nil {
		s.t.Fatal(err)
	}
	return &http.Client{Transport: redirect{to: target, inner: http.DefaultTransport}}
}

type redirect struct {
	to    *url.URL
	inner http.RoundTripper
}

func (r redirect) RoundTrip(req *http.Request) (*http.Response, error) {
	out := req.Clone(req.Context())
	out.URL.Scheme, out.URL.Host = r.to.Scheme, r.to.Host
	out.Header.Set("X-Original-Host", req.URL.Host)
	return r.inner.RoundTrip(out)
}

func filePath(accession, base string) string {
	return "/vol1/fastq/" + accession[:6] + "/" + accession + "/" + base
}

func (s *Server) serve(w http.ResponseWriter, req *http.Request) {
	if req.URL.Path == "/ena/portal/api/filereport" {
		s.report(w, req)
		return
	}
	s.mu.Lock()
	s.requests = append(s.requests, req.URL.Path)
	s.ranges = append(s.ranges, req.Header.Get("Range"))
	data, ok := s.content[req.URL.Path]
	etag, status := s.etag[req.URL.Path], s.status[req.URL.Path]
	cut, hasCut := s.cut[req.URL.Path]
	delete(s.cut, req.URL.Path)
	held := s.pauses[req.URL.Path]
	delete(s.pauses, req.URL.Path)
	if s.noRange[req.URL.Path] {
		req.Header.Del("Range")
		req.Header.Del("If-Range")
	}
	s.mu.Unlock()
	switch {
	case status != 0:
		w.WriteHeader(status)
	case !ok || req.Header.Get("X-Original-Host") != "ftp.sra.ebi.ac.uk":
		http.NotFound(w, req)
	default:
		w.Header().Set("ETag", etag)
		w.Header().Set("Content-Type", "application/octet-stream")
		if hasCut {
			w = &cutWriter{ResponseWriter: w, left: cut}
		}
		if held != nil {
			w = &pausedWriter{ResponseWriter: w, held: held, gone: req.Context().Done()}
		}
		http.ServeContent(w, req, "", time.Time{}, bytes.NewReader(data))
	}
}

func (s *Server) report(w http.ResponseWriter, req *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	accession := req.URL.Query().Get("accession")
	members, ok := s.groups[accession]
	if !ok {
		w.Header().Set("Content-Type", "text/plain")
		io.WriteString(w, "run_accession\tlibrary_layout\tfastq_ftp\tfastq_md5\tfastq_bytes\tread_count\tbase_count\tstatus\n")
		return
	}
	var b strings.Builder
	b.WriteString("run_accession\tlibrary_layout\tfastq_ftp\tfastq_md5\tfastq_bytes\tread_count\tbase_count\tstatus\n")
	for _, r := range s.runs {
		if !contains(members, r.accession) {
			continue
		}
		var urls, sums, sizes []string
		for _, f := range r.files {
			sum := md5.Sum(f.Data)
			urls = append(urls, "ftp.sra.ebi.ac.uk"+filePath(r.accession, f.Base))
			sums = append(sums, hex.EncodeToString(sum[:]))
			sizes = append(sizes, fmt.Sprint(len(f.Data)))
		}
		fmt.Fprintf(&b, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", r.accession, r.layout,
			strings.Join(urls, ";"), strings.Join(sums, ";"), strings.Join(sizes, ";"), r.readCount, r.baseCount, r.status)
	}
	w.Header().Set("Content-Type", "text/plain")
	io.WriteString(w, b.String())
}

type cutWriter struct {
	http.ResponseWriter
	left int
}

func (c *cutWriter) Write(p []byte) (int, error) {
	if len(p) <= c.left {
		c.left -= len(p)
		return c.ResponseWriter.Write(p)
	}
	c.ResponseWriter.Write(p[:c.left])
	c.left = 0
	if f, ok := c.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
	panic(http.ErrAbortHandler)
}

type pausedWriter struct {
	http.ResponseWriter
	held *pause
	sent int
	gone <-chan struct{}
}

func (p *pausedWriter) Write(b []byte) (int, error) {
	if p.held == nil || p.sent+len(b) <= p.held.after {
		n, err := p.ResponseWriter.Write(b)
		p.sent += n
		return n, err
	}
	head, err := p.ResponseWriter.Write(b[:p.held.after-p.sent])
	if err != nil {
		return head, err
	}
	if f, ok := p.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
	close(p.held.reached)
	select {
	case <-p.held.resume:
	case <-p.gone:
	}
	p.held = nil
	rest, err := p.ResponseWriter.Write(b[head:])
	return head + rest, err
}

func contains(list []string, want string) bool {
	for _, have := range list {
		if have == want {
			return true
		}
	}
	return false
}

func count(t *testing.T, gz []byte) (reads, bases int64) {
	t.Helper()
	zr, err := gzip.NewReader(bytes.NewReader(gz))
	if err != nil {
		t.Fatal(err)
	}
	sc := bufio.NewScanner(zr)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	line := 0
	for sc.Scan() {
		if line%4 == 1 {
			reads++
			bases += int64(len(sc.Bytes()))
		}
		line++
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	return reads, bases
}
