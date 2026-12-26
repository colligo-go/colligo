package store

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
)

func TestTheSetHashIsOfTheSetNotOfTheOrder(t *testing.T) {
	a := SetHash([]FileID{"b", "a", "c"})
	if a != SetHash([]FileID{"c", "b", "a", "a"}) || len(a) != 64 {
		t.Fatalf("order or a repeated identity changed the hash: %s", a)
	}
	if a == SetHash([]FileID{"a", "b"}) || a == SetHash([]FileID{"a", "b", "c", "d"}) {
		t.Fatal("a file removed or added left the hash unchanged")
	}
	if SetHash([]FileID{"ab", "c"}) == SetHash([]FileID{"a", "bc"}) {
		t.Fatal("identities run together")
	}
}

type declaring struct {
	t   *testing.T
	s   *Store
	run *Run
}

func newDeclaring(t *testing.T, opts ...Option) declaring {
	t.Helper()
	s, run := runOn(t, freshName(t), opts...)
	ctx := context.Background()
	for _, err := range []error{
		run.SaveSource(ctx, Source{ID: "ena", Classification: "public"}),
		run.SaveExperiment(ctx, Experiment{ID: "PRJ1", Source: "ena", Type: "unknown"}),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	return declaring{t: t, s: s, run: run}
}

func (d declaring) file(run string) File {
	d.t.Helper()
	url, err := secret.NewEndpoint("https://ftp.sra.ebi.ac.uk/vol1/fastq/" + run + ".fastq.gz")
	if err != nil {
		d.t.Fatal(err)
	}
	return File{Sample: SampleIDFor("PRJ1", run), URL: url, Name: d.s.root.Join(secret.NewName("PRJ1/" + run + ".fastq.gz"))}
}

func (d declaring) set(runs ...string) SetChange {
	d.t.Helper()
	return d.setWithout(nil, runs...)
}

func (d declaring) setWithout(left []LeftOut, runs ...string) SetChange {
	d.t.Helper()
	var members []SetMember
	for _, run := range runs {
		f := d.file(run)
		members = append(members, SetMember{Identity: IdentityFor(f.Sample, f.URL), Sample: f.Sample, Label: secret.NewName(run)})
	}
	change, err := d.run.SaveSourceSet(context.Background(), "PRJ1", members, left)
	if err != nil {
		d.t.Fatal(err)
	}
	return change
}

func (d declaring) hold(status string, runs ...string) {
	d.t.Helper()
	ctx := context.Background()
	for _, run := range runs {
		if err := d.run.SaveSample(ctx, Sample{Experiment: "PRJ1", Accession: run, Role: "run", SourceStatus: "public"}); err != nil {
			d.t.Fatal(err)
		}
		if err := saved(d.run.SaveFile(ctx, d.file(run))); err != nil {
			d.t.Fatal(err)
		}
		if _, err := d.s.db.Exec(`UPDATE files SET status = ? WHERE id = ?`, status, string(d.file(run).ID())); err != nil {
			d.t.Fatal(err)
		}
	}
}

func (d declaring) open() []string {
	d.t.Helper()
	found, err := d.s.OpenDiscrepancies(context.Background())
	if err != nil {
		d.t.Fatal(err)
	}
	var out []string
	for _, f := range found {
		severity := model.Blocking
		if strings.HasSuffix(f.Field, "_left_out") {
			severity = model.Advisory
		}
		if f.Severity != severity || f.Experiment != "PRJ1" {
			d.t.Errorf("%+v is not a %s row of the experiment", f, severity)
		}
		out = append(out, strings.TrimSpace(f.Field+" "+f.Declared+" "+f.Observed))
	}
	return out
}

func names(files []secret.Name) string {
	var out []string
	for _, f := range files {
		out = append(out, f.String())
	}
	return strings.Join(out, " ")
}

func (d declaring) expect(when string, change SetChange, changed bool, added, removed, undeclared string, open ...string) {
	d.t.Helper()
	var held []secret.Name
	for _, f := range change.Undeclared {
		held = append(held, f.Path)
	}
	if change.Changed != changed || names(change.Added) != added || names(change.Removed) != removed || names(held) != undeclared {
		d.t.Errorf("%s: changed %v, added %q, removed %q, not declared %q", when, change.Changed, names(change.Added), names(change.Removed), names(held))
	}
	if got := d.open(); !slices.Equal(got, open) {
		d.t.Errorf("%s: open %q, want %q", when, got, open)
	}
}

func TestAFileTheSourceDroppedStaysOpenOnceUntilItIsDeclaredAgain(t *testing.T) {
	d := newDeclaring(t)
	const two, three = "source_set_removed  PRJ1/SRR2.fastq.gz", "source_set_removed  PRJ1/SRR3.fastq.gz"
	first := d.set("SRR1", "SRR2", "SRR3")
	d.expect("the first fetch", first, false, "", "", "")
	d.hold("done", "SRR1", "SRR2", "SRR3")
	d.expect("SRR2 is dropped", d.set("SRR1", "SRR3"), true, "", "PRJ1/SRR2.fastq.gz", "PRJ1/SRR2.fastq.gz", two)
	d.expect("SRR2 is still dropped", d.set("SRR1", "SRR3"), false, "", "", "PRJ1/SRR2.fastq.gz", two)
	d.expect("SRR3 is dropped too", d.set("SRR1"), true, "", "PRJ1/SRR3.fastq.gz", "PRJ1/SRR2.fastq.gz PRJ1/SRR3.fastq.gz", two, three)
	back := d.set("SRR1", "SRR2")
	d.expect("SRR2 is declared again", back, true, "", "", "PRJ1/SRR3.fastq.gz", three, "source_set_changed "+back.Current+" "+back.Previous)
	d.expect("nothing changed", d.set("SRR1", "SRR2"), false, "", "", "PRJ1/SRR3.fastq.gz", three)
	d.expect("SRR3 is declared again", d.set("SRR1", "SRR2", "SRR3"), true, "", "", "", "source_set_changed "+first.Current+" "+back.Current)
	d.expect("the set of the first fetch", d.set("SRR1", "SRR2", "SRR3"), false, "", "", "")
	var rows int
	if err := d.s.db.QueryRow(`SELECT count(*) FROM discrepancies`).Scan(&rows); err != nil || rows != 4 {
		t.Errorf("%d rows (%v): a fetch that finds the same writes none", rows, err)
	}
}

func TestAnAddedFileIsOpenUntilTheStudyHoldsIt(t *testing.T) {
	d := newDeclaring(t)
	d.set("SRR1")
	d.hold("done", "SRR1")
	d.expect("SRR2 is new", d.set("SRR1", "SRR2"), true, "SRR2", "", "", "source_set_added SRR2")
	d.expect("the fetch that found it was killed before it recorded the file", d.set("SRR1", "SRR2"), true, "SRR2", "", "", "source_set_added SRR2")
	d.hold("pending", "SRR2")
	d.expect("the study holds it", d.set("SRR1", "SRR2"), false, "", "", "")
}

func TestAFetchKilledBeforeItRecordedItsFilesFindsNoneAddedAfterIt(t *testing.T) {
	d := newDeclaring(t)
	d.set("SRR1", "SRR2")
	d.hold("pending", "SRR1")
	d.expect("the fetch after it", d.set("SRR1", "SRR2"), false, "", "", "")
}

func TestARowAnEarlierVersionRepeatedIsLeftOpenOnce(t *testing.T) {
	d := newDeclaring(t)
	d.set("SRR1", "SRR2")
	d.hold("done", "SRR1", "SRR2")
	d.set("SRR1")
	if _, err := d.s.db.Exec(`INSERT INTO discrepancies (run_id, experiment_id, file_id, field, declared, observed, severity, created_at)
		SELECT run_id, experiment_id, file_id, field, declared, observed, severity, created_at FROM discrepancies`); err != nil {
		t.Fatal(err)
	}
	d.expect("the same set", d.set("SRR1"), false, "", "", "PRJ1/SRR2.fastq.gz", "source_set_removed  PRJ1/SRR2.fastq.gz")
}

func TestWhatTheConfigurationLeavesOutIsNoDifferenceOfTheSource(t *testing.T) {
	d := newDeclaring(t)
	left := func(reason string, runs ...string) (out []LeftOut) {
		for _, run := range runs {
			out = append(out, LeftOut{Run: run, Reason: reason})
		}
		return out
	}
	const two, three = "run_left_out SRR2 why", "run_left_out SRR3 why"
	d.expect("SRR3 is left out of the first fetch", d.setWithout(left("why", "SRR3"), "SRR1", "SRR2"), false, "", "", "", three)
	d.hold("done", "SRR1", "SRR2")
	d.expect("SRR2 is left out after its download", d.setWithout(left("why", "SRR3", "SRR2"), "SRR1"), false, "", "", "", three, two)
	kept := d.setWithout(left("why", "SRR2", "SRR3"), "SRR1")
	d.expect("the same again", kept, false, "", "", "", three, two)
	if kept.Current != SetHash([]FileID{IdentityFor(d.file("SRR1").Sample, d.file("SRR1").URL)}) {
		t.Error("the hash is not the one of the files that the study goes with")
	}
	d.expect("the source adds SRR4 meanwhile", d.setWithout(left("why", "SRR2", "SRR3"), "SRR1", "SRR4"), true, "SRR4", "", "", "source_set_added SRR4", three, two)
	d.hold("done", "SRR4")
	d.expect("SRR3 is back, and the study never held it", d.setWithout(left("why", "SRR2"), "SRR1", "SRR3", "SRR4"), false, "", "", "", two)
	d.hold("done", "SRR3")
	d.expect("the source adds SRR5 as SRR2 is back", d.set("SRR1", "SRR2", "SRR3", "SRR4", "SRR5"), true, "SRR5", "", "", "source_set_added SRR5")
	d.hold("done", "SRR5")
	d.expect("nothing is left out", d.set("SRR1", "SRR2", "SRR3", "SRR4", "SRR5"), false, "", "", "")
	d.expect("SRR2 vanished", d.set("SRR1", "SRR3", "SRR4", "SRR5"), true, "", "PRJ1/SRR2.fastq.gz", "PRJ1/SRR2.fastq.gz", "source_set_removed  PRJ1/SRR2.fastq.gz")
	d.expect("SRR2 is left out for it", d.setWithout(left("why", "SRR2"), "SRR1", "SRR3", "SRR4", "SRR5"), false, "", "", "", two)
	d.expect("the reason is another", d.setWithout(left("another", "SRR2"), "SRR1", "SRR3", "SRR4", "SRR5"), false, "", "", "", "run_left_out SRR2 another")
	d.expect("SRR5 vanished as SRR4 is left out", d.setWithout(left("why", "SRR2", "SRR4"), "SRR1", "SRR3"), true, "", "PRJ1/SRR5.fastq.gz", "PRJ1/SRR5.fastq.gz", "source_set_removed  PRJ1/SRR5.fastq.gz", two, "run_left_out SRR4 why")
	d.expect("SRR2 is back, and the source still does not list it", d.setWithout(left("why", "SRR4"), "SRR1", "SRR3"), false, "", "", "PRJ1/SRR2.fastq.gz PRJ1/SRR5.fastq.gz", "source_set_removed  PRJ1/SRR5.fastq.gz", "source_set_removed  PRJ1/SRR2.fastq.gz", "run_left_out SRR4 why")
}

func TestAFileTheSourceDroppedCanBeLeftOutByItsName(t *testing.T) {
	d := newDeclaring(t)
	d.set("SRR1", "SRR2")
	d.hold("done", "SRR1", "SRR2")
	d.set("SRR1")
	left := []LeftOut{{File: secret.NewName("SRR2.fastq.gz"), Reason: "why"}, {File: secret.NewName("SRR9.fastq.gz"), Reason: "never held"}}
	for _, when := range []string{"SRR2.fastq.gz is left out", "the same again"} {
		d.expect(when, d.setWithout(left, "SRR1"), false, "", "", "", "file_left_out SRR2.fastq.gz why", "file_left_out SRR9.fastq.gz never held")
	}
	var file string
	if err := d.s.db.QueryRow(`SELECT file_id FROM discrepancies WHERE resolved = 0 AND field = 'file_left_out' AND declared = 'SRR2.fastq.gz'`).Scan(&file); err != nil || file != string(d.file("SRR2").ID()) {
		t.Errorf("the row is of the file %q (%v)", file, err)
	}
	d.expect("it is in the study again, and the source did not change", d.set("SRR1"), false, "", "", "PRJ1/SRR2.fastq.gz", "source_set_removed  PRJ1/SRR2.fastq.gz")
	d.set()
	both := d.setWithout(left[:1], "SRR1")
	d.expect("the source declares SRR1 again while SRR2.fastq.gz is left out", both, true, "", "", "", "source_set_changed "+both.Current+" "+both.Previous, "file_left_out SRR2.fastq.gz why")
}

func TestTheStudyKnowsWhatItGoesWithout(t *testing.T) {
	d := newDeclaring(t)
	ctx := context.Background()
	d.set("SRR1", "SRR2", "SRR3")
	d.hold("done", "SRR1", "SRR2", "SRR3")
	mine := Sample{Experiment: "PRJ1", Accession: "SRR2", Role: "run"}
	if _, err := d.run.DeclareAdopted(ctx, Experiment{ID: "PRJ1", Source: "ena", Type: "unknown"}, []Sample{mine}, []AdoptedFile{{Sample: mine.ID(), Name: d.s.root.Join(secret.NewName("mine/SRR2.fastq.gz"))}}); err != nil {
		t.Fatal(err)
	}
	if err := d.run.SaveExperiment(ctx, Experiment{ID: "PRJ2", Source: "ena", Type: "unknown"}); err != nil {
		t.Fatal(err)
	}
	other := Sample{Experiment: "PRJ2", Accession: "SRR2", Role: "run"}
	url, err := secret.NewEndpoint("https://ftp.sra.ebi.ac.uk/vol1/fastq/SRR2.fastq.gz")
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(d.run.SaveSample(ctx, other), saved(d.run.SaveFile(ctx, File{Sample: other.ID(), URL: url, Name: d.s.root.Join(secret.NewName("PRJ2/SRR2.fastq.gz"))}))); err != nil {
		t.Fatal(err)
	}
	expect := func(when string, want []LeftOut, without ...string) {
		t.Helper()
		files, err := d.s.Files(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, f := range files {
			if f.LeftOut {
				got = append(got, f.Path.String())
			}
		}
		experiments, err := d.s.Experiments(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(files) != 5 || !slices.Equal(got, without) || !slices.Equal(experiments[0].LeftOut, want) || experiments[1].LeftOut != nil {
			t.Errorf("%s: %d files, %q out of the study, %+v", when, len(files), got, experiments)
		}
	}
	expect("nothing is left out", nil)
	left := []LeftOut{{Run: "SRR2", Reason: "why"}, {File: secret.NewName("SRR3.fastq.gz"), Reason: "why not"}, {File: secret.NewName("SRR9.fastq.gz"), Reason: "never held"}}
	d.setWithout(left, "SRR1")
	expect("a run and two files are", left, "PRJ1/SRR2.fastq.gz", "PRJ1/SRR3.fastq.gz")
	d.set("SRR1", "SRR2", "SRR3")
	expect("they are back", nil)
}

func TestARunLeftOutIsNotCondemnedByItsWithdrawal(t *testing.T) {
	d := newDeclaring(t)
	ctx := context.Background()
	d.set("SRR1", "SRR2")
	d.hold("done", "SRR1", "SRR2")
	mine := Sample{Experiment: "PRJ1", Accession: "SRR2", Role: "run"}
	if _, err := d.run.DeclareAdopted(ctx, Experiment{ID: "PRJ1", Source: "ena", Type: "unknown"}, []Sample{mine}, []AdoptedFile{{Sample: mine.ID(), Name: d.s.root.Join(secret.NewName("mine/SRR2.fastq.gz"))}}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.s.db.Exec(`UPDATE files SET status = 'adopted' WHERE origin = 'adopted'`); err != nil {
		t.Fatal(err)
	}
	withdrawn := UnlistedRun{Accession: "SRR2", Reason: "withdrawn", Status: "suppressed"}
	condemned := []string{"source_set_removed  PRJ1/SRR2.fastq.gz", "source_accession_unlisted SRR2 SRR2: withdrawn", "source_status public suppressed", "source_status public suppressed"}
	for _, when := range []string{"withdrawn", "in the study again"} {
		d.set("SRR1")
		d.unlisted(withdrawn)
		if got := d.open(); !slices.Equal(got, condemned) {
			t.Errorf("%s: open %q", when, got)
		}
		d.setWithout([]LeftOut{{Run: "SRR2", Reason: "why"}}, "SRR1")
		d.unlisted()
		if got := d.open(); !slices.Equal(got, []string{"run_left_out SRR2 why"}) {
			t.Errorf("left out, and an adopted copy of it kept: open %q", got)
		}
	}
	if err := d.run.SaveExperiment(ctx, Experiment{ID: "PRJ2", Source: "ena", Type: "unknown"}); err != nil {
		t.Fatal(err)
	}
	if err := d.run.SaveSample(ctx, Sample{Experiment: "PRJ2", Accession: "SRR2", Role: "run", SourceStatus: "suppressed"}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.s.db.Exec(`INSERT INTO files (id, sample_id, origin, path, status, created_at, updated_at) VALUES ('other', ?, 'fetched', 'PRJ2/SRR2', 'done', 'now', 'now')`, string(SampleIDFor("PRJ2", "SRR2"))); err != nil {
		t.Fatal(err)
	}
	if err := d.run.SaveUnlistedRuns(ctx, "PRJ2", nil); err != nil {
		t.Fatal(err)
	}
	found, err := d.s.OpenDiscrepancies(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(found) != 2 || found[0].File != "other" || found[0].Field != "source_status" {
		t.Errorf("the study PRJ2 does not leave SRR2 out, and what is open is %+v", found)
	}
}

func (d declaring) unlisted(runs ...UnlistedRun) {
	d.t.Helper()
	if err := d.run.SaveUnlistedRuns(context.Background(), "PRJ1", runs); err != nil {
		d.t.Fatal(err)
	}
}

func (d declaring) statuses() string {
	d.t.Helper()
	held, err := d.run.RunsHeld(context.Background(), "PRJ1")
	if err != nil {
		d.t.Fatal(err)
	}
	var out []string
	for _, s := range held {
		out = append(out, fmt.Sprintf("%s=%s", s.Accession, s.SourceStatus))
	}
	return strings.Join(out, " ")
}

func TestARunTheSourceListsNoMoreIsOpenOnceWithWhatIsKnownOfIt(t *testing.T) {
	d := newDeclaring(t)
	d.hold("done", "SRR2", "SRR1", "SRR3")
	d.hold("pending", "SRR4")
	expect := func(when, statuses string, open ...string) {
		t.Helper()
		if got := d.statuses(); got != statuses {
			t.Errorf("%s: the runs are %q, want %q", when, got, statuses)
		}
		if got := d.open(); !slices.Equal(got, open) {
			t.Errorf("%s: open\n%s\nwant\n%s", when, strings.Join(got, "\n"), strings.Join(open, "\n"))
		}
	}
	const unasked, withdrawn = "source_accession_unlisted SRR2 SRR2: not asked", "source_accession_unlisted SRR2 SRR2: withdrawn"
	expect("every run is listed", "SRR2=public SRR1=public SRR3=public SRR4=public")
	d.unlisted(UnlistedRun{Accession: "SRR2", Reason: "not asked", Unconfirmed: true})
	expect("the archive did not answer", "SRR2=public SRR1=public SRR3=public SRR4=public", unasked)
	d.unlisted(UnlistedRun{Accession: "SRR2", Reason: "withdrawn", Status: "suppressed"}, UnlistedRun{Accession: "SRR4", Reason: "withdrawn", Status: "suppressed"})
	const four = "source_accession_unlisted SRR4 SRR4: withdrawn"
	expect("two runs are withdrawn, and the file of one was never downloaded", "SRR2=suppressed SRR1=public SRR3=public SRR4=suppressed", withdrawn, four, "source_status public suppressed")
	rows := func() (n int) {
		if err := d.s.db.QueryRow(`SELECT count(*) FROM discrepancies`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := rows()
	d.unlisted(UnlistedRun{Accession: "SRR2", Reason: "withdrawn", Status: "suppressed", Unconfirmed: true}, UnlistedRun{Accession: "SRR4", Reason: "withdrawn", Status: "suppressed"})
	expect("the same again", "SRR2=suppressed SRR1=public SRR3=public SRR4=suppressed", withdrawn, four, "source_status public suppressed")
	if after := rows(); after != before {
		t.Errorf("%d rows became %d with nothing new", before, after)
	}
	d.unlisted(UnlistedRun{Accession: "SRR2", Reason: "another failure", Unconfirmed: true}, UnlistedRun{Accession: "SRR4", Reason: "withdrawn", Status: "suppressed"})
	expect("the archive does not answer, so nothing new is known", "SRR2=suppressed SRR1=public SRR3=public SRR4=suppressed", withdrawn, four, "source_status public suppressed")
	d.unlisted(UnlistedRun{Accession: "SRR2", Reason: "in no list"})
	expect("the archive takes its word back", "SRR2= SRR1=public SRR3=public SRR4=suppressed", "source_accession_unlisted SRR2 SRR2: in no list")
	d.unlisted()
	expect("every run is listed again", "SRR2= SRR1=public SRR3=public SRR4=suppressed")
}

func TestTheTimeOfTheCheckIsTheOneOfAnAnswer(t *testing.T) {
	now := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	d := newDeclaring(t, WithClock(func() time.Time { return now }))
	d.hold("done", "SRR1")
	checked := func() (at string) {
		if err := d.s.db.QueryRow(`SELECT source_checked_at FROM samples`).Scan(&at); err != nil {
			t.Fatal(err)
		}
		return at
	}
	now = now.Add(time.Hour)
	d.unlisted(UnlistedRun{Accession: "SRR1", Unconfirmed: true})
	if at := checked(); at != "2030-01-01T00:00:00.000Z" {
		t.Errorf("the archive could not be asked, and the check is of %s", at)
	}
	d.unlisted(UnlistedRun{Accession: "SRR1", Status: "suppressed"})
	if at := checked(); at != "2030-01-01T01:00:00.000Z" {
		t.Errorf("the archive answered, and the check is of %s", at)
	}
}

func TestWhatIsOpenForAnExperimentIsNotClosedByAnother(t *testing.T) {
	d := newDeclaring(t)
	d.set("SRR1", "SRR2")
	d.hold("done", "SRR1", "SRR2")
	d.set("SRR1")
	d.unlisted(UnlistedRun{Accession: "SRR2", Reason: "withdrawn", Status: "suppressed"})
	before := d.open()
	ctx := context.Background()
	if err := d.run.SaveExperiment(ctx, Experiment{ID: "PRJ2", Source: "ena", Type: "unknown"}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.run.SaveSourceSet(ctx, "PRJ2", nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := d.run.SaveUnlistedRuns(ctx, "PRJ2", nil); err != nil {
		t.Fatal(err)
	}
	if after := d.open(); len(before) != 3 || !slices.Equal(after, before) {
		t.Errorf("open %q, and %q after the fetch of another experiment", before, after)
	}
}

func TestEveryFileOfARunThatIsNotPublicSaysSoWhateverTheFetchJudges(t *testing.T) {
	d := newDeclaring(t)
	d.hold("done", "SRR1", "SRR2")
	ctx := context.Background()
	if _, err := d.s.db.Exec(`INSERT INTO files (id, sample_id, origin, path, status, created_at, updated_at) VALUES
		('adopted', ?, 'adopted', 'mine/SRR1.fastq', 'adopted', 'now', 'now'), ('old', ?, 'fetched', 'PRJ1/old', 'superseded', 'now', 'now')`,
		string(SampleIDFor("PRJ1", "SRR1")), string(SampleIDFor("PRJ1", "SRR1"))); err != nil {
		t.Fatal(err)
	}
	of := func() []string {
		t.Helper()
		found, err := d.s.OpenDiscrepancies(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, f := range found {
			out = append(out, string(f.File)+" "+f.Field+" "+f.Observed)
		}
		slices.Sort(out)
		return out
	}
	status := func(word string) {
		t.Helper()
		if err := d.run.SaveSample(ctx, Sample{Experiment: "PRJ1", Accession: "SRR1", Role: "run", SourceStatus: word}); err != nil {
			t.Fatal(err)
		}
		d.unlisted()
	}
	own := string(d.file("SRR1").ID())
	status("Suppressed")
	want := []string{own + " source_status Suppressed", "adopted source_status Suppressed"}
	slices.Sort(want)
	if got := of(); !slices.Equal(got, want) {
		t.Errorf("open %q, want %q", got, want)
	}
	status("PUBLIC")
	if got := of(); len(got) != 0 {
		t.Errorf("open %q once the source says that the run is public", got)
	}
}

func TestOnlyWhatAFetchRecordedIsHeld(t *testing.T) {
	d := newDeclaring(t)
	ctx := context.Background()
	d.hold("done", "SRR1")
	adopted := Sample{Experiment: "PRJ1", Accession: "sample-7", Role: "run"}
	if _, err := d.run.DeclareAdopted(ctx, Experiment{ID: "PRJ1", Source: "ena", Type: "unknown"}, []Sample{adopted}, nil); err != nil {
		t.Fatal(err)
	}
	if err := d.run.SaveSample(ctx, Sample{Experiment: "PRJ1", Accession: "GENCODE 44", Role: "reference", SourceStatus: "public"}); err != nil {
		t.Fatal(err)
	}
	if got := d.statuses(); got != "SRR1=public GENCODE 44=public" {
		t.Errorf("held %q", got)
	}
	if held, err := d.run.RunsHeld(ctx, "PRJ2"); err != nil || len(held) != 0 {
		t.Errorf("held %v (%v) for an experiment the study does not have", held, err)
	}
}
