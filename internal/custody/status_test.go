package custody

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/colligo-go/colligo/internal/facts"
	"github.com/colligo-go/colligo/internal/store"
	"github.com/colligo-go/colligo/internal/verifier"
	"github.com/colligo-go/colligo/model"
)

const window = 90 * 24 * time.Hour

func (s *study) status(opts StatusOptions) Report {
	s.t.Helper()
	if opts.Window == 0 {
		opts.Window = window
	}
	st, err := store.Open(context.Background(), s.db, store.WithStudy("test", "public"))
	if err != nil {
		s.t.Fatal(err)
	}
	defer st.Close()
	r, err := Status(context.Background(), st, opts)
	if err != nil {
		s.t.Fatal(err)
	}
	return r
}

func custodyByPath(r Report) map[string]FileCustody {
	out := map[string]FileCustody{}
	for _, f := range r.Files {
		out[f.Path.String()] = f
	}
	return out
}

func TestAStudyJustFetchedIsCompleteAndVerified(t *testing.T) {
	s := fetched(t)
	r := s.status(StatusOptions{})
	if c := r.Counts(); c[CustodyVerified] != 3 || len(r.Files) != 3 {
		t.Fatalf("counts %v: %+v", c, r.Files)
	}
	if len(r.Experiments) != 1 {
		t.Fatalf("experiments %+v", r.Experiments)
	}
	e := r.Experiments[0]
	if !e.Complete || e.ExpectedFileCount != 3 || e.Declared != 3 || e.Downloaded != 3 || e.Verified != 3 || len(e.Samples) != 2 || e.Samples[0] != (SampleSummary{Accession: "SRR0000001", Declared: 2, Downloaded: 2, Verified: 2}) {
		t.Fatalf("experiment %+v", e)
	}
	if !r.Complete() || r.Fatal() || r.ExitCode(false) != verifier.ExitOK || r.Interrupted != nil {
		t.Fatalf("complete %v fatal %v exit %d interrupted %+v", r.Complete(), r.Fatal(), r.ExitCode(false), r.Interrupted)
	}
}

func TestAnExperimentIsDueARecheckWhenItsSourceWasAskedTooLongAgo(t *testing.T) {
	const day, month = 24 * time.Hour, 30 * 24 * time.Hour
	s := fetched(t)
	for name, c := range map[string]struct {
		recheck, after time.Duration
		want           string
	}{
		"within the window": {month, 29 * day, ""},
		"beyond it":         {month, 31 * day, "the last answer of its source was 31d ago, beyond the window of 30d"},
		"without a window":  {0, 365 * day, ""},
		"asked after now":   {month, -day, "the last answer of its source is dated "},
	} {
		r := s.status(StatusOptions{RecheckWindow: c.recheck, Now: func() time.Time { return time.Now().Add(c.after) }})
		if e := r.Experiments[0]; e.AskedAt == "" || !strings.HasPrefix(e.RecheckDue, c.want) || (e.RecheckDue == "") != (c.want == "") || !e.Complete || r.ExitCode(false) != verifier.ExitOK {
			t.Errorf("%s: asked at %q, due %q, complete %v, exit %d", name, e.AskedAt, e.RecheckDue, e.Complete, r.ExitCode(false))
		}
	}
	s.exec(`UPDATE experiments SET fetched_at = NULL`)
	if e := s.status(StatusOptions{RecheckWindow: time.Nanosecond}).Experiments[0]; e.AskedAt != "" || e.RecheckDue != "" {
		t.Errorf("an experiment that no fetch recorded: asked at %q, due %q", e.AskedAt, e.RecheckDue)
	}
}

func TestTheWindowDecidesWhenAReadIsNoLongerEnough(t *testing.T) {
	s := fetched(t)
	later := func() time.Time { return time.Now().Add(window + 24*time.Hour) }
	r := s.status(StatusOptions{Now: later})
	if c := r.Counts(); c[CustodyStale] != 3 {
		t.Fatalf("counts %v 91 days after the last read", c)
	}
	if f := custodyByPath(r)[big]; !strings.Contains(f.Reason, "beyond the window of 90d") {
		t.Fatalf("reason %q", f.Reason)
	}
	if r.ExitCode(false) != verifier.ExitOK || !r.Complete() {
		t.Fatalf("an expired window is not fatal and the study stays complete: exit %d complete %v", r.ExitCode(false), r.Complete())
	}
	if r := s.status(StatusOptions{Now: later, Window: window + 48*time.Hour}); r.Counts()[CustodyVerified] != 3 {
		t.Fatalf("counts %v under a window of 92 days", r.Counts())
	}
}

