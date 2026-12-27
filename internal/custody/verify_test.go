package custody

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/colligo-go/colligo/internal/enafake"
	"github.com/colligo-go/colligo/internal/facts"
	"github.com/colligo-go/colligo/internal/fetch"
	"github.com/colligo-go/colligo/internal/store"
	"github.com/colligo-go/colligo/internal/verifier"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
	"github.com/colligo-go/colligo/source/ena"
	"github.com/colligo-go/colligo/transport"

	_ "modernc.org/sqlite"
)

const big = "ena/PRJEB0001/SRR0000003.fastq.gz"

type study struct {
	t    *testing.T
	root string
	db   secret.Name
}

var (
	fixtureOnce sync.Once
	fixtureDir  string
	fixtureErr  error
)

func TestMain(m *testing.M) {
	code := m.Run()
	if fixtureDir != "" {
		os.RemoveAll(fixtureDir)
	}
	os.Exit(code)
}

func buildFixture(t *testing.T) (string, error) {
	dir, err := os.MkdirTemp("", "custody-fixture-")
	if err != nil {
		return "", err
	}
	src := enafake.New(t)
	src.AddRun("PRJEB0001", "SRR0000001", "PAIRED",
		enafake.File{Base: "SRR0000001_1.fastq.gz", Data: enafake.Gzip(t, enafake.FASTQ("SRR0000001", 40, 50, 'A'))},
		enafake.File{Base: "SRR0000001_2.fastq.gz", Data: enafake.Gzip(t, enafake.FASTQ("SRR0000001", 40, 50, 'C'))})
	src.AddRun("PRJEB0001", "SRR0000003", "SINGLE",
		enafake.File{Base: "SRR0000003.fastq.gz", Data: enafake.Large(t, "SRR0000003", 3)})
	net, err := transport.New(ena.New().Hosts(),
		transport.WithHTTPClient(src.HTTPClient()),
		transport.WithDefaultRate(1000),
		transport.WithRate("ebi.ac.uk", 1000),
		transport.WithRate("ncbi.nlm.nih.gov", 1000),
		transport.WithMaxAttempts(1),
		transport.WithJitter(func(time.Duration) time.Duration { return 0 }),
	)
	if err != nil {
		return dir, err
	}
	ctx := context.Background()
	st, err := store.Open(ctx, secret.NewName(filepath.Join(dir, "study.db")), store.WithStudy("test", "public"))
	if err != nil {
		return dir, err
	}
	defer st.Close()
	run, err := st.BeginRun(ctx, store.RunMeta{Step: "fetch", ArgvShape: "fetch"})
	if err != nil {
		return dir, err
	}
	res, err := fetch.Fetch(ctx, run, net, fetch.Request{Source: ena.New(ena.WithTransport(net)), Accession: "PRJEB0001", Classification: "public"}, fetch.Options{Root: secret.NewName(dir), Jobs: 2})
	if err == nil && !res.Complete {
		err = fmt.Errorf("the fixture fetch is not complete: %+v", res.Files)
	}
	return dir, errors.Join(err, run.End(0))
}

