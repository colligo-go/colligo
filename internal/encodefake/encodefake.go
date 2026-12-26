// Package encodefake is an ENCODE portal for tests: the search that lists the
// FASTQ files of an experiment, and their downloads, which it sends to a signed
// address of one of its two buckets, as the real one does.
package encodefake

import (
	"bytes"
	"compress/gzip"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/colligo-go/colligo/internal/enafake"
)

const (
	portal        = "www.encodeproject.org"
	publicBucket  = "encode-public.s3.amazonaws.com"
	privateBucket = "encode-private.s3.amazonaws.com"
)

// Signature is in the address that a download is sent to. A program that keeps
// credentials to itself neither prints nor stores it.
const Signature = "f00dfeedf00dfeedf00dfeedf00dfeed"

// File is one FASTQ file as the portal lists it. An empty Status is released,
// an empty Output reads, and an empty Assay total RNA-seq. End and Mate make it
// one read of a pair. Reads is counted in Data when it is zero.
type File struct {
	Experiment string
	Accession  string
	Status     string
	Output     string
	Assay      string
	End        string
	Mate       string
	IndexOf    string
	Library    string
	Successor  string
	Reads      int64
	NotThere   bool
	Data       []byte
}

type Server struct {
	t        *testing.T
	srv      *httptest.Server
	mu       sync.Mutex
	files    []File
	requests []string
}

func New(t *testing.T) *Server {
	t.Helper()
	s := &Server{t: t}
	s.srv = httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(s.srv.Close)
	return s
}

// HTTPClient sends every request, whatever its host and scheme, to this server.
func (s *Server) HTTPClient() *http.Client { return enafake.ClientOf(s.t, s.srv.URL) }

// Put lists the files, each in place of the one that has its number.
func (s *Server) Put(files ...File) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, f := range files {
		s.files = append(slices.DeleteFunc(s.files, func(before File) bool { return before.Accession == f.Accession }), f)
	}
}

// Change edits a file that the portal lists, as when it is archived or revoked.
func (s *Server) Change(accession string, change func(*File)) {
	s.t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.files, func(f File) bool { return f.Accession == accession })
	if i < 0 {
		s.t.Fatalf("encodefake: the portal does not list %s", accession)
	}
	change(&s.files[i])
}

// Remove takes the files out of every answer, as the portal does with one that
// it deleted.
func (s *Server) Remove(accessions ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.files = slices.DeleteFunc(s.files, func(f File) bool { return slices.Contains(accessions, f.Accession) })
}

// Requests has the downloads that arrived at a bucket, as bucket and file name.
func (s *Server) Requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.requests)
}

func (s *Server) serve(w http.ResponseWriter, req *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	host := req.Header.Get("X-Original-Host")
	switch {
	case host == portal && req.URL.Path == "/search/":
		s.search(w, req)
	case host == portal:
		s.send(w, req)
	case host == publicBucket || host == privateBucket:
		s.download(w, req, host)
	default:
		http.NotFound(w, req)
	}
}

func (s *Server) search(w http.ResponseWriter, req *http.Request) {
	query := req.URL.Query()
	rows := []map[string]any{}
	for _, f := range s.files {
		if !slices.Contains(query["dataset"], "/experiments/"+f.Experiment+"/") {
			continue
		}
		row := map[string]any{"@id": link(f.Accession), "@type": []string{"File", "Item"}}
		for field, value := range s.fieldsOf(f) {
			if slices.Contains(query["field"], field) {
				row[field] = value
			}
		}
		if slices.Contains(query["field"], "replicate.library.accession") && f.Library != "" {
			row["replicate"] = map[string]any{"library": map[string]any{"accession": f.Library}}
		}
		rows = append(rows, row)
	}
	w.Header().Set("Content-Type", "application/json; charset=UTF-8")
	said := "Success"
	if len(rows) == 0 {
		said = "No results found"
		w.WriteHeader(http.StatusNotFound)
	}
	if err := json.NewEncoder(w).Encode(map[string]any{"@graph": rows, "total": len(rows), "notification": said}); err != nil {
		s.t.Error(err)
	}
}

func (s *Server) fieldsOf(f File) map[string]any {
	sum := md5.Sum(f.Data)
	fields := map[string]any{
		"accession": f.Accession, "status": or(f.Status, "released"), "output_type": or(f.Output, "reads"),
		"assay_title": or(f.Assay, "total RNA-seq"), "run_type": "single-ended", "no_file_available": f.NotThere,
		"href": link(f.Accession) + "@@download/" + f.Accession + ".fastq.gz", "file_size": len(f.Data), "md5sum": hex.EncodeToString(sum[:]),
		"read_count": f.Reads, "superseded_by": []string{},
	}
	if f.Reads == 0 {
		fields["read_count"] = s.readsIn(f.Data)
	}
	if f.End != "" {
		fields["run_type"], fields["paired_end"], fields["paired_with"] = "paired-ended", f.End, link(f.Mate)
	}
	if f.IndexOf != "" {
		fields["index_of"] = []string{link(f.IndexOf)}
	}
	if f.Successor != "" {
		fields["superseded_by"] = []string{link(f.Successor)}
	}
	return fields
}

func link(accession string) string { return "/files/" + accession + "/" }

func or(value, otherwise string) string {
	if value == "" {
		return otherwise
	}
	return value
}

func (s *Server) readsIn(gz []byte) int {
	zr, err := gzip.NewReader(bytes.NewReader(gz))
	if err != nil {
		return 0
	}
	plain, err := io.ReadAll(zr)
	if err != nil {
		s.t.Error(err)
	}
	return bytes.Count(plain, []byte("\n")) / 4
}

func (s *Server) asked(req *http.Request) (File, bool) {
	name := req.URL.Path[strings.LastIndex(req.URL.Path, "/")+1:]
	i := slices.IndexFunc(s.files, func(f File) bool { return f.Accession+".fastq.gz" == name })
	if i < 0 {
		return File{}, false
	}
	return s.files[i], true
}

func (s *Server) send(w http.ResponseWriter, req *http.Request) {
	f, found := s.asked(req)
	if !found {
		http.NotFound(w, req)
		return
	}
	if f.NotThere {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	to := publicBucket
	if f.Status == "revoked" {
		to = privateBucket
	}
	w.Header().Set("Location", fmt.Sprintf("https://%s/2026/12/25/%s.fastq.gz?X-Amz-Expires=129600&X-Amz-Signature=%s", to, f.Accession, Signature))
	w.WriteHeader(http.StatusTemporaryRedirect)
}

func (s *Server) download(w http.ResponseWriter, req *http.Request, bucket string) {
	f, found := s.asked(req)
	if !found || req.URL.Query().Get("X-Amz-Signature") != Signature {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	name, _, _ := strings.Cut(bucket, ".")
	s.requests = append(s.requests, name+" "+f.Accession)
	w.Header().Set("ETag", fmt.Sprintf(`"%x"`, md5.Sum(f.Data)))
	w.Header().Set("Content-Type", "binary/octet-stream")
	http.ServeContent(w, req, "", time.Time{}, bytes.NewReader(f.Data))
}
