package store

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/internal/downloader"
	"github.com/colligo-go/colligo/internal/facts"
	"github.com/colligo-go/colligo/internal/fsfake"
	"github.com/colligo-go/colligo/internal/journaltest"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
)

func runOn(t *testing.T, name secret.Name, opts ...Option) (*Store, *Run) {
	t.Helper()
	s, err := openLocal(t, name, opts...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	run, err := s.BeginRun(context.Background(), RunMeta{Step: "fetch", ArgvShape: "fetch <arg>"})
	if err != nil {
		t.Fatal(err)
	}
	return s, run
}

func declaredFile(t *testing.T, s *Store, run *Run) File {
	t.Helper()
	ctx := context.Background()
	url, err := secret.NewEndpoint("https://ftp.sra.ebi.ac.uk/vol1/fastq/SRR000/SRR0000001/SRR0000001_1.fastq.gz")
	if err != nil {
		t.Fatal(err)
	}
	sample := Sample{Experiment: "PRJ1", Accession: "SRR0000001", Role: "run"}
	f := File{Sample: sample.ID(), URL: url, Name: s.root.Join(secret.NewName("PRJ1/SRR0000001_1.fastq.gz")), Format: "fastq", Size: 42, MD5: strings.Repeat("a", 32)}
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
	return f
}

func TestStoreJournalPassesTheJournalContract(t *testing.T) {
	journaltest.Run(t, func(t *testing.T) journaltest.Subject {
		name := freshName(t)
		s, run := runOn(t, name)
		f := declaredFile(t, s, run)
		survivor := copyStudy(t, s)
		s.beforeEachOperation(func(op fsfake.Op) error {
			if op.Kind == fsfake.OpSync {
				survivor = copyStudy(t, s)
			}
			return nil
		})
		return journaltest.Subject{
			Journal: run.Journal(f.ID(), f.Name),
			Reopen: func(t *testing.T) downloader.Journal {
				_, next := runOn(t, name, withoutLocks(errors.ErrUnsupported))
				return next.Journal(f.ID(), f.Name)
			},
			PowerLoss: func(t *testing.T) downloader.Journal {
				_, next := runOn(t, survivor)
				return next.Journal(f.ID(), f.Name)
			},
		}
	})
}

func TestStoreJournalKeepsEveryEventOfEveryJournal(t *testing.T) {
	s, run := runOn(t, freshName(t))
	f := declaredFile(t, s, run)
	j := run.Journal(f.ID(), f.Name)
	ctx := context.Background()
	st, err := j.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	at := "2026-12-06T12:00:00Z"
	from := model.StatusPending
	for _, to := range []model.Status{model.StatusQueued, model.StatusDownloading, model.StatusFailed} {
		st.Events = append(st.Events, downloader.Event{From: from, To: to, At: at})
		from = to
	}
	st.Size, st.Groups, st.LastError = 42, []string{""}, "connection reset by peer"
	if err := j.Commit(ctx, st, downloader.Lazy); err != nil {
		t.Fatal(err)
	}
	var events, reasons int
	if err := s.db.QueryRow(`SELECT count(*), count(reason) FROM file_events WHERE file_id = ?`, string(f.ID())).Scan(&events, &reasons); err != nil {
		t.Fatal(err)
	}
	if events != 4 || reasons != 2 {
		t.Fatalf("%d events with %d reasons, want the declaration and three transitions, the failure with its reason", events, reasons)
	}
	var status string
	var groups int
	if err := s.db.QueryRow(`SELECT status, (SELECT count(*) FROM file_groups WHERE file_id = files.id) FROM files WHERE id = ?`, string(f.ID())).Scan(&status, &groups); err != nil {
		t.Fatal(err)
	}
	if status != "failed" || groups != 1 {
		t.Fatalf("files.status %s with %d groups", status, groups)
	}
	quiet := st
	quiet.LastError = "another failure"
	var journal *downloader.JournalError
	if err := j.Commit(ctx, quiet, downloader.Lazy); !errors.As(err, &journal) {
		t.Fatalf("a failure with no event gave %v", err)
	}
	if err := run.write(ctx, lazy, note(0)); err == nil || !strings.Contains(err.Error(), "writer_notes") {
		t.Fatalf("a refused commit stopped the writer: %v", err)
	}
}

func TestAWeakOrADateValidatorIsKeptWhereItBelongs(t *testing.T) {
	for v, column := range map[string]string{`"abc"`: "etag", `W/"abc"`: "etag", "Wed, 21 Oct 2026 07:28:00 GMT": "last_modified"} {
		etag, modified := splitValidator(v)
		got := "etag"
		if modified.Valid {
			got = "last_modified"
		}
		if got != column || etag.String+modified.String != v {
			t.Errorf("validator %s stored in %s", v, got)
		}
	}
}

func TestSavingAFileTwiceKeepsItsProgress(t *testing.T) {
	s, run := runOn(t, freshName(t))
	f := declaredFile(t, s, run)
	if _, err := s.db.Exec(`UPDATE files SET status = 'done' WHERE id = ?`, string(f.ID())); err != nil {
		t.Fatal(err)
	}
	if err := saved(run.SaveFile(context.Background(), f)); err != nil {
		t.Fatal(err)
	}
	var status, path, part string
	var stripped int
	if err := s.db.QueryRow(`SELECT status, path, path_part, url_query_stripped FROM files WHERE id = ?`, string(f.ID())).Scan(&status, &path, &part, &stripped); err != nil {
		t.Fatal(err)
	}
	if status != "done" || path != "PRJ1/SRR0000001_1.fastq.gz" || part != path+".part" || stripped != 0 {
		t.Fatalf("status %s path %s part %s stripped %d", status, path, part, stripped)
	}
	outside := f
	outside.Name = secret.NewName("/elsewhere/x.fastq.gz")
	if err := saved(run.SaveFile(context.Background(), outside)); err == nil {
		t.Fatal("a file outside the study root was recorded")
	}
}

func TestARedeclaredFileThatIsNotDoneTakesTheNewDeclaration(t *testing.T) {
	s, run := runOn(t, freshName(t))
	f := declaredFile(t, s, run)
	ctx := context.Background()
	again := f
	again.Size, again.MD5 = 43, strings.Repeat("B", 32)
	re, err := run.SaveFile(ctx, again)
	if err != nil {
		t.Fatal(err)
	}
	want := []Change{{Field: "size", Recorded: "42", Declared: "43"}, {Field: "md5", Recorded: strings.Repeat("a", 32), Declared: strings.Repeat("b", 32)}}
	if re.Status != model.StatusPending || !reflect.DeepEqual(re.Changes, want) {
		t.Fatalf("redeclaration %+v, want pending with %+v", re, want)
	}
	var size int64
	var md5 string
	if err := s.db.QueryRow(`SELECT size_expected, md5_expected FROM files WHERE id = ?`, string(f.ID())).Scan(&size, &md5); err != nil || size != 43 || md5 != strings.Repeat("B", 32) {
		t.Fatalf("recorded size %d md5 %s (%v): a file not done is judged against the new declaration", size, md5, err)
	}
	rows, err := s.db.Query(`SELECT field, declared, observed, severity, experiment_id FROM discrepancies ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var field, declared, observed, severity, experiment string
		if err := rows.Scan(&field, &declared, &observed, &severity, &experiment); err != nil {
			t.Fatal(err)
		}
		got = append(got, strings.Join([]string{field, declared, observed, severity, experiment}, " "))
	}
	if want := []string{"redeclared_size 43 42 advisory PRJ1", "redeclared_md5 " + strings.Repeat("b", 32) + " " + strings.Repeat("a", 32) + " advisory PRJ1"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("discrepancies %q, want %q", got, want)
	}
	if re, err := run.SaveFile(ctx, again); err != nil || len(re.Changes) != 0 {
		t.Fatalf("the same declaration again gives %+v (%v)", re, err)
	}
}

func TestARedeclaredDoneFileIsNeverWritten(t *testing.T) {
	s, run := runOn(t, freshName(t))
	f := declaredFile(t, s, run)
	ctx := context.Background()
	if _, err := s.db.Exec(`UPDATE files SET status = 'done', blake3_root = 'r1' WHERE id = ?`, string(f.ID())); err != nil {
		t.Fatal(err)
	}
	swapped := f
	swapped.Size, swapped.MD5, swapped.SHA256 = 43, strings.Repeat("b", 32), strings.Repeat("c", 64)
	re, err := run.SaveFile(ctx, swapped)
	if err != nil {
		t.Fatal(err)
	}
	if re.Status != model.StatusDone || re.Root != "r1" || len(re.Changes) != 3 || re.Recorded.Size != 42 || re.Recorded.MD5 != f.MD5 || re.Recorded.SHA256 != "" {
		t.Fatalf("redeclaration %+v: a done file reports every new or different value and what was recorded", re)
	}
	var size int64
	var md5 string
	var discrepancies int
	if err := s.db.QueryRow(`SELECT size_expected, md5_expected, (SELECT count(*) FROM discrepancies) FROM files WHERE id = ?`, string(f.ID())).Scan(&size, &md5, &discrepancies); err != nil || size != 42 || md5 != f.MD5 || discrepancies != 0 {
		t.Fatalf("recorded size %d md5 %s, %d discrepancies (%v): a done file is never written, and only its bytes can tell a swap", size, md5, discrepancies, err)
	}
	dropped := f
	dropped.MD5 = ""
	if re, err := run.SaveFile(ctx, dropped); err != nil || len(re.Changes) != 0 {
		t.Fatalf("a value the source no longer declares gives %+v (%v): it contradicts nothing", re, err)
	}
}

func TestTheFileIDIsStableAndHidesTheQuery(t *testing.T) {
	plain, _ := secret.NewEndpoint("https://example.org/a.fastq.gz")
	signed, _ := secret.NewEndpoint("https://example.org/a.fastq.gz?token=secret")
	sample := SampleIDFor("PRJ1", "SRR1")
	if FileIDFor(sample, plain, "") != FileIDFor(sample, signed, "") {
		t.Fatal("a query changed the id: the id would depend on a credential")
	}
	if FileIDFor(sample, plain, "") == FileIDFor(SampleIDFor("PRJ2", "SRR1"), plain, "") {
		t.Fatal("the same URL in two experiments has one id")
	}
	if len(FileIDFor(sample, plain, "")) != 32 || SampleIDFor("PRJ1", "SRR1") != sample {
		t.Fatal("the id is not 32 stable hex digits")
	}
}

func TestAFactAlreadyRecordedIsNeverReplaced(t *testing.T) {
	s, run := runOn(t, freshName(t))
	ctx := context.Background()
	var res facts.Result
	res.Size = 42
	res.Root[0] = 1
	res.Facts = []model.Fact{{Kind: "read_count", ExtractorVersion: "fastq-5", Value: []byte(`{"reads":10}`)}}
	if err := run.SaveFacts(ctx, res); err != nil {
		t.Fatal(err)
	}
	res.Facts[0].Value = []byte(`{"reads":11}`)
	if err := run.SaveFacts(ctx, res); err != nil {
		t.Fatal(err)
	}
	got, err := s.Facts(ctx, res.RootHex())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || string(got[0].Value) != `{"reads":10}` {
		t.Fatalf("facts %+v", got)
	}
	var runID sql.NullInt64
	if err := s.db.QueryRow(`SELECT run_id FROM facts WHERE kind = 'read_count'`).Scan(&runID); err != nil || runID.Int64 != run.ID() {
		t.Fatalf("fact recorded by run %v (%v), want %d", runID, err, run.ID())
	}
}

func TestASourceKeepsItsClassification(t *testing.T) {
	_, run := runOn(t, freshName(t))
	ctx := context.Background()
	if err := run.SaveSource(ctx, Source{ID: "ena", Classification: "public"}); err != nil {
		t.Fatal(err)
	}
	err := run.SaveSource(ctx, Source{ID: "ena", Classification: "restricted"})
	var schema *SchemaError
	if !errors.As(err, &schema) {
		t.Fatalf("a changed classification gave %v", err)
	}
}
