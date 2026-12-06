package fetch

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/md5"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/colligo-go/colligo/internal/enafake"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
	"github.com/colligo-go/colligo/source/ena"
	"github.com/colligo-go/colligo/source/gencode"
	"github.com/colligo-go/colligo/store"
	"github.com/colligo-go/colligo/transport"
	"github.com/colligo-go/colligo/verifier"

	_ "modernc.org/sqlite"
)

type study struct {
	t    *testing.T
	root string
	db   secret.Name
	ena  *enafake.Server
	net  *transport.Client
}

func newStudy(t *testing.T) *study {
	t.Helper()
	root := t.TempDir()
	s := &study{t: t, root: root, db: secret.NewName(filepath.Join(root, "study.db")), ena: enafake.New(t)}
	s.net = client(t, s.ena.HTTPClient())
	return s
}

func client(t *testing.T, hc *http.Client) *transport.Client {
	t.Helper()
	c, err := transport.New(
		transport.WithHTTPClient(hc),
		transport.WithDefaultRate(1000),
		transport.WithRate("ebi.ac.uk", 1000),
		transport.WithMaxAttempts(1),
		transport.WithJitter(func(time.Duration) time.Duration { return 0 }),
	)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func (s *study) open() (*store.Store, *store.Run) {
	s.t.Helper()
	st, err := store.Open(context.Background(), s.db, store.WithStudy("test", "public"))
	if err != nil {
		s.t.Fatal(err)
	}
	s.t.Cleanup(func() { st.Close() })
	run, err := st.BeginRun(context.Background(), store.RunMeta{Step: "fetch", ArgvShape: "fetch <accession>"})
	if err != nil {
		s.t.Fatal(err)
	}
	return st, run
}

func (s *study) run(adapter Request) (Result, error) {
	s.t.Helper()
	_, run := s.open()
	res, err := Fetch(context.Background(), run, s.net, adapter, Options{Root: secret.NewName(s.root), Jobs: 2})
	code := 4
	if err == nil {
		code = res.ExitCode(false)
	}
	if endErr := run.End(code); endErr != nil {
		s.t.Fatal(endErr)
	}
	return res, err
}

func (s *study) query(q string, args ...any) *sql.Row {
	s.t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(s.root, "study.db")+"?mode=ro")
	if err != nil {
		s.t.Fatal(err)
	}
	s.t.Cleanup(func() { db.Close() })
	return db.QueryRow(q, args...)
}

func (s *study) enaRequest(accession string) Request {
	return Request{Source: ena.New(ena.WithTransport(s.net)), Accession: accession, Classification: "public"}
}

func (s *study) pairedAndSingle() {
	s.ena.AddRun("PRJEB0001", "SRR0000001", "PAIRED",
		enafake.File{Base: "SRR0000001_1.fastq.gz", Data: enafake.Gzip(s.t, enafake.FASTQ("SRR0000001", 40, 50, 'A'))},
		enafake.File{Base: "SRR0000001_2.fastq.gz", Data: enafake.Gzip(s.t, enafake.FASTQ("SRR0000001", 40, 50, 'C'))})
	s.ena.AddRun("PRJEB0001", "SRR0000002", "SINGLE",
		enafake.File{Base: "SRR0000002.fastq.gz", Data: enafake.Gzip(s.t, enafake.FASTQ("SRR0000002", 30, 70, 'G'))})
}