func TestAFileVerifyFoundDivergingIsInvalidAndFatal(t *testing.T) {
	s := fetched(t)
	s.flipKeepingStat(big, facts.GroupSize+7)
	if r := s.status(StatusOptions{}); r.Counts()[CustodyVerified] != 3 {
		t.Fatalf("status saw a change that kept the stat: %v", r.Counts())
	}
	s.verify(Options{Mode: Deep})
	r := s.status(StatusOptions{})
	f := custodyByPath(r)[big]
	if f.Custody != CustodyInvalid || f.Status != model.StatusStale || !strings.Contains(f.Reason, "removing it lets fetch download it again") {
		t.Fatalf("custody %+v", f)
	}
	if !r.Fatal() || r.ExitCode(false) != verifier.ExitFatal || r.OpenBySeverity()[model.Fatal] != 1 || r.Open[0].Field != "groups_diverged" || r.Open[0].Step != "verify" {
		t.Fatalf("fatal %v exit %d open %+v", r.Fatal(), r.ExitCode(false), r.Open)
	}
	if e := r.Experiments[0]; e.Complete || e.Downloaded != 2 || e.Verified != 2 {
		t.Fatalf("experiment %+v: a stale file is not done", e)
	}
}

func TestAChangedStatIsStaleAndAFileGoneIsFatal(t *testing.T) {
	s := fetched(t)
	s.touch("ena/PRJEB0001/SRR0000001_1.fastq.gz")
	if err := os.Remove(s.path(big)); err != nil {
		t.Fatal(err)
	}
	r := s.status(StatusOptions{})
	got := custodyByPath(r)
	touched, gone := got["ena/PRJEB0001/SRR0000001_1.fastq.gz"], got[big]
	if touched.Custody != CustodyStale || touched.Gone || !strings.Contains(touched.Reason, "stat changed") {
		t.Fatalf("touched %+v", touched)
	}
	if gone.Custody != CustodyStale || !gone.Gone || r.ExitCode(false) != verifier.ExitFatal {
		t.Fatalf("gone %+v exit %d", gone, r.ExitCode(false))
	}
	if got["ena/PRJEB0001/SRR0000001_2.fastq.gz"].Custody != CustodyVerified {
		t.Fatalf("untouched %+v", got["ena/PRJEB0001/SRR0000001_2.fastq.gz"])
	}
}

func TestAFileNeverReadOrNotDoneIsUnverifiedAndTheStudyIncomplete(t *testing.T) {
	s := fetched(t)
	s.exec(`UPDATE files SET last_verified_at = NULL WHERE path = ?`, "ena/PRJEB0001/SRR0000001_1.fastq.gz")
	s.exec(`UPDATE files SET status = 'failed' WHERE path = ?`, "ena/PRJEB0001/SRR0000001_2.fastq.gz")
	r := s.status(StatusOptions{})
	got := custodyByPath(r)
	if f := got["ena/PRJEB0001/SRR0000001_1.fastq.gz"]; f.Custody != CustodyUnverified || !strings.Contains(f.Reason, "never read") {
		t.Fatalf("never read %+v", f)
	}
	if f := got["ena/PRJEB0001/SRR0000001_2.fastq.gz"]; f.Custody != CustodyUnverified || !strings.Contains(f.Reason, "not downloaded (failed)") {
		t.Fatalf("failed %+v", f)
	}
	if e := r.Experiments[0]; e.Complete || e.Downloaded != 2 || r.Complete() || r.ExitCode(false) != verifier.ExitOK {
		t.Fatalf("experiment %+v exit %d: an incomplete study is still exit 0", e, r.ExitCode(false))
	}
}

