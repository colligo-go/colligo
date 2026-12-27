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
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/colligo-go/colligo/internal/acquire"
	"github.com/colligo-go/colligo/internal/downloader"
	"github.com/colligo-go/colligo/internal/enafake"
	"github.com/colligo-go/colligo/internal/facts"
	"github.com/colligo-go/colligo/internal/store"
	"github.com/colligo-go/colligo/internal/verifier"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
	"github.com/colligo-go/colligo/source/ena"
	"github.com/colligo-go/colligo/source/encode"
	"github.com/colligo-go/colligo/source/gencode"
	"github.com/colligo-go/colligo/transport"

	_ "modernc.org/sqlite"
)

type study struct {
	t    *testing.T
	root string
	dir  secret.Name
	db   secret.Name
	ena  *enafake.Server
	net  *transport.Client
}

func newStudy(t *testing.T) *study {
	t.Helper()
	root := t.TempDir()
	s := &study{t: t, root: root, dir: secret.NewName(root), db: secret.NewName(filepath.Join(root, "study.db")), ena: enafake.New(t)}
	s.net = client(t, s.ena.HTTPClient())
	return s
}

func client(t *testing.T, hc *http.Client) *transport.Client {
	t.Helper()
	c, err := transport.New(slices.Concat(ena.New().Hosts(), encode.New().Hosts(), []string{"127.0.0.1"}),
		transport.WithHTTPClient(hc),
		transport.WithDefaultRate(1000),
		transport.WithRate("ebi.ac.uk", 1000),
		transport.WithRate("ncbi.nlm.nih.gov", 1000),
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
	res, err := Fetch(context.Background(), run, s.net, adapter, Options{Root: s.dir, Jobs: 2})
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

func (s *study) baseline(path string) (store.Baseline, sql.NullString) {
	s.t.Helper()
	var b store.Baseline
	var at sql.NullString
	var size, inode sql.NullInt64
	var mtime sql.NullString
	if err := s.query(`SELECT last_verified_at, verified_size, verified_mtime, verified_inode FROM files WHERE path = ?`, path).Scan(&at, &size, &mtime, &inode); err != nil {
		s.t.Fatal(err)
	}
	b.Size, b.MTime, b.Inode = size.Int64, mtime.String, inode.Int64
	return b, at
}

func TestAFileDoneByFetchHasItsReadAndBaselineRecorded(t *testing.T) {
	s := newStudy(t)
	s.pairedAndSingle()
	if _, err := s.run(s.enaRequest("PRJEB0001")); err != nil {
		t.Fatal(err)
	}
	var unverified int
	if err := s.query(`SELECT count(*) FROM files WHERE status = 'done' AND (last_verified_at IS NULL OR verified_size IS NULL OR verified_mtime IS NULL OR verified_inode IS NULL)`).Scan(&unverified); err != nil || unverified != 0 {
		t.Fatalf("%d done files without their read and baseline (%v)", unverified, err)
	}
	rel := "ena/PRJEB0001/SRR0000002.fastq.gz"
	name := secret.NewName(filepath.Join(s.root, rel))
	want, err := store.StatBaseline(name)
	if err != nil {
		t.Fatal(err)
	}
	got, first := s.baseline(rel)
	if got != want || want.Inode == 0 {
		t.Fatalf("baseline %+v, the stat of the file is %+v", got, want)
	}
	later := time.Now().Add(time.Hour).Truncate(time.Second)
	if err := os.Chtimes(filepath.Join(s.root, rel), later, later); err != nil {
		t.Fatal(err)
	}
	if res, err := s.run(s.enaRequest("PRJEB0001")); err != nil || !res.Complete {
		t.Fatalf("second fetch complete %v: %v", res.Complete, err)
	}
	again, second := s.baseline(rel)
	if again.MTime != later.UTC().Format("2006-01-02T15:04:05.000000000Z") || again.Size != want.Size || second.String < first.String || !second.Valid {
		t.Fatalf("after a read that passed: baseline %+v at %s, before %+v at %s", again, second.String, got, first.String)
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

func (s *study) openChecks(t *testing.T) []string {
	t.Helper()
	rows, err := s.reader(t).Query(`SELECT f.path, d.field, coalesce(d.declared, ''), coalesce(d.observed, ''), d.severity FROM discrepancies d JOIN files f ON f.id = d.file_id WHERE d.resolved = 0 ORDER BY f.path, d.field`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var path, field, declared, observed, severity string
		if err := rows.Scan(&path, &field, &declared, &observed, &severity); err != nil {
			t.Fatal(err)
		}
		out = append(out, strings.Join([]string{strings.TrimPrefix(path, "ena/PRJEB0001/"), field, declared, observed, severity}, " "))
	}
	return out
}

func TestTheRunThatFailsIsInTheStudyWithBothNumbersOnItsOwnFiles(t *testing.T) {
	s := newStudy(t)
	s.pairedAndSingle()
	s.ena.Declare("SRR0000001", "base_count", "5000")
	for range 2 {
		if res, err := s.run(s.enaRequest("PRJEB0001")); err != nil || res.Complete {
			t.Fatalf("complete %v (%v)", res.Complete, err)
		}
	}
	want := []string{"SRR0000001_1.fastq.gz count_mismatch 5000 4000 blocking", "SRR0000001_2.fastq.gz count_mismatch 5000 4000 blocking"}
	if got := s.openChecks(t); !slices.Equal(got, want) {
		t.Fatalf("open %q, want %q", got, want)
	}
	s.ena.Declare("SRR0000001", "base_count", "4000")
	if res, err := s.run(s.enaRequest("PRJEB0001")); err != nil || !res.Complete {
		t.Fatalf("complete %v (%v)", res.Complete, err)
	}
	if got := s.openChecks(t); len(got) != 0 {
		t.Fatalf("open %q after a fetch that passed", got)
	}
}

func (s *study) reupload(base string, data []byte) {
	s.t.Helper()
	s.ena = enafake.New(s.t)
	s.net = client(s.t, s.ena.HTTPClient())
	s.ena.AddRun("PRJEB0001", "SRR0000002", "SINGLE", enafake.File{Base: base, Data: data})
}

func (s *study) exec(q string, args ...any) {
	s.t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(s.root, "study.db"))
	if err != nil {
		s.t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(q, args...); err != nil {
		s.t.Fatal(err)
	}
}

func md5Of(b []byte) string {
	sum := md5.Sum(b)
	return hex.EncodeToString(sum[:])
}

func discrepancies(t *testing.T, s *study) []string {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(s.root, "study.db")+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.Query(`SELECT field, coalesce(declared, ''), coalesce(observed, ''), severity FROM discrepancies ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var field, declared, observed, severity string
		if err := rows.Scan(&field, &declared, &observed, &severity); err != nil {
			t.Fatal(err)
		}
		out = append(out, strings.Join([]string{field, declared, observed, severity}, " "))
	}
	return out
}

const single = "SRR0000002.fastq.gz"

func TestAFileRedeclaredBeforeItIsDoneIsJudgedAndRecordedByTheNewDeclaration(t *testing.T) {
	s := newStudy(t)
	old := enafake.Gzip(t, enafake.FASTQ("SRR0000002", 30, 70, 'G'))
	s.ena.AddRun("PRJEB0001", "SRR0000002", "SINGLE", enafake.File{Base: single, Data: old})
	s.ena.Fail("SRR0000002", single, http.StatusNotFound)
	if _, err := s.run(s.enaRequest("PRJEB0001")); err != nil {
		t.Fatal(err)
	}
	fresh := enafake.Gzip(t, enafake.FASTQ("SRR0000002", 31, 70, 'T'))
	s.reupload(single, fresh)
	res, err := s.run(s.enaRequest("PRJEB0001"))
	if err != nil || !res.Complete || res.ExitCode(false) != verifier.ExitOK {
		t.Fatalf("complete %v code %d (%v)", res.Complete, res.ExitCode(false), err)
	}
	var md5Expected string
	var size int64
	if err := s.query(`SELECT md5_expected, size_expected FROM files`).Scan(&md5Expected, &size); err != nil || md5Expected != md5Of(fresh) || size != int64(len(fresh)) {
		t.Fatalf("recorded md5 %s size %d (%v), want the new declaration %s, %d: the row must say what the bytes were judged against", md5Expected, size, err, md5Of(fresh), len(fresh))
	}
	want := []string{
		fmt.Sprintf("redeclared_size %d %d advisory", len(fresh), len(old)),
		fmt.Sprintf("redeclared_md5 %s %s advisory", md5Of(fresh), md5Of(old)),
	}
	if got := discrepancies(t, s); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("discrepancies %q, want %q", got, want)
	}
}

func TestADoneFileChangedOnDiskIsStillARecheckErrorWhenTheSourceSwappedItToo(t *testing.T) {
	s := newStudy(t)
	old := enafake.Gzip(t, enafake.FASTQ("SRR0000002", 30, 70, 'G'))
	s.ena.AddRun("PRJEB0001", "SRR0000002", "SINGLE", enafake.File{Base: single, Data: old})
	if _, err := s.run(s.enaRequest("PRJEB0001")); err != nil {
		t.Fatal(err)
	}
	damaged := bytes.Clone(old)
	damaged[len(damaged)-1] ^= 0xff
	if err := os.WriteFile(filepath.Join(s.root, "ena", "PRJEB0001", single), damaged, 0o644); err != nil {
		t.Fatal(err)
	}
	s.reupload(single, enafake.Gzip(t, enafake.FASTQ("SRR0000002", 31, 70, 'T')))
	res, err := s.run(s.enaRequest("PRJEB0001"))
	if err != nil {
		t.Fatal(err)
	}
	var recheck *downloader.RecheckError
	if len(res.Files) != 1 || !errors.As(res.Files[0].Err, &recheck) || res.ExitCode(false) != verifier.ExitFatal {
		t.Fatalf("files %+v code %d: bytes that no longer match what they were downloaded against are fatal", res.Files, res.ExitCode(false))
	}
	if !strings.Contains(recheck.Error(), md5Of(old)) {
		t.Fatalf("%q: the file is checked against the MD5 it was downloaded against", recheck.Error())
	}
}

func TestADoneFileWhoseSourceNowDeclaresWhatItHoldsIsNoSwap(t *testing.T) {
	s := newStudy(t)
	s.pairedAndSingle()
	if _, err := s.run(s.enaRequest("PRJEB0001")); err != nil {
		t.Fatal(err)
	}
	s.exec(`UPDATE files SET md5_expected = NULL, size_expected = NULL`)
	res, err := s.run(s.enaRequest("PRJEB0001"))
	if err != nil || !res.Complete || res.ExitCode(false) != verifier.ExitOK {
		t.Fatalf("complete %v code %d (%v): values the bytes have are no swap", res.Complete, res.ExitCode(false), err)
	}
	if got := discrepancies(t, s); len(got) != 0 {
		t.Fatalf("discrepancies %q", got)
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

func (s *study) gencode(number, header string) Request {
	s.t.Helper()
	gtf := "##description: evidence-based annotation of the human genome " + header + "\n##provider: GENCODE\nchr1\tHAVANA\tgene\t11869\t14409\t.\t+\t.\tgene_id \"ENSG00000290825.1\"; gene_type \"lncRNA\"; gene_name \"DDX11L2\";\n"
	srv := httptest.NewServer(release{files: map[string][]byte{
		"gencode.v" + number + ".annotation.gtf.gz": gz(s.t, gtf),
		"GRCh38.primary_assembly.genome.fa.gz":      gz(s.t, ">chr1 1\nACGTACGTNN\n>chr2 2\nGGGGCCCC\n"),
	}})
	s.t.Cleanup(srv.Close)
	base, err := secret.NewEndpoint(srv.URL)
	if err != nil {
		s.t.Fatal(err)
	}
	s.net = client(s.t, srv.Client())
	return Request{Source: gencode.New(gencode.WithTransport(s.net), gencode.WithBaseURL(base)), Accession: number, Classification: "public"}
}

func TestTheOfficialListThatWasJustReadConfirmsAReleaseThatNoTableHas(t *testing.T) {
	s := newStudy(t)
	req := s.gencode("45", "(GRCh38), version 45 (Ensembl 111)")
	res, err := s.run(req)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Assets) != 2 || !res.Complete || res.ExitCode(false) != verifier.ExitOK {
		t.Fatalf("assets %+v complete %v code %d", res.Assets, res.Complete, res.ExitCode(false))
	}
	for _, a := range res.Assets {
		if a.Confidence != "confirmed" || a.Assembly != "GRCh38" || a.Release != "GENCODE 45" {
			t.Errorf("asset %+v", a)
		}
	}
	if got := s.openRows(); len(got) != 0 {
		t.Errorf("open findings %v", got)
	}
}

func TestAFileOfAnotherChecksumThanItsReleaseWasPublishedWithIsBlocking(t *testing.T) {
	s := newStudy(t)
	req := s.gencode("44", "(GRCh38), version 44 (Ensembl 110)")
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
	columns := map[string][3]string{}
	for _, kind := range []string{"gtf", "fasta"} {
		var c [3]string
		if err := s.query(`SELECT coalesce(chromosome_naming, ''), coalesce(seqcol_digest, ''), coalesce(coord_digest, '') FROM reference_assets WHERE asset_kind = ?`, kind).Scan(&c[0], &c[1], &c[2]); err != nil {
			t.Fatal(err)
		}
		columns[kind] = c
	}
	if fasta, gtf := columns["fasta"], columns["gtf"]; fasta[0] != "ucsc" || len(fasta[1]) != 32 || len(fasta[2]) != 32 || gtf != [3]string{"ucsc", "", ""} {
		t.Fatalf("what the content says: %v", columns)
	}
	var role string
	if err := s.query(`SELECT role FROM samples`).Scan(&role); err != nil || role != "reference" {
		t.Fatalf("role %q (%v)", role, err)
	}
	if _, err := s.run(req); err != nil {
		t.Fatal(err)
	}
	if err := s.query(`SELECT count(*) FROM discrepancies WHERE field = 'release_unconfirmed' AND resolved = 0`).Scan(&blocking); err != nil || blocking != 2 {
		t.Fatalf("%d open findings after a second fetch of 2 files (%v)", blocking, err)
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

func TestOnlyAnotherChecksumForTheSameFileOfTheSameReleaseDoubtsIt(t *testing.T) {
	const annotation, sum = "gencode.v44.annotation.gtf.gz", "ee330cfe6d0654ba9b9cf434d5c1bfb1"
	other := strings.Repeat("0", 32)
	for name, c := range map[string]struct {
		md5, asset, release string
		want                bool
	}{
		"the file as it was published":        {sum, annotation, "GENCODE 44", false},
		"the same file with another checksum": {other, annotation, "GENCODE 44", true},
		"the genome with that of the GTF":     {sum, "GRCh38.primary_assembly.genome.fa.gz", "GENCODE 44", true},
		"a release that the table has not":    {other, "gencode.v45.annotation.gtf.gz", "GENCODE 45", false},
		"a file that the table has not":       {other, "gencode.v44.other.gtf.gz", "GENCODE 44", false},
		"the genome of a mouse release":       {other, "GRCm39.primary_assembly.genome.fa.gz", "GENCODE M33", true},
		"the human genome in a mouse release": {other, "GRCh38.primary_assembly.genome.fa.gz", "GENCODE M33", false},
		"the same number of another source":   {other, annotation, "Ensembl 44", false},
	} {
		if got := republished(c.md5, c.asset, c.release); got != c.want {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}

func TestAReleaseThatAnOlderColligoDoubtedIsConfirmedByTheNextFetch(t *testing.T) {
	s := newStudy(t)
	req := s.gencode("45", "(GRCh38), version 45 (Ensembl 111)")
	if _, err := s.run(req); err != nil {
		t.Fatal(err)
	}
	s.exec(`UPDATE reference_assets SET release_confidence = 'inferred'`)
	s.exec(`INSERT INTO discrepancies (experiment_id, file_id, run_id, field, declared, observed, severity, created_at)
		SELECT 'GENCODE 45', id, (SELECT max(id) FROM tool_runs), 'release_unconfirmed', 'GENCODE 45', md5_expected, 'blocking', 1 FROM files`)
	if got := s.openRows(); len(got) != 2 {
		t.Fatalf("open findings before the fetch: %v", got)
	}
	if res, err := s.run(req); err != nil || res.ExitCode(false) != verifier.ExitOK {
		t.Fatalf("code %d (%v)", res.ExitCode(false), err)
	}
	var confirmed int
	if err := s.query(`SELECT count(*) FROM reference_assets WHERE release_confidence = 'confirmed'`).Scan(&confirmed); err != nil || confirmed != 2 || len(s.openRows()) != 0 {
		t.Fatalf("%d assets confirmed, open %v (%v)", confirmed, s.openRows(), err)
	}
}

func TestAReferenceWhoseHeaderNamesAnotherReleaseIsFatalAndNeverConfirmed(t *testing.T) {
	s := newStudy(t)
	res, err := s.run(s.gencode("45", "(GRCh38), version 46 (Ensembl 112)"))
	if err != nil {
		t.Fatal(err)
	}
	if res.Complete || res.ExitCode(true) != verifier.ExitFatal {
		t.Fatalf("complete %v code %d", res.Complete, res.ExitCode(true))
	}
	want := map[string]string{"gtf": "inferred", "fasta": "confirmed"}
	for _, a := range res.Assets {
		if a.Confidence != want[a.Kind] {
			t.Errorf("asset %+v, want %s", a, want[a.Kind])
		}
	}
	if got := s.openRows(); len(got) != 1 || !strings.HasPrefix(got[0], "reference_mismatch") {
		t.Errorf("open findings %v", got)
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

type stoppingRedirect struct {
	to   *url.URL
	left *atomic.Int64
}

func stopsWithOneGroupHeld(to *url.URL, connections int) stoppingRedirect {
	r := stoppingRedirect{to: to, left: new(atomic.Int64)}
	r.left.Store(int64(connections)*facts.GroupSize + facts.GroupSize/2)
	return r
}

func (r stoppingRedirect) RoundTrip(req *http.Request) (*http.Response, error) {
	out := req.Clone(req.Context())
	out.URL.Scheme, out.URL.Host = r.to.Scheme, r.to.Host
	out.Header.Set("X-Original-Host", req.URL.Host)
	resp, err := http.DefaultTransport.RoundTrip(out)
	if err != nil {
		return nil, err
	}
	if !strings.HasPrefix(req.URL.Path, "/ena/") {
		resp.Body = stoppingBody{resp.Body, r.left}
	}
	return resp, nil
}

type stoppingBody struct {
	io.ReadCloser
	left *atomic.Int64
}

func (b stoppingBody) Read(p []byte) (int, error) {
	if b.left.Load() <= 0 {
		time.Sleep(time.Minute)
		return 0, errors.New("the test did not kill this process")
	}
	n, err := b.ReadCloser.Read(p[:min(len(p), 32<<10)])
	b.left.Add(-int64(n))
	return n, err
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
	connections, err := strconv.Atoi(os.Getenv("COLLIGO_FETCH_CONNECTIONS"))
	if err != nil {
		t.Fatal(err)
	}
	net := client(t, &http.Client{Transport: stopsWithOneGroupHeld(to, connections)})
	_, err = Fetch(context.Background(), run, net, Request{Source: ena.New(ena.WithTransport(net)), Accession: "SRR0000009", Classification: "public"}, Options{Root: secret.NewName(root), Jobs: 1, Downloader: []downloader.Option{downloader.WithConnections(connections)}})
	t.Fatalf("the child was not killed: %v", err)
}

func TestAKilledFetchResumesWithTheSourceChecksum(t *testing.T) {
	if asked := killAndResume(t, 3, 1); len(asked) != 1 {
		t.Fatalf("the resume made %d requests", len(asked))
	}
}

func TestAKilledFetchOverSeveralConnectionsResumesWithTheSourceChecksum(t *testing.T) {
	if asked := killAndResume(t, 7, 3); len(asked) < 2 {
		t.Fatalf("the resume asked for %v, over one connection", asked)
	}
}

func killAndResume(t *testing.T, groups, connections int) (asked []string) {
	t.Helper()
	if testing.Short() {
		t.Skip("runs a child process")
	}
	s := newStudy(t)
	data := enafake.Large(t, "SRR0000009", groups)
	s.ena.AddRun("PRJEB0009", "SRR0000009", "SINGLE", enafake.File{Base: "SRR0000009.fastq.gz", Data: data})

	child := exec.Command(os.Args[0], "-test.run=^TestFetchChildProcess$", "-test.v")
	child.Env = append(os.Environ(), "COLLIGO_FETCH_CHILD="+s.ena.Address(), "COLLIGO_FETCH_ROOT="+s.root, "COLLIGO_FETCH_CONNECTIONS="+strconv.Itoa(connections))
	var output bytes.Buffer
	child.Stdout, child.Stderr = &output, &output
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(60 * time.Second)
	for {
		var verified int
		err := s.query(`SELECT count(*) FROM file_groups WHERE state = 'verified'`).Scan(&verified)
		if err == nil && verified > 0 {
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
	res, err := Fetch(context.Background(), run, s.net, s.enaRequest("SRR0000009"), Options{Root: secret.NewName(s.root), Jobs: 1, Downloader: []downloader.Option{downloader.WithConnections(connections)}})
	if err != nil || !res.Complete {
		t.Fatalf("the resumed fetch: complete %v, %v, files %+v", res.Complete, err, res.Files)
	}
	if err := run.End(res.ExitCode(false)); err != nil {
		t.Fatal(err)
	}
	asked = s.ena.Ranges()[before:]
	for _, r := range asked {
		if !strings.HasPrefix(r, "bytes=") || strings.HasPrefix(r, "bytes=0-") {
			t.Fatalf("the resume asked for %q: it must start after the groups the killed fetch verified", r)
		}
	}
	written, err := os.ReadFile(filepath.Join(s.root, "ena", "SRR0000009", "SRR0000009.fastq.gz"))
	if err != nil || md5.Sum(written) != md5.Sum(data) {
		t.Fatalf("the final file differs from the source (%v)", err)
	}
	var events int
	if err := s.query(`SELECT count(DISTINCT run_id) FROM file_events`).Scan(&events); err != nil || events != 2 {
		t.Fatalf("events from %d runs, want the killed one and the resume (%v)", events, err)
	}
	return asked
}

func (s *study) markStale(rel string) {
	s.t.Helper()
	st, err := store.Open(context.Background(), s.db, store.WithStudy("test", "public"))
	if err != nil {
		s.t.Fatal(err)
	}
	defer st.Close()
	run, err := st.BeginRun(context.Background(), store.RunMeta{Step: "verify", ArgvShape: "verify"})
	if err != nil {
		s.t.Fatal(err)
	}
	var id string
	if err := s.query(`SELECT id FROM files WHERE path = ?`, rel).Scan(&id); err != nil {
		s.t.Fatal(err)
	}
	if err := run.MarkStale(context.Background(), store.FileID(id), []int{0}, store.Finding{Field: "groups_diverged", Observed: "group 0 of 1 no longer matches"}); err != nil {
		s.t.Fatal(err)
	}
	if err := run.End(verifier.ExitFatal); err != nil {
		s.t.Fatal(err)
	}
}

func TestAFetchOverAStaleFileWritesAndDeletesNothingUntilTheFileIsRemoved(t *testing.T) {
	s := newStudy(t)
	s.pairedAndSingle()
	if res, err := s.run(s.enaRequest("PRJEB0001")); err != nil || !res.Complete {
		t.Fatalf("first fetch complete %v (%v)", res.Complete, err)
	}
	rel := "ena/PRJEB0001/" + single
	path := filepath.Join(s.root, filepath.FromSlash(rel))
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	data[20] ^= 0xff
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	s.markStale(rel)
	requests := len(s.ena.Requests())
	res, err := s.run(s.enaRequest("PRJEB0001"))
	if err != nil {
		t.Fatal(err)
	}
	var stale *downloader.StaleError
	var got *acquire.File
	for i := range res.Files {
		if res.Files[i].Name.String() == path {
			got = &res.Files[i]
		}
	}
	if got == nil || !errors.As(got.Err, &stale) || got.Status != model.StatusStale || res.Complete || res.ExitCode(true) != verifier.ExitFatal {
		t.Fatalf("file %+v complete %v exit %d", got, res.Complete, res.ExitCode(true))
	}
	if msg := stale.Error(); !strings.Contains(msg, "stays where it is") || !strings.Contains(msg, "remove it and run fetch") {
		t.Fatalf("message %q", msg)
	}
	if after := s.ena.Requests(); len(after) != requests {
		t.Fatalf("the stale file was requested: %v", after[requests:])
	}
	if disk, err := os.ReadFile(path); err != nil || md5Of(disk) != md5Of(data) {
		t.Fatalf("the stale file changed on disk (%v)", err)
	}
	if _, err := os.Stat(path + ".part"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a .part was written next to the stale file (%v)", err)
	}
	var status string
	if err := s.query(`SELECT status FROM files WHERE path = ?`, rel).Scan(&status); err != nil || status != "stale" {
		t.Fatalf("status %s (%v)", status, err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if res, err := s.run(s.enaRequest("PRJEB0001")); err != nil || !res.Complete {
		t.Fatalf("fetch after the stale file was removed: complete %v (%v) %+v", res.Complete, err, res.Files)
	}
	var reason, diverged string
	if err := s.query(`SELECT status,
		(SELECT reason FROM file_events WHERE file_id = files.id AND from_status IS NULL ORDER BY id DESC LIMIT 1),
		(SELECT group_concat(state) FROM file_groups WHERE file_id = files.id)
		FROM files WHERE path = ?`, rel).Scan(&status, &reason, &diverged); err != nil {
		t.Fatal(err)
	}
	if status != "done" || !strings.Contains(reason, "the file was stale and its bytes are gone") || diverged != "verified" {
		t.Fatalf("status %s, new journal %q, groups %s", status, reason, diverged)
	}
	if disk, err := os.ReadFile(path); err != nil || md5Of(disk) == md5Of(data) {
		t.Fatalf("the file was not downloaded again (%v)", err)
	}
}

func TestASourceThatChangesItsSetOfFilesIsBlockingWithTheDiff(t *testing.T) {
	s := newStudy(t)
	s.pairedAndSingle()
	res, err := s.run(s.enaRequest("PRJEB0001"))
	if err != nil || !res.Complete || res.SetChanged != nil {
		t.Fatalf("first fetch complete %v set %+v (%v)", res.Complete, res.SetChanged, err)
	}
	var first string
	if err := s.query(`SELECT expected_set_hash FROM experiments`).Scan(&first); err != nil || len(first) != 64 {
		t.Fatalf("set hash %q (%v)", first, err)
	}
	if res, err := s.run(s.enaRequest("PRJEB0001")); err != nil || !res.Complete || res.SetChanged != nil {
		t.Fatalf("the same set: complete %v set %+v (%v)", res.Complete, res.SetChanged, err)
	}
	s.ena.RemoveRun("PRJEB0001", "SRR0000002")
	s.ena.AddRun("PRJEB0001", "SRR0000004", "SINGLE",
		enafake.File{Base: "SRR0000004.fastq.gz", Data: enafake.Gzip(t, enafake.FASTQ("SRR0000004", 20, 60, 'T'))})
	res, err = s.run(s.enaRequest("PRJEB0001"))
	if err != nil {
		t.Fatal(err)
	}
	c := res.SetChanged
	if c == nil || len(c.Added) != 1 || c.Added[0].String() != "SRR0000004/SRR0000004.fastq.gz" || len(c.Removed) != 1 || c.Removed[0].String() != "ena/PRJEB0001/"+single {
		t.Fatalf("set change %+v", c)
	}
	if res.Complete || res.ExitCode(false) != verifier.ExitIncomplete || c.Severity() != model.Blocking || !strings.Contains(c.Error(), "source set changed") {
		t.Fatalf("complete %v exit %d: %v", res.Complete, res.ExitCode(false), c)
	}
	var second string
	var count int
	if err := s.query(`SELECT expected_set_hash, expected_file_count FROM experiments`).Scan(&second, &count); err != nil || second == first || count != 3 {
		t.Fatalf("set hash %s count %d (%v)", second, count, err)
	}
	added := "source_set_added SRR0000004/SRR0000004.fastq.gz blocking"
	gone := []string{"source_set_removed  ena/PRJEB0001/" + single + " blocking", "source_accession_unlisted SRR0000002 SRR0000002: the source no longer lists it: no archive says that it withdrew it blocking"}
	if got := s.openRows(); !slices.Equal(got, append([]string{added}, gone...)) {
		t.Fatalf("open %q", got)
	}
	if res, err := s.run(s.enaRequest("PRJEB0001")); err != nil || res.SetChanged != nil || res.Complete || len(res.Unlisted) != 1 {
		t.Fatalf("the next fetch: set %+v complete %v unlisted %+v (%v): the set is the one recorded, and the study still holds a run the source does not list", res.SetChanged, res.Complete, res.Unlisted, err)
	}
	if got := s.openRows(); !slices.Equal(got, gone) {
		t.Fatalf("open %q once the study holds the run that was added", got)
	}
}

func TestAFileDeclaredAgainAfterItWasDroppedIsAChangeOfTheSet(t *testing.T) {
	s := newStudy(t)
	s.pairedAndSingle()
	if _, err := s.run(s.enaRequest("PRJEB0001")); err != nil {
		t.Fatal(err)
	}
	s.ena.RemoveRun("PRJEB0001", "SRR0000002")
	if res, _ := s.run(s.enaRequest("PRJEB0001")); res.SetChanged == nil {
		t.Fatal("a dropped run was not a change of the set")
	}
	s.ena.AddRun("PRJEB0001", "SRR0000002", "SINGLE",
		enafake.File{Base: single, Data: enafake.Gzip(t, enafake.FASTQ("SRR0000002", 30, 70, 'G'))})
	res, err := s.run(s.enaRequest("PRJEB0001"))
	if err != nil || res.Complete || res.SetChanged == nil || len(res.SetChanged.Added)+len(res.SetChanged.Removed) != 0 || !strings.Contains(res.SetChanged.Error(), "declared again") {
		t.Fatalf("set %+v (%v)", res.SetChanged, err)
	}
	if got := s.openRows(); len(got) != 1 || !strings.HasPrefix(got[0], "source_set_changed ") {
		t.Fatalf("open %q", got)
	}
	if res, err := s.run(s.enaRequest("PRJEB0001")); err != nil || !res.Complete || len(s.openRows()) != 0 {
		t.Fatalf("the next fetch: complete %v open %q (%v)", res.Complete, s.openRows(), err)
	}
}