func fetched(t *testing.T) *study {
	t.Helper()
	fixtureOnce.Do(func() { fixtureDir, fixtureErr = buildFixture(t) })
	if fixtureErr != nil {
		t.Fatal(fixtureErr)
	}
	s := &study{t: t, root: t.TempDir()}
	s.db = secret.NewName(filepath.Join(s.root, "study.db"))
	err := filepath.WalkDir(fixtureDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(fixtureDir, path)
		if err != nil {
			return err
		}
		target := filepath.Join(s.root, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"ena/PRJEB0001/SRR0000001_1.fastq.gz", "ena/PRJEB0001/SRR0000001_2.fastq.gz", big} {
		b, err := store.StatBaseline(secret.NewName(s.path(rel)))
		if err != nil {
			t.Fatal(err)
		}
		s.exec(`UPDATE files SET verified_size = ?, verified_mtime = ?, verified_inode = ? WHERE path = ?`, b.Size, b.MTime, b.Inode, rel)
	}
	var groups int
	if err := s.query(`SELECT count(*) FROM file_groups g JOIN files f ON f.id = g.file_id WHERE f.path = ?`, big).Scan(&groups); err != nil || groups != 3 {
		t.Fatalf("the large file has %d groups (%v), want 3", groups, err)
	}
	return s
}

func (s *study) open(step string) (*store.Store, *store.Run) {
	s.t.Helper()
	st, err := store.Open(context.Background(), s.db, store.WithStudy("test", "public"))
	if err != nil {
		s.t.Fatal(err)
	}
	s.t.Cleanup(func() { st.Close() })
	run, err := st.BeginRun(context.Background(), store.RunMeta{Step: step, ArgvShape: step})
	if err != nil {
		s.t.Fatal(err)
	}
	return st, run
}

func (s *study) verify(opts Options) Result {
	s.t.Helper()
	st, run := s.open("verify")
	res, err := Verify(context.Background(), st, run, opts)
	if err != nil {
		s.t.Fatal(err)
	}
	if err := run.End(res.ExitCode(false)); err != nil {
		s.t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		s.t.Fatal(err)
	}
	return res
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

func (s *study) lastVerified() map[string]string {
	s.t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(s.root, "study.db")+"?mode=ro")
	if err != nil {
		s.t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.Query(`SELECT path, coalesce(last_verified_at, '') FROM files`)
	if err != nil {
		s.t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var path, at string
		if err := rows.Scan(&path, &at); err != nil {
			s.t.Fatal(err)
		}
		out[path] = at
	}
	return out
}

func (s *study) path(rel string) string { return filepath.Join(s.root, filepath.FromSlash(rel)) }

func (s *study) flipKeepingStat(rel string, offset int64) {
	s.t.Helper()
	path := s.path(rel)
	info, err := os.Stat(path)
	if err != nil {
		s.t.Fatal(err)
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		s.t.Fatal(err)
	}
	b := make([]byte, 1)
	if _, err := f.ReadAt(b, offset); err != nil {
		s.t.Fatal(err)
	}
	b[0] ^= 0xff
	if _, err := f.WriteAt(b, offset); err != nil {
		s.t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		s.t.Fatal(err)
	}
	if err := os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
		s.t.Fatal(err)
	}
}

func (s *study) touch(rel string) {
	s.t.Helper()
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(s.path(rel), later, later); err != nil {
		s.t.Fatal(err)
	}
}

func byPath(r Result) map[string]FileResult {
	out := map[string]FileResult{}
	for _, f := range r.Files {
		out[f.Path.String()] = f
	}
	return out
}

func TestTheGateReadsNothingAfterAFetchAndClaimsNothing(t *testing.T) {
	s := fetched(t)
	before := s.lastVerified()
	res := s.verify(Options{})
	if c := res.Counts(); c[Unchanged] != 3 || c[Verified] != 0 || len(res.Files) != 3 {
		t.Fatalf("counts %v", c)
	}
	for _, f := range res.Files {
		if f.BytesRead != 0 {
			t.Fatalf("%s was read (%d bytes) although its stat equals its baseline", f.Path, f.BytesRead)
		}
	}
	if after := s.lastVerified(); !mapsEqual(before, after) {
		t.Fatalf("the gate moved last_verified_at: %v → %v", before, after)
	}
	if code := res.ExitCode(false); code != verifier.ExitOK {
		t.Fatalf("exit %d", code)
	}
}

func mapsEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

func TestTheGroupsAreAskedForOnlyWhenAFileIsRead(t *testing.T) {
	s := fetched(t)
	s.exec(`UPDATE file_groups SET idx = idx + 7 WHERE file_id = (SELECT id FROM files WHERE path = ?)`, big)
	if c := s.verify(Options{Workers: 2}).Counts(); c[Unchanged] != 3 {
		t.Fatalf("counts %v: the stat gate let no file through", c)
	}
	st, run := s.open("verify")
	defer run.End(0)
	if _, err := Verify(context.Background(), st, run, Options{Mode: Deep, Workers: 2}); err == nil || !strings.Contains(err.Error(), "does not follow the groups before it") {
		t.Fatalf("a read against groups that are not contiguous: %v", err)
	}
}

func TestDeepReadsEveryFileAndTakesFactsAgainOnlyForANewerExtractor(t *testing.T) {
	s := fetched(t)
	var root string
	if err := s.query(`SELECT blake3_root FROM files WHERE path = ?`, big).Scan(&root); err != nil {
		t.Fatal(err)
	}
	s.exec(`UPDATE facts SET extractor_version = 'fastq-0' WHERE root = ? AND kind = 'structure' AND extractor_version = 'fastq-6'`, root)
	var factsBefore int
	if err := s.query(`SELECT count(*) FROM facts`).Scan(&factsBefore); err != nil {
		t.Fatal(err)
	}
	before := s.lastVerified()
	time.Sleep(5 * time.Millisecond)
	res := s.verify(Options{Mode: Deep, Workers: 3})
	if c := res.Counts(); c[Verified] != 3 {
		t.Fatalf("counts %v: %+v", c, res.Files)
	}
	info, err := os.Stat(s.path(big))
	if err != nil {
		t.Fatal(err)
	}
	if got := byPath(res)[big].BytesRead; got != info.Size() {
		t.Fatalf("read %d bytes of %d", got, info.Size())
	}
	for _, f := range res.Files {
		if f.Extracted != (f.Path.String() == big) {
			t.Errorf("%s: extracted %v; only the file whose facts are of an older extractor is extracted again", f.Path, f.Extracted)
		}
	}
	after := s.lastVerified()
	for path, at := range before {
		if after[path] <= at {
			t.Errorf("%s: last_verified_at %s after a read that passed, %s before", path, after[path], at)
		}
	}
	var factsAfter, current int
	if err := s.query(`SELECT count(*), (SELECT count(*) FROM facts WHERE root = ? AND kind = 'structure' AND extractor_version = 'fastq-6') FROM facts`, root).Scan(&factsAfter, &current); err != nil {
		t.Fatal(err)
	}
	if current != 1 || factsAfter != factsBefore+1 {
		t.Fatalf("%d facts after %d, the current structure fact %d times: only the file of the older extractor has its facts taken again", factsAfter, factsBefore, current)
	}
	if code := res.ExitCode(false); code != verifier.ExitOK {
		t.Fatalf("exit %d", code)
	}
}

func TestAByteChangedUnderTheSameStatPassesTheGateAndDeepNamesItsGroup(t *testing.T) {
	s := fetched(t)
	s.flipKeepingStat(big, facts.GroupSize+12345)
	before := s.lastVerified()
	if res := s.verify(Options{}); res.Counts()[Unchanged] != 3 {
		t.Fatalf("the gate saw a change that kept the stat: %v", res.Counts())
	}
	res := s.verify(Options{Mode: Deep})
	f := byPath(res)[big]
	if f.Outcome != Stale || f.Severity != model.Fatal || len(f.Diverging) != 1 || f.Diverging[0] != 1 {
		t.Fatalf("result %+v", f)
	}
	if !strings.Contains(f.Reason, "group 1 of 3") {
		t.Fatalf("reason %q names no group", f.Reason)
	}
	if code := res.ExitCode(true); code != verifier.ExitFatal {
		t.Fatalf("exit %d even with --permissive: a divergence is fatal", code)
	}
	var status, event, observed, severity string
	var diverged int
	if err := s.query(`SELECT f.status,
		(SELECT from_status || '→' || to_status FROM file_events WHERE file_id = f.id ORDER BY id DESC LIMIT 1),
		(SELECT count(*) FROM file_groups WHERE file_id = f.id AND state = 'diverged' AND idx = 1 AND cv IS NOT NULL),
		(SELECT observed || '|' || severity FROM discrepancies WHERE file_id = f.id AND field = 'groups_diverged')
		FROM files f WHERE path = ?`, big).Scan(&status, &event, &diverged, &observed); err != nil {
		t.Fatal(err)
	}
	observed, severity, _ = strings.Cut(observed, "|")
	if status != "stale" || event != "done→stale" || diverged != 1 || severity != "fatal" || !strings.Contains(observed, "group 1 of 3") {
		t.Fatalf("status %s, last event %s, %d groups diverged, discrepancy %q %s", status, event, diverged, observed, severity)
	}
	if after := s.lastVerified(); after[big] != before[big] {
		t.Fatalf("last_verified_at moved on a read that failed: %s → %s", before[big], after[big])
	}
}

func TestADamagedFileFailsEveryVerifyUntilItIsRepaired(t *testing.T) {
	s := fetched(t)
	s.flipKeepingStat(big, facts.GroupSize+12345)
	if f := byPath(s.verify(Options{Mode: Deep}))[big]; f.Outcome != Stale || f.BytesRead == 0 {
		t.Fatalf("result %+v", f)
	}
	for _, mode := range []Mode{Gated, Deep, TrustMtime, Scrub} {
		res := s.verify(Options{Mode: mode})
		f := byPath(res)[big]
		if f.Outcome != Stale || f.Severity != model.Fatal || f.BytesRead != 0 || res.NotDone != 0 || res.ExitCode(true) != verifier.ExitFatal {
			t.Errorf("%s: exit %d, %d files not done, %+v", mode, res.ExitCode(true), res.NotDone, f)
		}
		for _, want := range []string{"not read again", "group 1 of 3", "removing it lets fetch download it again"} {
			if !strings.Contains(f.Reason, want) {
				t.Errorf("%s: no %q in %q", mode, want, f.Reason)
			}
		}
	}
	s.exec(`DELETE FROM discrepancies`)
	if f := byPath(s.verify(Options{}))[big]; f.Severity != model.Fatal || !strings.Contains(f.Reason, "it no longer matches what was verified; removing it") {
		t.Errorf("the status alone tells that the file is damaged: %+v", f)
	}
}

func TestAPairThatAdoptFoundWrongIsLeftToStatus(t *testing.T) {
	s := fetched(t)
	st, run := s.open("adopt")
	records, err := st.Files(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if err := run.SavePairs(context.Background(), map[store.FileID][]model.Assertion{
		records[0].ID: {{ID: "pair_count", Severity: model.Blocking}},
		records[1].ID: {{ID: "pair_same_mate", Severity: model.Advisory}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(run.End(verifier.ExitIncomplete), st.Close()); err != nil {
		t.Fatal(err)
	}
	if res := s.verify(Options{}); res.Counts()[Unchanged] != 3 || res.ExitCode(false) != verifier.ExitOK {
		t.Fatalf("exit %d, %v", res.ExitCode(false), res.Counts())
	}
	if n := s.status(StatusOptions{}).Counts()[CustodyInvalid]; n != 1 {
		t.Fatalf("%d files invalid in status, want 1", n)
	}
}

func TestTheGatedModeReadsAFileWhoseStatChanged(t *testing.T) {
	s := fetched(t)
	s.touch("ena/PRJEB0001/SRR0000001_1.fastq.gz")
	s.flipKeepingStat("ena/PRJEB0001/SRR0000001_2.fastq.gz", 30)
	s.touch("ena/PRJEB0001/SRR0000001_2.fastq.gz")
	res := s.verify(Options{})
	got := byPath(res)
	if got["ena/PRJEB0001/SRR0000001_1.fastq.gz"].Outcome != Verified || got["ena/PRJEB0001/SRR0000001_2.fastq.gz"].Outcome != Stale || got[big].Outcome != Unchanged {
		t.Fatalf("results %+v", got)
	}
	baseline, err := store.StatBaseline(secret.NewName(s.path("ena/PRJEB0001/SRR0000001_1.fastq.gz")))
	if err != nil {
		t.Fatal(err)
	}
	var mtime string
	if err := s.query(`SELECT verified_mtime FROM files WHERE path = ?`, "ena/PRJEB0001/SRR0000001_1.fastq.gz").Scan(&mtime); err != nil || mtime != baseline.MTime {
		t.Fatalf("baseline mtime %s after the read, the file's is %s (%v)", mtime, baseline.MTime, err)
	}
}

func TestTrustMtimeComparesTheStatAndNeverVerifies(t *testing.T) {
	s := fetched(t)
	res := s.verify(Options{Mode: TrustMtime})
	if res.Counts()[Unchanged] != 3 || res.ExitCode(false) != verifier.ExitQuick {
		t.Fatalf("counts %v exit %d: nothing read is never exit 0", res.Counts(), res.ExitCode(false))
	}
	s.flipKeepingStat(big, 100)
	s.touch(big)
	before := s.lastVerified()
	res = s.verify(Options{Mode: TrustMtime})
	f := byPath(res)[big]
	if f.Outcome != Changed || f.Severity != model.Blocking || f.BytesRead != 0 || !strings.Contains(f.Reason, "modification time") {
		t.Fatalf("result %+v", f)
	}
	if res.ExitCode(false) != verifier.ExitIncomplete || res.ExitCode(true) != verifier.ExitQuick {
		t.Fatalf("exit %d, permissive %d", res.ExitCode(false), res.ExitCode(true))
	}
	var status string
	if err := s.query(`SELECT status FROM files WHERE path = ?`, big).Scan(&status); err != nil || status != "done" {
		t.Fatalf("status %s (%v): a stat is not a read, so it never makes a file stale", status, err)
	}
	if after := s.lastVerified(); !mapsEqual(before, after) {
		t.Fatalf("trust-mtime moved last_verified_at: %v → %v", before, after)
	}
}

func TestAFileThatIsGoneIsFatalAndStaysDone(t *testing.T) {
	s := fetched(t)
	if err := os.Remove(s.path(big)); err != nil {
		t.Fatal(err)
	}
	res := s.verify(Options{})
	f := byPath(res)[big]
	if f.Outcome != Unreadable || f.Severity != model.Fatal || !strings.Contains(f.Reason, "gone") || res.ExitCode(false) != verifier.ExitFatal {
		t.Fatalf("result %+v exit %d", f, res.ExitCode(false))
	}
	var status string
	if err := s.query(`SELECT status FROM files WHERE path = ?`, big).Scan(&status); err != nil || status != "done" {
		t.Fatalf("status %s (%v)", status, err)
	}
}

func TestACheckThatFailsOnTheSameContentStaysOpenUntilAReadPasses(t *testing.T) {
	s := fetched(t)
	rel := "ena/PRJEB0001/SRR0000001_1.fastq.gz"
	var md5 string
	if err := s.query(`SELECT md5_expected FROM files WHERE path = ?`, rel).Scan(&md5); err != nil {
		t.Fatal(err)
	}
	s.exec(`UPDATE files SET md5_expected = ? WHERE path = ?`, strings.Repeat("0", 32), rel)
	before := s.lastVerified()
	res := s.verify(Options{Mode: Deep})
	f := byPath(res)[rel]
	if f.Outcome != Invalid || f.Severity != model.Fatal || len(f.Failed) == 0 || f.Failed[0].ID != "checksum_mismatch" {
		t.Fatalf("result %+v", f)
	}
	if after := s.lastVerified(); after[rel] != before[rel] {
		t.Fatal("last_verified_at moved on a read whose check failed")
	}
	var open int
	if err := s.query(`SELECT count(*) FROM discrepancies WHERE field = 'checksum_mismatch' AND resolved = 0`).Scan(&open); err != nil || open != 1 {
		t.Fatalf("%d open checksum_mismatch (%v)", open, err)
	}
	if res := s.verify(Options{Mode: Deep}); byPath(res)[rel].Outcome != Invalid {
		t.Fatalf("result %+v", byPath(res)[rel])
	}
	if err := s.query(`SELECT count(*) FROM discrepancies WHERE field = 'checksum_mismatch' AND resolved = 0`).Scan(&open); err != nil || open != 1 {
		t.Fatalf("%d open checksum_mismatch after a second --deep (%v): the finding already open is not recorded again", open, err)
	}
	s.exec(`UPDATE files SET md5_expected = ? WHERE path = ?`, md5, rel)
	if res := s.verify(Options{Mode: Deep}); byPath(res)[rel].Outcome != Verified {
		t.Fatalf("result %+v", byPath(res)[rel])
	}
	if err := s.query(`SELECT count(*) FROM discrepancies WHERE field = 'checksum_mismatch' AND resolved = 0`).Scan(&open); err != nil || open != 0 {
		t.Fatalf("%d open checksum_mismatch after a read that passed (%v)", open, err)
	}
}

func TestAFailedCheckFailsEveryVerifyUntilAReadPasses(t *testing.T) {
	s := fetched(t)
	var md5 string
	if err := s.query(`SELECT md5_expected FROM files WHERE path = ?`, mateOne).Scan(&md5); err != nil {
		t.Fatal(err)
	}
	s.exec(`UPDATE files SET reads_expected = 1 WHERE path = ?`, mateOne)
	s.verify(Options{Mode: Deep})
	res := s.verify(Options{})
	if f := byPath(res)[mateOne]; f.Outcome != Invalid || f.Severity != model.Blocking || f.BytesRead != 0 || res.ExitCode(false) != verifier.ExitIncomplete || res.ExitCode(true) != verifier.ExitOK {
		t.Fatalf("exit %d, %+v", res.ExitCode(false), f)
	}
	s.exec(`UPDATE files SET md5_expected = ? WHERE path = ?`, strings.Repeat("0", 32), mateOne)
	s.verify(Options{Mode: Deep})
	s.touch(mateOne)
	res = s.verify(Options{Mode: TrustMtime})
	f := byPath(res)[mateOne]
	if want := "found by an earlier run and not read again: it fails checksum_mismatch, count_mismatch; colligo verify --deep reads it"; f.Reason != want || f.Severity != model.Fatal || f.BytesRead != 0 || res.ExitCode(true) != verifier.ExitFatal {
		t.Fatalf("exit %d, %+v", res.ExitCode(true), f)
	}
	if len(f.Failed) != 2 || f.Failed[0].Declared != strings.Repeat("0", 32) || f.Failed[0].Observed != md5 || f.Failed[1].Severity != model.Blocking {
		t.Fatalf("failed %+v", f.Failed)
	}
	s.exec(`UPDATE files SET md5_expected = ?, reads_expected = NULL WHERE path = ?`, md5, mateOne)
	s.verify(Options{})
	if res := s.verify(Options{}); res.Counts()[Unchanged] != 3 || res.ExitCode(false) != verifier.ExitOK {
		t.Fatalf("exit %d after a read that passed: %v", res.ExitCode(false), res.Counts())
	}
}

func TestARecordedRootThatIsNotTheContentsMakesTheFileStale(t *testing.T) {
	s := fetched(t)
	rel := "ena/PRJEB0001/SRR0000001_1.fastq.gz"
	s.exec(`UPDATE files SET blake3_root = ? WHERE path = ?`, strings.Repeat("e", 64), rel)
	res := s.verify(Options{Mode: Deep})
	f := byPath(res)[rel]
	if f.Outcome != Stale || f.Severity != model.Fatal || len(f.Diverging) != 0 || !strings.Contains(f.Reason, "not the root the study records") {
		t.Fatalf("result %+v", f)
	}
	var field string
	if err := s.query(`SELECT field FROM discrepancies WHERE severity = 'fatal'`).Scan(&field); err != nil || field != "root_mismatch" {
		t.Fatalf("discrepancy %q (%v)", field, err)
	}
}

func TestTheExitCodeOfAVerify(t *testing.T) {
	verified := FileResult{Outcome: Verified}
	blocking := FileResult{Outcome: Invalid, Severity: model.Blocking}
	fatal := FileResult{Outcome: Stale, Severity: model.Fatal}
	for _, c := range []struct {
		name       string
		res        Result
		permissive bool
		want       int
	}{
		{"verified", Result{Files: []FileResult{verified}}, false, verifier.ExitOK},
		{"blocking", Result{Files: []FileResult{verified, blocking}}, false, verifier.ExitIncomplete},
		{"blocking, permissive", Result{Files: []FileResult{blocking}}, true, verifier.ExitOK},
		{"fatal, permissive", Result{Files: []FileResult{blocking, fatal}}, true, verifier.ExitFatal},
		{"no done file", Result{}, false, verifier.ExitIncomplete},
		{"no done file, permissive", Result{}, true, verifier.ExitOK},
		{"trust-mtime, nothing changed", Result{Mode: TrustMtime, Files: []FileResult{{Outcome: Unchanged}}}, false, verifier.ExitQuick},
		{"trust-mtime, changed, permissive", Result{Mode: TrustMtime, Files: []FileResult{{Outcome: Changed, Severity: model.Blocking}}}, true, verifier.ExitQuick},
	} {
		if got := c.res.ExitCode(c.permissive); got != c.want {
			t.Errorf("%s: exit %d, want %d", c.name, got, c.want)
		}
	}
}

func TestAFileWhoseSizeChangedIsStaleAndSaysHow(t *testing.T) {
	s := fetched(t)
	rel := "ena/PRJEB0001/SRR0000001_1.fastq.gz"
	info, err := os.Stat(s.path(rel))
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(s.path(rel), os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write([]byte("tail")); err != nil {
		t.Fatal(err)
	}
	f.Close()
	res := s.verify(Options{})
	got := byPath(res)[rel]
	want := fmt.Sprintf("its size is %d bytes instead of %d, and group 0 of 1 no longer matches", info.Size()+4, info.Size())
	if got.Outcome != Stale || got.Severity != model.Fatal || !strings.Contains(got.Reason, want) {
		t.Fatalf("result %+v", got)
	}
	if err := os.Truncate(s.path(big), facts.GroupSize+10); err != nil {
		t.Fatal(err)
	}
	got = byPath(s.verify(Options{}))[big]
	if got.Outcome != Stale || !strings.Contains(got.Reason, "and groups 1 and 2 of 3 no longer match") || len(got.Diverging) != 2 || got.Diverging[1] != 2 {
		t.Fatalf("truncated %+v", got)
	}
}

func TestTrustMtimeOnAFileWithoutABaselineSaysSoAndReadsNothing(t *testing.T) {
	s := fetched(t)
	s.exec(`UPDATE files SET verified_size = NULL, verified_mtime = NULL, verified_inode = NULL WHERE path = ?`, big)
	res := s.verify(Options{Mode: TrustMtime})
	got := byPath(res)[big]
	if got.Outcome != Changed || got.Severity != model.Blocking || got.BytesRead != 0 || !strings.Contains(got.Reason, "no baseline") || res.ExitCode(false) != verifier.ExitIncomplete {
		t.Fatalf("result %+v exit %d", got, res.ExitCode(false))
	}
}