func TestACheckTheLastVerifyFailedMakesTheFileInvalid(t *testing.T) {
	s := fetched(t)
	rel := "ena/PRJEB0001/SRR0000001_1.fastq.gz"
	s.exec(`UPDATE files SET md5_expected = ? WHERE path = ?`, strings.Repeat("0", 32), rel)
	s.verify(Options{Mode: Deep})
	r := s.status(StatusOptions{})
	if f := custodyByPath(r)[rel]; f.Custody != CustodyInvalid || f.Status != model.StatusDone || !strings.Contains(f.Reason, "checksum_mismatch") {
		t.Fatalf("custody %+v", f)
	}
}

func TestOnlyACheckThatFailedAgainstTheSourceMakesTheFileInvalid(t *testing.T) {
	const found = `INSERT INTO discrepancies (run_id, file_id, field, severity, created_at)
		SELECT (SELECT max(id) FROM tool_runs WHERE step = 'fetch'), id, ?, ?, '2026-12-24T00:00:00.000Z' FROM files WHERE path = ?`
	for _, c := range []struct {
		field, severity string
		want            Custody
	}{
		{"pair_count", "blocking", CustodyInvalid},
		{"count_mismatch", "blocking", CustodyInvalid},
		{"read_count_unexplained", "advisory", CustodyVerified},
		{"groups_diverged", "fatal", CustodyInvalid},
		{"release_unconfirmed", "blocking", CustodyVerified},
		{"swapped_md5", "blocking", CustodyVerified},
		{"source_status", "blocking", CustodyInvalid},
	} {
		s := fetched(t)
		s.exec(found, c.field, c.severity, mateOne)
		for _, step := range []string{"fetch", "recheck"} {
			s.exec(`UPDATE tool_runs SET step = ? WHERE step = 'fetch'`, step)
			if f := custodyByPath(s.status(StatusOptions{}))[mateOne]; f.Custody != c.want {
				t.Errorf("%s %s of a %s: custody %s (%s), want %s", c.field, c.severity, step, f.Custody, f.Reason, c.want)
			}
		}
	}
}

func TestAnExperimentWithAFileTheSourceSwappedIsIncomplete(t *testing.T) {
	s := fetched(t)
	for _, field := range []string{"redeclared_md5", "swapped_size", "swapped_md5"} {
		severity := model.Blocking
		if field == "redeclared_md5" {
			severity = model.Advisory
		}
		s.exec(`INSERT INTO discrepancies (run_id, file_id, experiment_id, field, severity, created_at)
			SELECT (SELECT max(id) FROM tool_runs), id, 'PRJEB0001', ?, ?, '2026-12-24T00:00:00.000Z' FROM files WHERE path = ?`, field, string(severity), mateOne)
		if severity == model.Advisory {
			if e := s.status(StatusOptions{}).Experiments[0]; !e.Complete || len(e.Swapped) != 0 {
				t.Fatalf("experiment %+v: the file was not swapped", e)
			}
		}
	}
	if e := s.status(StatusOptions{}).Experiments[0]; e.Complete || len(e.Swapped) != 1 || e.Swapped[0].String() != mateOne || e.Downloaded != 3 || e.Verified != 3 {
		t.Fatalf("experiment %+v", e)
	}
	s.exec(`UPDATE discrepancies SET resolved = 1`)
	if e := s.status(StatusOptions{}).Experiments[0]; !e.Complete || len(e.Swapped) != 0 {
		t.Fatalf("experiment %+v once the source declares the file again", e)
	}
}

func TestAnExperimentWithARecordThatCouldNotBeUsedIsIncomplete(t *testing.T) {
	s := fetched(t)
	for _, defect := range []string{"read_count is not a number", "base_count is not a number"} {
		s.exec(`INSERT INTO discrepancies (run_id, experiment_id, field, declared, observed, severity, created_at)
			SELECT max(id), 'PRJEB0001', 'source_row_rejected', 'SRR0000009', ?, 'blocking', '2026-12-24T00:00:00.000Z' FROM tool_runs`, defect)
	}
	if e := s.status(StatusOptions{}).Experiments[0]; e.Complete || len(e.Rejected) != 1 || e.Rejected[0] != "SRR0000009" || len(e.Unlisted) != 0 || e.Downloaded != 3 {
		t.Fatalf("experiment %+v: one record with two defects", e)
	}
	s.exec(`UPDATE discrepancies SET resolved = 1`)
	if e := s.status(StatusOptions{}).Experiments[0]; !e.Complete || len(e.Rejected) != 0 {
		t.Fatalf("experiment %+v once the record can be used", e)
	}
}

