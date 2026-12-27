// Package enafake is an ENA for tests: the filereport of the Portal API and
// the FASTQ files, with Range, If-Range and an ETag as the real one has, and
// what the NCBI and the DDBJ say of a run it no longer lists.
package enafake

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"crypto/md5"
	"encoding/hex"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/colligo-go/colligo/internal/facts"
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
	alias     string
	strategy  string
	material  string
}

type Server struct {
	t         *testing.T
	srv       *httptest.Server
	mu        sync.Mutex
	runs      []*run
	groups    map[string][]string
	withdrawn map[string]string
	members   func(http.ResponseWriter, *http.Request)
	atDDBJ    map[string]int
	content   map[string][]byte
	etag      map[string]string
	status    map[string]int
	cut       map[string]int
	pauses    map[string]*pause
	noRange   map[string]bool
	hosts     map[string]http.Handler
	requests  []string
	ranges    []string
}

func New(t *testing.T) *Server {
	t.Helper()
	s := &Server{t: t, groups: map[string][]string{}, withdrawn: map[string]string{}, atDDBJ: map[string]int{}, content: map[string][]byte{}, etag: map[string]string{}, status: map[string]int{}, cut: map[string]int{}, pauses: map[string]*pause{}, noRange: map[string]bool{}, hosts: map[string]http.Handler{}}
	s.srv = httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(s.srv.Close)
	return s
}

func Gzip(t *testing.T, plain []byte) []byte {
	t.Helper()
	return gzipped(t, plain, gzip.BestSpeed)
}

