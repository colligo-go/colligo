package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/colligo-go/colligo/internal/facts"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
)

func adoptRun(t *testing.T, opts ...Option) (*Store, *Run) {
	t.Helper()
	s, err := openLocal(t, freshName(t), opts...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	run, err := s.BeginRun(context.Background(), RunMeta{Step: "adopt", ArgvShape: "adopt <arg>"})
	if err != nil {
		t.Fatal(err)
	}
	return s, run
}

func declareAdopted(t *testing.T, s *Store, run *Run, rels ...string) []FileID {
	t.Helper()
	ctx := context.Background()
	if err := run.SaveSource(ctx, Source{ID: "ega", Classification: "public"}); err != nil {
		t.Fatal(err)
	}
	sample := Sample{Experiment: "EXP1", Accession: "S1", Role: "run"}
	var files []AdoptedFile
	for _, rel := range rels {
		files = append(files, AdoptedFile{Sample: sample.ID(), Name: s.root.Join(secret.NewName(rel))})
	}
	ids, err := run.DeclareAdopted(ctx, Experiment{ID: "EXP1", Source: "ega", Type: "unknown"}, []Sample{sample}, files)
	if err != nil {
		t.Fatal(err)
	}
	return ids
}

func readOf(t *testing.T, data string) facts.Result {
	t.Helper()
	res, err := facts.Compute(context.Background(), strings.NewReader(data), facts.Options{ComputeHashes: true})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func eventsOf(t *testing.T, s *Store, id FileID) []string {
	t.Helper()
	rows, err := s.db.Query(`SELECT coalesce(from_status, '-') || '>' || to_status FROM file_events WHERE file_id = ? ORDER BY id`, string(id))
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var e string
		if err := rows.Scan(&e); err != nil {
			t.Fatal(err)
		}
		out = append(out, e)
	}
	return out
}

func TestTheEventsOfAnAdoptionFollowTheStateTable(t *testing.T) {
	for status, path := range adoptionPaths {
		from := model.StatusPending
		for _, to := range path {
			if !model.CanTransition(from, to) {
				t.Errorf("%s: the table of SPEC §4 has no %s to %s", status, from, to)
			}
			from = to
		}
		if from != status {
			t.Errorf("%s: its events end in %s", status, from)
		}
	}
}

func TestAnAdoptedFileKeepsItsHistoryItsGroupsAndItsBaseline(t *testing.T) {
	s, run := adoptRun(t)
	ctx := context.Background()
	id := declareAdopted(t, s, run, "raw/x_1.fastq")[0]
	if again := declareAdopted(t, s, run, "raw/x_1.fastq")[0]; again != id {
		t.Fatalf("the same file has the ids %s and %s", id, again)
	}
	read := readOf(t, "@r1\nACGT\n+\nIIII\n")
	base := Baseline{Size: 16, MTime: "2026-12-24T00:00:00.000000000Z", Inode: 7}
	if err := run.SaveAdoption(ctx, id, Adoption{Status: model.StatusAdopted, Format: "fastq", Inferred: true, Read: read, Baseline: base}); err != nil {
		t.Fatal(err)
	}
	var confidence, url, pair sql.NullString
	if err := s.db.QueryRow(`SELECT format_confidence FROM files`).Scan(&confidence); err != nil || confidence.String != "inferred" {
		t.Fatalf("confidence %v (%v) of a format no one declared", confidence, err)
	}
	if err := run.SaveAdoption(ctx, id, Adoption{Status: model.StatusDone, MD5: strings.ToUpper(read.MD5Hex()), Format: "fastq", Read: read, Baseline: base}); err != nil {
		t.Fatal(err)
	}
	if err := run.SaveAdoption(ctx, id, Adoption{Status: model.StatusQueued}); err == nil {
		t.Fatal("an adoption that ends in queued was recorded")
	}
	want := []string{"->pending", "pending>adopted", "->pending", "pending>adopted", "adopted>verifying", "verifying>validating", "validating>done"}
	if got := eventsOf(t, s, id); !slices.Equal(got, want) {
		t.Fatalf("events %q, want %q", got, want)
	}
	files, err := s.Files(ctx)
	if err != nil || len(files) != 1 {
		t.Fatalf("files %+v (%v)", files, err)
	}
	f := files[0]
	if f.Origin != OriginAdopted || f.Format != "fastq" || f.Role != "run" || f.Path.String() != "raw/x_1.fastq" || f.Status != model.StatusDone ||
		f.Root != read.RootHex() || f.Expected.MD5 != read.MD5Hex() || f.Baseline == nil || *f.Baseline != base || f.LastVerifiedAt == "" {
		t.Fatalf("file %+v", f)
	}
	groups, size, err := s.Groups(ctx, id)
	if err != nil || size != 16 || !slices.Equal(groups, []string{fmt.Sprintf("%x", read.Groups[0])}) {
		t.Fatalf("groups %v over %d bytes (%v)", groups, size, err)
	}
	if err := s.db.QueryRow(`SELECT format_confidence, url, pair_id FROM files`).Scan(&confidence, &url, &pair); err != nil || confidence.String != "declared" || url.Valid || !pair.Valid {
		t.Fatalf("confidence %v, url %v, pair %v (%v)", confidence, url, pair, err)
	}
}

func TestAnAdoptionThatFailsKeepsWhatFailedAndNoBaseline(t *testing.T) {
	s, run := adoptRun(t)
	ctx := context.Background()
	id := declareAdopted(t, s, run, "x.fastq")[0]
	read := readOf(t, "@r1\nACGT\n+\nIIII\n")
	failed := []model.Assertion{{ID: "checksum_mismatch", Severity: model.Fatal, Declared: strings.Repeat("a", 32), Observed: read.MD5Hex()}}
	for range 2 {
		if err := run.SaveAdoption(ctx, id, Adoption{Status: model.StatusFailed, MD5: strings.Repeat("a", 32), Format: "fastq", Read: read, Failed: failed}); err != nil {
			t.Fatal(err)
		}
	}
	open, err := s.OpenDiscrepancies(ctx)
	if err != nil || len(open) != 1 || open[0].Field != "checksum_mismatch" || open[0].Step != "adopt" || open[0].Experiment != "EXP1" || open[0].File != id {
		t.Fatalf("open %+v (%v): a second reading replaces what the first one found", open, err)
	}
	files, err := s.Files(ctx)
	if err != nil || files[0].Status != model.StatusFailed || files[0].Root != "" || files[0].Baseline != nil || files[0].LastVerifiedAt != "" {
		t.Fatalf("file %+v (%v): a content that is not the one declared stands for nothing", files[0], err)
	}
	if groups, size, err := s.Groups(ctx, id); err != nil || len(groups) != 0 || size != -1 {
		t.Fatalf("groups %v over %d bytes (%v)", groups, size, err)
	}
	if err := run.SaveAdoption(ctx, id, Adoption{Status: model.StatusAdopted, Format: "fastq", Read: read}); err != nil {
		t.Fatal(err)
	}
	if open, err := s.OpenDiscrepancies(ctx); err != nil || len(open) != 0 {
		t.Fatalf("open %+v (%v) after a reading that passed", open, err)
	}
}

func TestAnAdoptionKeepsWhatTheSourceSaidOfTheRun(t *testing.T) {
	s, run := adoptRun(t)
	ctx := context.Background()
	id := declareAdopted(t, s, run, "x.fastq")[0]
	adopt := func(a Adoption) {
		t.Helper()
		a.Read = readOf(t, "x")
		if err := run.SaveAdoption(ctx, id, a); err != nil {
			t.Fatal(err)
		}
	}
	adopt(Adoption{Status: model.StatusAdopted})
	if err := run.SaveUnlistedRuns(ctx, "EXP1", []UnlistedRun{{Accession: "S1", Reason: "withdrawn", Status: "suppressed"}}); err != nil {
		t.Fatal(err)
	}
	for _, a := range []Adoption{
		{Status: model.StatusInvalid, Failed: []model.Assertion{{ID: "format_declared", Severity: model.Blocking}}},
		{Status: model.StatusAdopted},
	} {
		adopt(a)
		open, err := s.OpenDiscrepancies(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var fields []string
		for _, d := range open {
			if d.File == id {
				fields = append(fields, d.Field)
			}
		}
		want := []string{"source_status"}
		for _, f := range a.Failed {
			want = append(want, f.ID)
		}
		slices.Sort(fields)
		slices.Sort(want)
		if !slices.Equal(fields, want) {
			t.Errorf("read again as %s: open %q on the file, want %q", a.Status, fields, want)
		}
	}
}

func TestComparingTheMatesClosesOnlyWhatComparingThemFound(t *testing.T) {
	s, run := adoptRun(t)
	ctx := context.Background()
	id := declareAdopted(t, s, run, "x_1.fastq")[0]
	if err := run.SaveAdoption(ctx, id, Adoption{Status: model.StatusAdopted, Read: readOf(t, "x")}); err != nil {
		t.Fatal(err)
	}
	if err := run.SaveFinding(ctx, id, Finding{Field: "count_mismatch"}, model.Blocking); err != nil {
		t.Fatal(err)
	}
	for _, failed := range [][]model.Assertion{{{ID: "pair_count", Severity: model.Blocking}}, nil} {
		if err := run.SavePairs(ctx, map[FileID][]model.Assertion{id: failed}); err != nil {
			t.Fatal(err)
		}
		open, err := s.OpenDiscrepancies(ctx)
		if err != nil || len(open) != 1+len(failed) || !slices.ContainsFunc(open, func(d OpenDiscrepancy) bool { return d.Field == "count_mismatch" }) {
			t.Fatalf("open %+v (%v) with the pair failing in %v", open, err, failed)
		}
	}
}

func TestAnAdoptedFileGoesStaleFromAdopted(t *testing.T) {
	s, run := adoptRun(t)
	ctx := context.Background()
	id := declareAdopted(t, s, run, "x.fastq")[0]
	if err := run.SaveAdoption(ctx, id, Adoption{Status: model.StatusAdopted, Read: readOf(t, "x")}); err != nil {
		t.Fatal(err)
	}
	if err := run.MarkStale(ctx, id, []int{0}, Finding{Field: "groups_diverged"}); err != nil {
		t.Fatal(err)
	}
	if got := eventsOf(t, s, id); got[len(got)-1] != "adopted>stale" {
		t.Fatalf("events %q", got)
	}
}

func TestADownloadedFileIsNeverSavedAsAnAdoption(t *testing.T) {
	s, run := runOn(t, freshName(t))
	f := declaredFile(t, s, run)
	if err := run.SaveAdoption(context.Background(), f.ID(), Adoption{Status: model.StatusAdopted, Read: readOf(t, "x")}); err == nil {
		t.Fatal("a file that fetch declared was saved as adopted")
	}
}

func TestPairsAreNumberedOnlyByTheNamesTheContractReads(t *testing.T) {
	s, run := adoptRun(t)
	declareAdopted(t, s, run, "a/x_1.fastq.gz", "a/x_2.fastq.gz", "b/x_1.fastq.gz", "a/y_R1.fastq.gz", "a/y_R2.fastq.gz", "a/CRR042720_f1.fq.gz", "a/CRR042720_r2.fq.gz", "a/z.bam")
	pairs := map[string]string{}
	rows, err := s.db.Query(`SELECT path, coalesce(pair_id, '') FROM files`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var path, pair string
		if err := rows.Scan(&path, &pair); err != nil {
			t.Fatal(err)
		}
		pairs[path] = pair
	}
	if pairs["a/x_1.fastq.gz"] == "" || pairs["a/x_1.fastq.gz"] != pairs["a/x_2.fastq.gz"] || pairs["b/x_1.fastq.gz"] == pairs["a/x_1.fastq.gz"] {
		t.Fatalf("pairs %v", pairs)
	}
	for _, name := range []string{"a/y_R1.fastq.gz", "a/y_R2.fastq.gz", "a/CRR042720_f1.fq.gz", "a/CRR042720_r2.fq.gz", "a/z.bam"} {
		if pairs[name] != "" {
			t.Errorf("%s is in the pair %s: CONTRACT.md §3 tells the mates by _1 and _2 alone", name, pairs[name])
		}
	}
}

func TestADownloadNeverTakesThePlaceOfAnAdoptedFile(t *testing.T) {
	s, run := runOn(t, freshName(t))
	declareAdopted(t, s, run, "PRJ1/SRR0000001_1.fastq.gz")
	ctx := context.Background()
	url, err := secret.NewEndpoint("https://ftp.sra.ebi.ac.uk/vol1/fastq/SRR000/SRR0000001/SRR0000001_1.fastq.gz")
	if err != nil {
		t.Fatal(err)
	}
	sample := Sample{Experiment: "EXP1", Accession: "SRR0000001", Role: "run"}
	if err := run.SaveSample(ctx, sample); err != nil {
		t.Fatal(err)
	}
	f := File{Sample: sample.ID(), URL: url, Name: s.root.Join(secret.NewName("PRJ1/SRR0000001_1.fastq.gz"))}
	var held *AdoptedPathError
	if _, err := run.SaveFile(ctx, f); !errors.As(err, &held) || held.Severity() != model.Blocking {
		t.Fatalf("got %v", err)
	}
	f.Name = s.root.Join(secret.NewName("PRJ1/elsewhere.fastq.gz"))
	if _, err := run.SaveFile(ctx, f); err != nil {
		t.Fatalf("the refusal ended the run: %v", err)
	}
	set, err := run.SaveSourceSet(ctx, "EXP1", []SetMember{{Identity: IdentityFor(sample.ID(), url)}}, nil)
	if err != nil || set.Changed {
		t.Fatalf("set %+v (%v)", set, err)
	}
	other, err := secret.NewEndpoint("https://ftp.sra.ebi.ac.uk/vol1/fastq/SRR000/SRR0000001/SRR0000001_2.fastq.gz")
	if err != nil {
		t.Fatal(err)
	}
	set, err = run.SaveSourceSet(ctx, "EXP1", []SetMember{{Identity: IdentityFor(sample.ID(), url)}, {Identity: IdentityFor(sample.ID(), other)}}, nil)
	if err != nil || len(set.Added) != 1 || len(set.Removed) != 0 {
		t.Fatalf("set %+v (%v): an adopted file is no member of what the source declares", set, err)
	}
}

func TestAKilledAdoptIsReportedWithTheFilesItDidNotRead(t *testing.T) {
	for _, declared := range []bool{true, false} {
		s, run := adoptRun(t)
		if declared {
			ids := declareAdopted(t, s, run, "x.fastq", "y.fastq")
			if err := run.SaveAdoption(context.Background(), ids[0], Adoption{Status: model.StatusAdopted, Read: readOf(t, "x")}); err != nil {
				t.Fatal(err)
			}
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		again, err := openLocal(t, s.name)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { again.Close() })
		in := again.Interrupted()
		if in == nil || in.Step != "adopt" || in.Cancelled || in.NotDone != 0 {
			t.Fatalf("interruption %+v: an adopt that never ended may not have compared its pairs", in)
		}
		if want := map[bool]int{true: 1, false: 0}[declared]; in.NotAdopted != want {
			t.Fatalf("%d files not adopted, want %d", in.NotAdopted, want)
		}
	}
}

func TestAKilledScrubCountsNoFileItHadNoRoomFor(t *testing.T) {
	for shape, want := range map[string]int{"verify --deep": 1, "verify --config <value> --scrub": 0} {
		s, run := adoptRun(t)
		id := declareAdopted(t, s, run, "x.fastq")[0]
		if err := run.SaveAdoption(context.Background(), id, Adoption{Status: model.StatusAdopted, Read: readOf(t, "x")}); err != nil {
			t.Fatal(err)
		}
		if err := run.End(0); err != nil {
			t.Fatal(err)
		}
		time.Sleep(2 * time.Millisecond)
		if _, err := s.BeginRun(context.Background(), RunMeta{Step: "verify", ArgvShape: shape}); err != nil {
			t.Fatal(err)
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		again, err := openLocal(t, s.name)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { again.Close() })
		if in := again.Interrupted(); (in != nil) != (want > 0) || in != nil && in.NotVerified != want {
			t.Fatalf("%s: interruption %+v, want %d files not verified", shape, in, want)
		}
	}
}

func TestAClockBehindTheLastEventStopsARunBeforeItWrites(t *testing.T) {
	name := freshName(t)
	at := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	begin := func(now time.Time, meta RunMeta) (*Store, *Run, error) {
		s, err := openLocal(t, name, WithClock(func() time.Time { return now }))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.Close() })
		run, err := s.BeginRun(context.Background(), meta)
		return s, run, err
	}
	s, run, err := begin(at, RunMeta{Step: "fetch"})
	if err != nil {
		t.Fatal(err)
	}
	declaredFile(t, s, run)
	if err := errors.Join(run.End(0), s.Close()); err != nil {
		t.Fatal(err)
	}
	if s, run, err = begin(at, RunMeta{Step: "verify"}); err != nil {
		t.Fatalf("the same instant is not behind: %v", err)
	}
	if err := errors.Join(run.End(0), s.Close()); err != nil {
		t.Fatal(err)
	}
	before := countRuns(t, name)
	early := at.Add(-72 * time.Hour)
	s, _, err = begin(early, RunMeta{Step: "verify"})
	var behind *ClockError
	if !errors.As(err, &behind) || behind.Severity() != model.Blocking || !strings.Contains(err.Error(), "72h0m0s behind") {
		t.Fatalf("got %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if after := countRuns(t, name); after != before {
		t.Fatalf("%d runs recorded, %d before: a refused run writes nothing", after, before)
	}
	s, run, err = begin(early, RunMeta{Step: "status"})
	if err != nil || !slices.ContainsFunc(s.Warnings(), func(w string) bool { return strings.Contains(w, "72h0m0s behind") }) {
		t.Fatalf("status: %v, warnings %q", err, s.Warnings())
	}
	if err := errors.Join(run.End(0), s.Close()); err != nil {
		t.Fatal(err)
	}
	if s, _, err = begin(early, RunMeta{Step: "adopt"}); !errors.As(err, &behind) {
		t.Fatalf("a status with this clock settled nothing: got %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, run, err = begin(early, RunMeta{Step: "verify", Permissive: true})
	if err != nil || len(s.Warnings()) == 0 {
		t.Fatalf("permissive: %v, warnings %q", err, s.Warnings())
	}
	if err := errors.Join(run.End(0), s.Close()); err != nil {
		t.Fatal(err)
	}
	s, run, err = begin(early.Add(time.Second), RunMeta{Step: "verify"})
	if err != nil {
		t.Fatalf("a run that went on with the right clock settles it: %v", err)
	}
	if err := errors.Join(run.End(0), s.Close()); err != nil {
		t.Fatal(err)
	}
}

func TestTheClockIsComparedWithEveryStepThatRecordsWhatAStudyHolds(t *testing.T) {
	for _, step := range []string{"fetch", "recheck", "verify", "adopt"} {
		now := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
		s, err := openLocal(t, freshName(t), WithClock(func() time.Time { return now }))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.Close() })
		run, err := s.BeginRun(context.Background(), RunMeta{Step: step})
		if err != nil {
			t.Fatal(err)
		}
		if err := run.End(0); err != nil {
			t.Fatal(err)
		}
		now = now.Add(-time.Hour)
		var behind *ClockError
		if _, err := s.BeginRun(context.Background(), RunMeta{Step: "fetch"}); !errors.As(err, &behind) {
			t.Errorf("a clock behind the last %s: got %v", step, err)
		}
	}
}

func TestTheClockIsComparedWithTheLastEventOfARunThatWasKilled(t *testing.T) {
	name := freshName(t)
	now := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	s, err := openLocal(t, name, WithClock(func() time.Time { return now }))
	if err != nil {
		t.Fatal(err)
	}
	run, err := s.BeginRun(context.Background(), RunMeta{Step: "fetch"})
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Hour)
	declaredFile(t, s, run)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	between := now.Add(-time.Minute)
	s, err = openLocal(t, name, WithClock(func() time.Time { return between }))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	var behind *ClockError
	if _, err := s.BeginRun(context.Background(), RunMeta{Step: "fetch"}); !errors.As(err, &behind) || behind.Last.Sub(behind.Now) != time.Minute {
		t.Fatalf("got %v", err)
	}
	if _, err := os.Stat(s.mutex().String()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the refused run kept the study (%v)", err)
	}
}

func TestTheClockIsComparedWithTheEndOfTheLastRunOfColligo(t *testing.T) {
	now := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	s, err := openLocal(t, freshName(t), WithClock(func() time.Time { return now }))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	begin := func() (*Run, error) { return s.BeginRun(context.Background(), RunMeta{Step: "fetch"}) }
	run, err := begin()
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Hour)
	if err := run.End(0); err != nil {
		t.Fatal(err)
	}
	now = now.Add(-30 * time.Minute)
	var behind *ClockError
	if _, err := begin(); !errors.As(err, &behind) || behind.Last.Sub(behind.Now) != 30*time.Minute {
		t.Fatalf("got %v", err)
	}
	if _, err := s.db.Exec(`INSERT INTO tool_runs (contract_version, tool, tool_version, git_sha, go_version, step, argv_shape, started_at)
		VALUES (3, 'scribo', '', '', '', 'verify', '', '2030-06-01T00:00:00.000Z')`); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Hour)
	if run, err = begin(); err != nil {
		t.Fatalf("the clock of another tool stopped colligo: %v", err)
	}
	if err := run.End(0); err != nil {
		t.Fatal(err)
	}
}