func TestAnExperimentWithARunTheSourceListsNoMoreIsIncomplete(t *testing.T) {
	s := fetched(t)
	s.exec(`INSERT INTO discrepancies (run_id, experiment_id, field, declared, observed, severity, created_at)
		SELECT max(id), 'PRJEB0001', 'source_accession_unlisted', 'SRR0000009', 'SRR0000009: withdrawn', 'blocking', '2026-12-24T00:00:00.000Z' FROM tool_runs`)
	if e := s.status(StatusOptions{}).Experiments[0]; e.Complete || len(e.Unlisted) != 1 || e.Unlisted[0] != "SRR0000009" || len(e.Rejected) != 0 || e.Downloaded != 3 {
		t.Fatalf("experiment %+v", e)
	}
	s.exec(`UPDATE discrepancies SET resolved = 1`)
	if e := s.status(StatusOptions{}).Experiments[0]; !e.Complete || len(e.Unlisted) != 0 {
		t.Fatalf("experiment %+v once the source lists the run", e)
	}
}

func TestAStudyIsCompleteOnlyWithEveryFileAsItWasReadAndNothingBlocking(t *testing.T) {
	const (
		misdeclared   = "a run of the study does not fit the type or the chemistry that its experiment declares"
		replaced      = "the study has a run and the one that the source put in its place, with the same reads"
		notDownloaded = "not every declared file is downloaded"
		unlisted      = "the source no longer lists a run of the study"
		undeclared    = "the study holds a file that the source does not declare"
		notAdopted    = "not every adopted file is under custody"
		failed        = "a file failed a check"
		changed       = "a file may have changed since its last read, and colligo verify reads it"
	)
	set := func(assignment, rel string) func(*study) {
		return func(s *study) { s.exec(`UPDATE files SET `+assignment+` WHERE path = ?`, rel) }
	}
	declares := func(n int) func(*study) {
		return func(s *study) { s.exec(`UPDATE experiments SET expected_file_count = ?`, n) }
	}
	finds := func(field, declared string, severity model.Severity, rel string) func(*study) {
		return func(s *study) {
			s.exec(`INSERT INTO discrepancies (run_id, experiment_id, file_id, field, declared, severity, created_at)
				SELECT max(id), 'PRJEB0001', (SELECT id FROM files WHERE path = ?), ?, ?, ?, '2026-12-25T00:00:00.000Z' FROM tool_runs WHERE step = 'fetch'`, rel, field, declared, string(severity))
		}
	}
	adds := func(status model.Status) func(*study) {
		return func(s *study) { s.adopt("ena", "PRJEB0001", "S1", "mine.fastq.gz", status) }
	}
	for name, c := range map[string]struct {
		changes []func(*study)
		reason  string
		exit    int
	}{
		"as it was fetched":          {nil, "", verifier.ExitOK},
		"an advisory finding":        {[]func(*study){finds("read_count_unexplained", "", model.Advisory, mateOne)}, "", verifier.ExitOK},
		"a file of its own":          {[]func(*study){adds(model.StatusAdopted)}, "", verifier.ExitOK},
		"a file not downloaded":      {[]func(*study){set(`status = 'failed'`, mateOne)}, notDownloaded, verifier.ExitIncomplete},
		"a file never recorded":      {[]func(*study){declares(4)}, notDownloaded, verifier.ExitIncomplete},
		"one of its own is no other": {[]func(*study){declares(4), adds(model.StatusAdopted)}, notDownloaded, verifier.ExitIncomplete},
		"a run without a file": {[]func(*study){func(s *study) {
			s.exec(`INSERT INTO samples (id, experiment_id, accession, role, confidence) VALUES ('e', 'PRJEB0001', 'ERR9', 'run', 'declared')`)
		}}, "a sample has no file the source lists to download", verifier.ExitIncomplete},
		"a run not listed any more": {[]func(*study){finds("source_accession_unlisted", "SRR0000009", model.Blocking, ""), declares(2)}, unlisted, verifier.ExitIncomplete},
		"a run withdrawn":           {[]func(*study){finds("source_status", "public", model.Blocking, mateOne)}, "the source has withdrawn a run of the study", verifier.ExitIncomplete},
		"a record not usable":       {[]func(*study){finds("source_row_rejected", "SRR0000009", model.Blocking, "")}, "the source returned a record that could not be used", verifier.ExitIncomplete},
		"a run of another type":     {[]func(*study){finds("library_mismatch", "SRR0000002", model.Blocking, "")}, misdeclared, verifier.ExitIncomplete},
		"a run of another kit":      {[]func(*study){finds("chemistry_mismatch", "SRR0000002", model.Blocking, "")}, misdeclared, verifier.ExitIncomplete},
		"a type before a download":  {[]func(*study){set(`status = 'pending'`, mateOne), finds("library_mismatch", "SRR0000002", model.Blocking, "")}, misdeclared, verifier.ExitIncomplete},
		"a kit before a download":   {[]func(*study){set(`status = 'pending'`, mateOne), finds("barcode_read_missing", "SRR0000002", model.Blocking, "")}, misdeclared, verifier.ExitIncomplete},
		"a run and its successor":   {[]func(*study){set(`status = 'pending'`, mateOne), finds("source_run_replaced", "SRR0000002", model.Blocking, "")}, replaced, verifier.ExitIncomplete},
		"a file swapped":            {[]func(*study){finds("swapped_md5", "", model.Blocking, mateOne)}, "the source has swapped a file of the study, and colligo fetch downloads the new one beside it", verifier.ExitIncomplete},
		"a file dropped":            {[]func(*study){declares(2)}, undeclared, verifier.ExitIncomplete},
		"a file adopted, not read":  {[]func(*study){adds(model.StatusPending)}, notAdopted, verifier.ExitIncomplete},
		"a file gone":               {[]func(*study){func(s *study) { os.Remove(s.path(big)) }}, "a file is gone from its path", verifier.ExitFatal},
		"a check that failed":       {[]func(*study){finds("count_mismatch", "", model.Blocking, mateOne)}, failed, verifier.ExitIncomplete},
		"a stat that changed":       {[]func(*study){func(s *study) { s.touch(mateOne) }}, changed, verifier.ExitIncomplete},
		"a file never read":         {[]func(*study){set(`last_verified_at = NULL`, mateOne)}, changed, verifier.ExitIncomplete},
		"a release not confirmed":   {[]func(*study){finds("release_unconfirmed", "", model.Blocking, mateOne)}, "a reference is not the file that its release was published with", verifier.ExitIncomplete},
		"a file added, and held":    {[]func(*study){finds("source_set_added", "SRR0000003/SRR0000003.fastq.gz", model.Blocking, "")}, "the source has changed the set of its files, and colligo recheck --upstream confirms that the study holds them", verifier.ExitIncomplete},
		"a finding of its own kind": {[]func(*study){finds("another", "", model.Blocking, "")}, "a blocking finding is open", verifier.ExitIncomplete},
		"a file to come first":      {[]func(*study){set(`status = 'failed'`, mateOne), finds("source_accession_unlisted", "SRR0000009", model.Blocking, ""), finds("count_mismatch", "", model.Blocking, mateTwo)}, notDownloaded, verifier.ExitIncomplete},
		"a run gone before a check": {[]func(*study){finds("count_mismatch", "", model.Blocking, mateTwo), finds("source_accession_unlisted", "SRR0000009", model.Blocking, "")}, unlisted, verifier.ExitIncomplete},
		"a check before a stat":     {[]func(*study){func(s *study) { s.touch(mateOne) }, finds("count_mismatch", "", model.Blocking, mateTwo)}, failed, verifier.ExitIncomplete},
	} {
		t.Run(name, func(t *testing.T) {
			s := fetched(t)
			for _, change := range c.changes {
				change(s)
			}
			r := s.status(StatusOptions{})
			e := r.Experiments[0]
			if e.Reason != c.reason || e.Complete != (c.reason == "") || r.Incomplete() != c.reason || r.Complete() != e.Complete {
				t.Errorf("complete %v (%q), and the study %v (%q), want %q", e.Complete, e.Reason, r.Complete(), r.Incomplete(), c.reason)
			}
			free := verifier.ExitOK
			if c.exit == verifier.ExitFatal {
				free = c.exit
			}
			if got := r.ExitCode(true); got != c.exit || r.ExitCode(false) != free {
				t.Errorf("exit %d when it has to be complete and %d when not, want %d and %d", got, r.ExitCode(false), c.exit, free)
			}
		})
	}
}