func TestAFetchRecordsTheStudyAndDownloadsEveryFile(t *testing.T) {
	s := newStudy(t)
	s.pairedAndSingle()
	res, err := s.run(s.enaRequest("PRJEB0001"))
	if err != nil {
		t.Fatal(err)
	}
	if !res.Complete || res.ExitCode(false) != verifier.ExitOK || len(res.Files) != 3 || res.Experiment != "PRJEB0001" {
		t.Fatalf("result complete %v code %d files %d", res.Complete, res.ExitCode(false), len(res.Files))
	}
	var done, rooted int
	if err := s.query(`SELECT count(*), count(blake3_root) FROM files WHERE status = 'done'`).Scan(&done, &rooted); err != nil || done != 3 || rooted != 3 {
		t.Fatalf("%d files done, %d with a root (%v)", done, rooted, err)
	}
	var path string
	if err := s.query(`SELECT path FROM files WHERE path LIKE '%_1.fastq.gz'`).Scan(&path); err != nil || path != "ena/PRJEB0001/SRR0000001_1.fastq.gz" {
		t.Fatalf("path %q (%v): stored relative to the study root", path, err)
	}
	if _, err := os.Stat(filepath.Join(s.root, "ena", "PRJEB0001", "SRR0000002.fastq.gz")); err != nil {
		t.Fatal(err)
	}
	var paired, single int
	if err := s.query(`SELECT count(*) FILTER (WHERE paired = 1), count(*) FILTER (WHERE paired = 0) FROM samples`).Scan(&paired, &single); err != nil || paired != 1 || single != 1 {
		t.Fatalf("%d paired and %d single samples (%v)", paired, single, err)
	}
	var withoutFacts int
	if err := s.query(`SELECT count(*) FROM files f WHERE NOT EXISTS (SELECT 1 FROM facts WHERE root = f.blake3_root AND kind = 'digests')`).Scan(&withoutFacts); err != nil || withoutFacts != 0 {
		t.Fatalf("%d files without their facts (%v)", withoutFacts, err)
	}
	var classification, kind string
	if err := s.query(`SELECT s.classification, e.type FROM sources s JOIN experiments e ON e.source = s.id`).Scan(&classification, &kind); err != nil || classification != "public" || kind != "unknown" {
		t.Fatalf("source %s experiment type %s (%v)", classification, kind, err)
	}
	st, _ := s.open()
	body, ok, err := st.RawResponse(context.Background(), "ena", "PRJEB0001")
	if err != nil || !ok || !bytes.HasPrefix(body, []byte("run_accession\t")) {
		t.Fatalf("raw response %q %v %v", body, ok, err)
	}
}

func TestASecondFetchReadsAgainAndNeverRecordsAFactTwice(t *testing.T) {
	s := newStudy(t)
	s.pairedAndSingle()
	if _, err := s.run(s.enaRequest("PRJEB0001")); err != nil {
		t.Fatal(err)
	}
	var facts int
	if err := s.query(`SELECT count(*) FROM facts`).Scan(&facts); err != nil {
		t.Fatal(err)
	}
	requests := len(s.ena.Requests())
	res, err := s.run(s.enaRequest("PRJEB0001"))
	if err != nil || !res.Complete {
		t.Fatalf("second fetch complete %v: %v", res.Complete, err)
	}
	if len(s.ena.Requests()) != requests {
		t.Fatalf("a second fetch downloaded again: %v", s.ena.Requests()[requests:])
	}
	var again, runs int
	if err := s.query(`SELECT count(*), (SELECT count(DISTINCT run_id) FROM facts) FROM facts`).Scan(&again, &runs); err != nil || again != facts || runs != 1 {
		t.Fatalf("%d facts after %d, from %d runs: a fact is never recorded twice", again, facts, runs)
	}
}

func TestAFileThatFailsLeavesTheStudyIncomplete(t *testing.T) {
	s := newStudy(t)
	s.pairedAndSingle()
	s.ena.Declare("SRR0000002", "base_count", "1")
	s.ena.Fail("SRR0000001", "SRR0000001_2.fastq.gz", 404)
	res, err := s.run(s.enaRequest("PRJEB0001"))
	if err != nil {
		t.Fatal(err)
	}
	if res.Complete || res.ExitCode(false) == verifier.ExitOK {
		t.Fatalf("complete %v code %d", res.Complete, res.ExitCode(false))
	}
	var notDone int
	if err := s.query(`SELECT count(*) FROM files WHERE status <> 'done'`).Scan(&notDone); err != nil || notDone != 1 {
		t.Fatalf("%d files not done (%v)", notDone, err)
	}
}

func TestASourceThatFailsKeepsItsResponseAndDownloadsNothing(t *testing.T) {
	s := newStudy(t)
	res, err := s.run(s.enaRequest("PRJEB9999"))
	var failed *SourceFailedError
	var nf *model.NotFoundError
	if !errors.As(err, &failed) || !errors.As(err, &nf) || len(res.Files) != 0 {
		t.Fatalf("got %v with %d files", err, len(res.Files))
	}
	var raws, files int
	if err := s.query(`SELECT (SELECT count(*) FROM raw_responses), (SELECT count(*) FROM files)`).Scan(&raws, &files); err != nil || raws != 1 || files != 0 {
		t.Fatalf("%d raw responses, %d files (%v)", raws, files, err)
	}
}