func gzipped(t *testing.T, plain []byte, level int) []byte {
	t.Helper()
	var b bytes.Buffer
	w, err := gzip.NewWriterLevel(&b, level)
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

// Large makes a .fastq.gz of the given number of 8 MiB groups, the last one
// a third full. Its bytes are stored and not compressed, so it is quick to
// build and to read.
func Large(t *testing.T, accession string, groups int) []byte {
	t.Helper()
	const length = 140
	record := len(FASTQ(accession, 1, length, 'A'))
	reads := ((groups-1)*facts.GroupSize + facts.GroupSize/3) / record
	return gzipped(t, FASTQ(accession, reads, length, 'A'), gzip.NoCompression)
}

// AddRun publishes a run of the study with its files, or publishes it again
// after RemoveRun or Withdraw. The declared read_count is the reads of the first
// file, as ENA declares for a pair; base_count is the bases of every file.
func (s *Server) AddRun(study, accession, layout string, files ...File) {
	s.t.Helper()
	r := &run{accession: accession, layout: layout, status: "public", files: files, strategy: "RNA-Seq", material: "TRANSCRIPTOMIC"}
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
	s.runs = append(slices.DeleteFunc(s.runs, func(before *run) bool { return before.accession == accession }), r)
	s.groups[study] = append(s.groups[study], accession)
	s.groups[accession] = []string{accession}
	delete(s.withdrawn, accession)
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

// Withdraw takes a run out of every answer of the ENA. The list of the NCBI
// keeps it out of the public under this word, or says nothing of it when the
// word is empty.
func (s *Server) Withdraw(accession, word string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for group := range s.groups {
		s.groups[group] = slices.DeleteFunc(s.groups[group], func(a string) bool { return a == accession })
	}
	if word != "" {
		s.withdrawn[accession] = word
	}
}

// ServeRunMembers answers for the list of runs of the NCBI in place of the
// one made of the runs given to AddRun and Withdraw.
func (s *Server) ServeRunMembers(serve http.HandlerFunc) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.members = serve
}

// AnswerAtDDBJ gives the status of the page of a run at the DDBJ, which is
// 404 for every other run.
func (s *Server) AnswerAtDDBJ(accession string, status int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.atDDBJ[accession] = status
}

// RunMembers writes the list of runs of the NCBI, SRA_Run_Members.tab: the
// runs out of the public in order, each with its word, and then the public.
func RunMembers(withdrawn map[string]string, public []string) []byte {
	var b bytes.Buffer
	b.WriteString("Run\tMember_Name\tExperiment\tSample\tStudy\tSpots\tBases\tStatus\tBioSample\n")
	for _, run := range slices.Sorted(maps.Keys(withdrawn)) {
		fmt.Fprintf(&b, "%s\t-\t-\t-\t-\t-\t-\t%s\t-\n", run, withdrawn[run])
	}
	for _, run := range slices.Sorted(slices.Values(public)) {
		number := run[3:]
		fmt.Fprintf(&b, "%s\tdefault\tSRX%s\tSRS%s\tSRP%s\t767956\t224193975\tlive\tSAMN%s\n", run, number, number, number, number)
	}
	return b.Bytes()
}

// ServeAsNCBI serves the bytes as the NCBI does its list: by ranges, under
// the time of the last change and with no media type.
func ServeAsNCBI(w http.ResponseWriter, req *http.Request, changed time.Time, list []byte) {
	w.Header()["Content-Type"] = nil
	http.ServeContent(w, req, "", changed, bytes.NewReader(list))
}

// Declare changes what the filereport says about a run without changing
// what is served: column is status, a count or one that says what the
// library is. A run is of the sample of GEO that its experiment_alias names.
func (s *Server) Declare(accession, column, value string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.runs {
		if r.accession == accession {
			switch column {
			case "status":
				r.status = value
			case "read_count":
				r.readCount = value
			case "base_count":
				r.baseCount = value
			case "experiment_alias":
				r.alias = value
			case "library_strategy":
				r.strategy = value
			case "library_source":
				r.material = value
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

func (s *Server) Requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.requests...)
}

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
func (s *Server) HTTPClient() *http.Client { return ClientOf(s.t, s.srv.URL) }

// ClientOf sends every request to the server at this address, with the host
// that was asked in X-Original-Host.
func ClientOf(t *testing.T, address string) *http.Client {
	t.Helper()
	target, err := url.Parse(address)
	if err != nil {
		t.Fatal(err)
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

// Host answers for another host of the internet with serve.
func (s *Server) Host(host string, serve http.Handler) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.hosts[host] = serve
}

// Release is the folder of a release as GENCODE publishes it: its files, by
// name, and the MD5SUMS of them.
type Release map[string][]byte

func (r Release) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	base := path.Base(req.URL.Path)
	if base == "MD5SUMS" {
		for name, data := range r {
			fmt.Fprintf(w, "%x  %s\n", md5.Sum(data), name)
		}
		return
	}
	data, ok := r[base]
	if !ok {
		http.NotFound(w, req)
		return
	}
	w.Header().Set("ETag", fmt.Sprintf(`"%x"`, md5.Sum(data)))
	http.ServeContent(w, req, "", time.Time{}, bytes.NewReader(data))
}

func (s *Server) serve(w http.ResponseWriter, req *http.Request) {
	s.mu.Lock()
	other := s.hosts[req.Header.Get("X-Original-Host")]
	s.mu.Unlock()
	switch {
	case other != nil:
		other.ServeHTTP(w, req)
		return
	case req.URL.Path == "/ena/portal/api/filereport":
		s.report(w, req)
		return
	case req.URL.Path == "/ena/portal/api/search":
		s.search(w, req)
		return
	case req.Header.Get("X-Original-Host") == "ftp.ncbi.nlm.nih.gov":
		s.runMembers(w, req)
		return
	case req.Header.Get("X-Original-Host") == "ddbj.nig.ac.jp":
		s.ddbjEntry(w, req)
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
	if strings.HasPrefix(accession, "GS") {
		w.Header().Set("Content-Type", "text/plain")
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	s.table(w, s.groups[accession])
}

func (s *Server) table(w http.ResponseWriter, members []string) {
	var b strings.Builder
	b.WriteString("run_accession\tlibrary_layout\tfastq_ftp\tfastq_md5\tfastq_bytes\tread_count\tbase_count\tstatus\texperiment_alias\tlibrary_strategy\tlibrary_source\n")
	for _, r := range s.runs {
		if !slices.Contains(members, r.accession) {
			continue
		}
		var urls, sums, sizes []string
		for _, f := range r.files {
			sum := md5.Sum(f.Data)
			urls = append(urls, "ftp.sra.ebi.ac.uk"+filePath(r.accession, f.Base))
			sums = append(sums, hex.EncodeToString(sum[:]))
			sizes = append(sizes, fmt.Sprint(len(f.Data)))
		}
		fmt.Fprintf(&b, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", r.accession, r.layout,
			strings.Join(urls, ";"), strings.Join(sums, ";"), strings.Join(sizes, ";"), r.readCount, r.baseCount, r.status, r.alias, r.strategy, r.material)
	}
	w.Header().Set("Content-Type", "text/plain")
	io.WriteString(w, b.String())
}

var aliasClause = regexp.MustCompile(`(study|sample|experiment)_alias="([^"]*)"`)

func (s *Server) search(w http.ResponseWriter, req *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if clauses := aliasClause.FindAllStringSubmatch(req.URL.Query().Get("query"), -1); clauses != nil {
		var found []string
		for _, r := range s.runs {
			sample, _, _ := strings.Cut(r.alias, "_")
			listed := slices.Contains(s.groups[r.accession], r.accession)
			for _, clause := range clauses {
				if of, name := clause[1], clause[2]; of == "study" && slices.Contains(s.groups[name], r.accession) || listed && (of == "sample" && sample == name || of == "experiment" && r.alias == name) {
					found = append(found, r.accession)
				}
			}
		}
		s.table(w, found)
		return
	}
	w.Header().Set("Content-Type", "text/plain")
	io.WriteString(w, "run_accession\n")
	for _, run := range strings.Split(req.URL.Query().Get("includeAccessions"), ",") {
		if slices.Contains(s.groups[run], run) {
			io.WriteString(w, run+"\n")
		}
	}
}

var membersChanged = time.Date(2026, 12, 24, 10, 16, 56, 0, time.UTC)

func (s *Server) runMembers(w http.ResponseWriter, req *http.Request) {
	s.mu.Lock()
	serve := s.members
	var public []string
	for _, r := range s.runs {
		if _, out := s.withdrawn[r.accession]; !out {
			public = append(public, r.accession)
		}
	}
	withdrawn := map[string]string{"DRR000235": "suppressed"}
	maps.Copy(withdrawn, s.withdrawn)
	s.mu.Unlock()
	switch {
	case serve != nil:
		serve(w, req)
	case req.URL.Path != "/sra/reports/Metadata/SRA_Run_Members.tab":
		http.NotFound(w, req)
	default:
		ServeAsNCBI(w, req, membersChanged, RunMembers(withdrawn, public))
	}
}

func (s *Server) ddbjEntry(w http.ResponseWriter, req *http.Request) {
	run, ok := strings.CutPrefix(req.URL.Path, "/search/api/entries/sra-run/")
	s.mu.Lock()
	status := s.atDDBJ[run]
	s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if !ok || status == 0 {
		w.Header().Set("Content-Type", "application/problem+json")
		status = http.StatusNotFound
	}
	w.WriteHeader(status)
	io.WriteString(w, `{}`)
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