func TestAStudyIsAsCompleteAsEachOfItsExperiments(t *testing.T) {
	whole := ExperimentSummary{Complete: true}
	files := []FileCustody{{}}
	for name, c := range map[string]struct {
		report Report
		want   string
	}{
		"nothing recorded":       {Report{}, "no experiment is recorded"},
		"every run left out":     {Report{Experiments: []ExperimentSummary{whole}}, "the configuration leaves out every run of the study"},
		"every one complete":     {Report{Experiments: []ExperimentSummary{whole, whole}, Files: files}, ""},
		"the last one is not":    {Report{Experiments: []ExperimentSummary{whole, {Reason: "why"}}, Files: files}, "why"},
		"the first one says why": {Report{Experiments: []ExperimentSummary{{Reason: "why"}, whole, {Reason: "another"}}, Files: files}, "why"},
	} {
		if got := c.report.Incomplete(); got != c.want || c.report.Complete() != (c.want == "") {
			t.Errorf("%s: %q, complete %v", name, got, c.report.Complete())
		}
	}
}

func TestASupersededFileCountsNowhere(t *testing.T) {
	s := fetched(t)
	s.exec(`UPDATE files SET status = 'superseded' WHERE path = ?`, big)
	r := s.status(StatusOptions{})
	if _, listed := custodyByPath(r)[big]; listed || len(r.Files) != 2 {
		t.Fatalf("files %+v", r.Files)
	}
	if len(r.Superseded) != 1 || r.Superseded[0].Path.String() != big || r.Superseded[0].By.String() != "" || r.Counts()[CustodyVerified] != 2 {
		t.Fatalf("superseded %+v counts %v: listed apart, outside custody", r.Superseded, r.Counts())
	}
	if e := r.Experiments[0]; e.Declared != 2 || e.Complete {
		t.Fatalf("experiment %+v: 2 files held, 3 declared by the source", e)
	}
	s.exec(`UPDATE experiments SET expected_file_count = 2`)
	if r := s.status(StatusOptions{}); !r.Experiments[0].Complete {
		t.Fatalf("experiment %+v: a superseded file does not count for completeness", r.Experiments[0])
	}
}