func gz(t *testing.T, plain string) []byte {
	t.Helper()
	var b bytes.Buffer
	w := gzip.NewWriter(&b)
	if _, err := io.WriteString(w, plain); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

type release struct {
	files map[string][]byte
}

func (r release) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	base := filepath.Base(req.URL.Path)
	if base == "MD5SUMS" {
		var b strings.Builder
		for name, data := range r.files {
			sum := md5.Sum(data)
			fmt.Fprintf(&b, "%s  %s\n", hex.EncodeToString(sum[:]), name)
		}
		io.WriteString(w, b.String())
		return
	}
	data, ok := r.files[base]
	if !ok {
		http.NotFound(w, req)
		return
	}
	w.Header().Set("ETag", fmt.Sprintf(`"%x"`, md5.Sum(data)))
	http.ServeContent(w, req, "", time.Time{}, bytes.NewReader(data))
}

func TestAReferenceWhoseReleaseNothingConfirmsIsBlocking(t *testing.T) {
	s := newStudy(t)
	gtf := "##description: evidence-based annotation of the human genome (GRCh38), version 44 (Ensembl 110)\n##provider: GENCODE\nchr1\tHAVANA\tgene\t11869\t14409\t.\t+\t.\tgene_id \"ENSG00000290825.1\"; gene_type \"lncRNA\"; gene_name \"DDX11L2\";\n"
	fasta := ">chr1 1\nACGTACGTNN\n>chr2 2\nGGGGCCCC\n"
	srv := httptest.NewServer(release{files: map[string][]byte{
		"gencode.v44.annotation.gtf.gz":        gz(t, gtf),
		"GRCh38.primary_assembly.genome.fa.gz": gz(t, fasta),
	}})
	defer srv.Close()
	base, err := secret.NewEndpoint(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	s.net = client(t, srv.Client())
	req := Request{Source: gencode.New(gencode.WithTransport(s.net), gencode.WithBaseURL(base)), Accession: "44", Classification: "public"}
	res, err := s.run(req)
	if err != nil {
		t.Fatal(err)
	}
	if res.Experiment != "GENCODE 44" || len(res.Assets) != 2 || res.Complete || res.ExitCode(false) != verifier.ExitIncomplete {
		t.Fatalf("experiment %s assets %+v complete %v code %d", res.Experiment, res.Assets, res.Complete, res.ExitCode(false))
	}
	for _, a := range res.Assets {
		if a.Confidence != "inferred" || a.Assembly != "GRCh38" || a.Release != "GENCODE 44" {
			t.Fatalf("asset %+v", a)
		}
	}
	var unconfirmed *UnconfirmedError
	for _, f := range res.Files {
		if !errors.As(f.Err, &unconfirmed) || f.Severity() != model.Blocking {
			t.Fatalf("file %s err %v", f.Name, f.Err)
		}
	}
	var assets, blocking int
	var kind, path string
	if err := s.query(`SELECT (SELECT count(*) FROM reference_assets), (SELECT count(*) FROM discrepancies WHERE field = 'release_unconfirmed' AND severity = 'blocking')`).Scan(&assets, &blocking); err != nil || assets != 2 || blocking != 2 {
		t.Fatalf("%d assets, %d blocking discrepancies (%v)", assets, blocking, err)
	}
	if err := s.query(`SELECT r.asset_kind, f.path FROM reference_assets r JOIN files f ON f.id = r.file_id WHERE r.asset_kind = 'gtf'`).Scan(&kind, &path); err != nil || path != "gencode/GENCODE_44/gencode.v44.annotation.gtf.gz" {
		t.Fatalf("asset %s at %s (%v)", kind, path, err)
	}
	var role string
	if err := s.query(`SELECT role FROM samples`).Scan(&role); err != nil || role != "reference" {
		t.Fatalf("role %q (%v)", role, err)
	}
}

func TestAReferenceAskedWithoutItsGenomeTakesTheAssemblyFromMD5SUMS(t *testing.T) {
	s := newStudy(t)
	srv := httptest.NewServer(release{files: map[string][]byte{
		"gencode.v44.annotation.gtf.gz":        gz(t, "##provider: GENCODE\nchr1\tHAVANA\tgene\t11869\t14409\t.\t+\t.\tgene_id \"ENSG00000290825.1\"; gene_type \"lncRNA\";\n"),
		"gencode.v44.transcripts.fa.gz":        gz(t, ">ENST00000456328.2|ENSG00000290825.1|\nACGT\n"),
		"GRCh38.primary_assembly.genome.fa.gz": gz(t, ">chr1\nACGT\n"),
	}})
	defer srv.Close()
	base, err := secret.NewEndpoint(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	s.net = client(t, srv.Client())
	adapter := gencode.New(gencode.WithTransport(s.net), gencode.WithBaseURL(base), gencode.WithAssets(gencode.KindGTF, gencode.KindTranscripts))
	res, err := s.run(Request{Source: adapter, Accession: "44", Classification: "public"})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Files) != 2 || len(res.Assets) != 2 {
		t.Fatalf("files %d assets %+v", len(res.Files), res.Assets)
	}
	kinds := map[string]string{}
	for _, a := range res.Assets {
		kinds[a.Kind] = a.Assembly
	}
	if kinds[gencode.KindGTF] != "GRCh38" || kinds[gencode.KindTranscripts] != "GRCh38" {
		t.Fatalf("assets %+v", res.Assets)
	}
}

func TestTheOfficialChecksumOfTheFileConfirmsItsRelease(t *testing.T) {
	r44, _ := gencode.ParseRelease("44")
	if !confirmed("ee330cfe6d0654ba9b9cf434d5c1bfb1", "gencode.v44.annotation.gtf.gz", r44) {
		t.Fatal("the official MD5 of the 44 annotation did not confirm it")
	}
	if confirmed("ee330cfe6d0654ba9b9cf434d5c1bfb1", "gencode.v44.annotation.gtf.gz", gencode.Release{Number: "48"}) {
		t.Fatal("the 44 annotation confirmed release 48")
	}
	if confirmed("ee330cfe6d0654ba9b9cf434d5c1bfb1", "GRCh38.primary_assembly.genome.fa.gz", r44) {
		t.Fatal("the MD5 of the annotation confirmed the genome")
	}
	m33, _ := gencode.ParseRelease("M33")
	if confirmed("ee330cfe6d0654ba9b9cf434d5c1bfb1", "gencode.v44.annotation.gtf.gz", m33) {
		t.Fatal("a human file confirmed a mouse release")
	}
}

func TestAnExperimentThatCannotNameADirectoryIsRefused(t *testing.T) {
	for _, bad := range []string{"", ".", "..", "a/b", "a\x00b", strings.Repeat("x", 256)} {
		if _, err := experimentDir(secret.NewName("/s"), "ena", bad); err == nil {
			t.Errorf("experiment %q named a directory", bad)
		}
	}
	dir, err := experimentDir(secret.NewName("/s"), "gencode", "GENCODE 44")
	if err != nil || dir.String() != "/s/gencode/GENCODE_44" {
		t.Fatalf("dir %s (%v)", dir, err)
	}
}

type slowRedirect struct {
	to *url.URL
}

func (r slowRedirect) RoundTrip(req *http.Request) (*http.Response, error) {
	out := req.Clone(req.Context())
	out.URL.Scheme, out.URL.Host = r.to.Scheme, r.to.Host
	out.Header.Set("X-Original-Host", req.URL.Host)
	resp, err := http.DefaultTransport.RoundTrip(out)
	if err != nil {
		return nil, err
	}
	if !strings.HasPrefix(req.URL.Path, "/ena/") {
		resp.Body = slowBody{resp.Body}
	}
	return resp, nil
}

type slowBody struct{ io.ReadCloser }

func (b slowBody) Read(p []byte) (int, error) {
	time.Sleep(2 * time.Millisecond)
	return b.ReadCloser.Read(p[:min(len(p), 32<<10)])
}

func TestFetchChildProcess(t *testing.T) {
	address := os.Getenv("COLLIGO_FETCH_CHILD")
	if address == "" {
		t.Skip("run only as the child of TestAKilledFetchResumesWithTheSourceChecksum")
	}
	to, err := url.Parse(address)
	if err != nil {
		t.Fatal(err)
	}
	root := os.Getenv("COLLIGO_FETCH_ROOT")
	st, err := store.Open(context.Background(), secret.NewName(filepath.Join(root, "study.db")), store.WithStudy("test", "public"))
	if err != nil {
		t.Fatal(err)
	}
	run, err := st.BeginRun(context.Background(), store.RunMeta{Step: "fetch", ArgvShape: "fetch <accession>"})
	if err != nil {
		t.Fatal(err)
	}
	net := client(t, &http.Client{Transport: slowRedirect{to: to}})
	_, err = Fetch(context.Background(), run, net, Request{Source: ena.New(ena.WithTransport(net)), Accession: "SRR0000009", Classification: "public"}, Options{Root: secret.NewName(root), Jobs: 1})
	t.Fatalf("the child was not killed: %v", err)
}

func TestAKilledFetchResumesWithTheSourceChecksum(t *testing.T) {
	if testing.Short() {
		t.Skip("runs a child process")
	}
	s := newStudy(t)
	data := enafake.Gzip(t, enafake.RandomFASTQ("SRR0000009", 120000, 100, 9))
	if len(data) < 3*8<<20/2 {
		t.Fatalf("the file has %d bytes: it must span more than one group", len(data))
	}
	s.ena.AddRun("PRJEB0009", "SRR0000009", "SINGLE", enafake.File{Base: "SRR0000009.fastq.gz", Data: data})

	child := exec.Command(os.Args[0], "-test.run=^TestFetchChildProcess$", "-test.v")
	child.Env = append(os.Environ(), "COLLIGO_FETCH_CHILD="+s.ena.Address(), "COLLIGO_FETCH_ROOT="+s.root)
	var output bytes.Buffer
	child.Stdout, child.Stderr = &output, &output
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(60 * time.Second)
	for {
		var verified int
		err := s.query(`SELECT count(*) FROM file_groups WHERE state = 'verified'`).Scan(&verified)
		if err == nil && verified >= 1 {
			break
		}
		if time.Now().After(deadline) {
			child.Process.Kill()
			t.Fatalf("no group was verified in time:\n%s", output.String())
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err := child.Process.Signal(syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	child.Wait()
	part := filepath.Join(s.root, "ena", "SRR0000009", "SRR0000009.fastq.gz.part")
	if info, err := os.Stat(part); err != nil || info.Size() == 0 {
		t.Fatalf("the killed fetch left no .part: %v", err)
	}
	if _, err := os.Stat(filepath.Join(s.root, "ena", "SRR0000009", "SRR0000009.fastq.gz")); err == nil {
		t.Fatalf("the child finished before it was killed:\n%s", output.String())
	}

	st, run := s.open()
	in := st.Interrupted()
	if in == nil || in.Cancelled || in.NotDone != 1 || in.Experiments[0] != (store.ExperimentRef{Source: "ena", ID: "SRR0000009"}) {
		t.Fatalf("the killed fetch was reported as %+v", in)
	}
	before := len(s.ena.Requests())
	res, err := Fetch(context.Background(), run, s.net, s.enaRequest("SRR0000009"), Options{Root: secret.NewName(s.root), Jobs: 1})
	if err != nil || !res.Complete {
		t.Fatalf("the resumed fetch: complete %v, %v, files %+v", res.Complete, err, res.Files)
	}
	if err := run.End(res.ExitCode(false)); err != nil {
		t.Fatal(err)
	}
	if len(s.ena.Requests()) != before+1 {
		t.Fatalf("the resume made %d requests", len(s.ena.Requests())-before)
	}
	if last := s.ena.Ranges()[before]; !strings.HasPrefix(last, "bytes=") || strings.HasPrefix(last, "bytes=0-") {
		t.Fatalf("the resume asked for %q: it must start after the groups the killed fetch verified", last)
	}
	written, err := os.ReadFile(filepath.Join(s.root, "ena", "SRR0000009", "SRR0000009.fastq.gz"))
	if err != nil || md5.Sum(written) != md5.Sum(data) {
		t.Fatalf("the final file differs from the source (%v)", err)
	}
	var events int
	if err := s.query(`SELECT count(DISTINCT run_id) FROM file_events`).Scan(&events); err != nil || events != 2 {
		t.Fatalf("events from %d runs, want the killed one and the resume (%v)", events, err)
	}
}