func TestAStudyWithFewerFilesThanTheSourceDeclaredIsIncomplete(t *testing.T) {
	s := fetched(t)
	s.exec(`UPDATE experiments SET expected_file_count = 4`)
	if r := s.status(StatusOptions{}); r.Experiments[0].Complete || r.Complete() {
		t.Fatalf("experiment %+v", r.Experiments[0])
	}
}

func TestDaysWritesTheWindowAsTheConfigurationDoes(t *testing.T) {
	for d, want := range map[time.Duration]string{window: "90d", 24 * time.Hour: "1d", 36 * time.Hour: "36h0m0s", 50 * time.Hour: "2d", time.Hour: "1h0m0s"} {
		if got := Days(d); got != want {
			t.Errorf("Days(%s) = %s, want %s", d, got, want)
		}
	}
}

func TestASupersededFileNamesTheFileThatSupersededIt(t *testing.T) {
	s := fetched(t)
	var id, sample, url string
	if err := s.query(`SELECT id, sample_id, url FROM files WHERE path = ?`, big).Scan(&id, &sample, &url); err != nil {
		t.Fatal(err)
	}
	s.exec(`UPDATE files SET status = 'superseded' WHERE id = ?`, id)
	s.exec(`INSERT INTO files (id, sample_id, origin, url, path, supersedes, status, created_at, updated_at)
		VALUES ('n1', ?, 'fetched', ?, 'ena/PRJEB0001/abcd0123/x', ?, 'pending', 'now', 'now')`, sample, url, id)
	r := s.status(StatusOptions{})
	if len(r.Superseded) != 1 || r.Superseded[0].By.String() != "ena/PRJEB0001/abcd0123/x" {
		t.Fatalf("superseded %+v", r.Superseded)
	}
	if f := custodyByPath(r)["ena/PRJEB0001/abcd0123/x"]; f.Custody != CustodyUnverified {
		t.Fatalf("the new file %+v: under custody, not yet downloaded", f)
	}
}
