package fetch

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/internal/enafake"
	"github.com/colligo-go/colligo/internal/store"
	"github.com/colligo-go/colligo/internal/upstream"
	"github.com/colligo-go/colligo/internal/verifier"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
	"github.com/colligo-go/colligo/source"
	"github.com/colligo-go/colligo/source/gencode"
)

func (s *study) fetched(accession string) Result {
	s.t.Helper()
	res, err := s.run(s.enaRequest(accession))
	if err != nil {
		s.t.Fatal(err)
	}
	return res
}

func (s *study) openRows() []string {
	s.t.Helper()
	st, err := store.Open(s.t.Context(), s.db, store.WithStudy("test", "public"))
	if err != nil {
		s.t.Fatal(err)
	}
	defer st.Close()
	found, err := st.OpenDiscrepancies(s.t.Context())
	if err != nil {
		s.t.Fatal(err)
	}
	var out []string
	for _, d := range found {
		out = append(out, strings.TrimSpace(d.Field+" "+d.Declared+" "+d.Observed)+" "+string(d.Severity))
	}
	return out
}

func (s *study) sourceStatus(run string) string {
	s.t.Helper()
	var status string
	if err := s.query(`SELECT coalesce(source_status, 'none') FROM samples WHERE accession = ?`, run).Scan(&status); err != nil {
		s.t.Fatal(err)
	}
	return status
}

func listOutOfReach(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusServiceUnavailable)
}

func TestARunThatVanishedKeepsEveryFetchIncomplete(t *testing.T) {
	const removed = "source_set_removed  ena/PRJEB0001/" + single + " blocking"
	for name, c := range map[string]struct {
		vanish func(*study)
		word   string
		reason string
		column string
		also   []string
	}{
		"withdrawn": {
			vanish: func(s *study) { s.ena.Withdraw("SRR0000002", "suppressed") },
			word:   "suppressed",
			reason: "the archive withdrew it (suppressed)",
			column: "suppressed",
			also:   []string{"source_status public suppressed blocking"},
		},
		"in no list": {
			vanish: func(s *study) { s.ena.Withdraw("SRR0000002", "") },
			reason: "no archive says that it withdrew it",
			column: "none",
		},
		"listed under another study": {
			vanish: func(s *study) { s.ena.RemoveRun("PRJEB0001", "SRR0000002") },
			reason: "no archive says that it withdrew it",
			column: "none",
		},
		"list out of reach": {
			vanish: func(s *study) { s.ena.Withdraw("SRR0000002", "suppressed"); s.ena.ServeRunMembers(listOutOfReach) },
			reason: "the archive may have withdrawn it, and could not be asked: source ena: ",
			column: "public",
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newStudy(t)
			s.pairedAndSingle()
			if res := s.fetched("PRJEB0001"); !res.Complete || len(res.Unlisted)+len(res.Undeclared) != 0 {
				t.Fatalf("complete %v, unlisted %+v, not declared %v", res.Complete, res.Unlisted, res.Undeclared)
			}
			c.vanish(s)
			var rows []string
			for i := range 3 {
				res := s.fetched("PRJEB0001")
				if res.Complete || res.ExitCode(false) != verifier.ExitIncomplete || res.ExitCode(true) != verifier.ExitOK {
					t.Fatalf("fetch %d: complete %v exit %d", i, res.Complete, res.ExitCode(false))
				}
				if len(res.Unlisted) != 1 || res.Unlisted[0].Accession != "SRR0000002" || res.Unlisted[0].Status != c.word || !strings.HasPrefix(res.Unlisted[0].Reason, "the source no longer lists it: "+c.reason) {
					t.Fatalf("fetch %d: unlisted %+v", i, res.Unlisted)
				}
				if len(res.Undeclared) != 0 || len(res.Files) != 2 || (res.SetChanged != nil) != (i == 0) {
					t.Fatalf("fetch %d: not declared %v, %d files, set %+v", i, res.Undeclared, len(res.Files), res.SetChanged)
				}
				open := s.openRows()
				if i > 0 && !slices.Equal(open, rows) {
					t.Fatalf("fetch %d: open %q, before it %q", i, open, rows)
				}
				rows = open
			}
			want := append([]string{removed, "source_accession_unlisted SRR0000002 SRR0000002: the source no longer lists it: " + c.reason + " blocking"}, c.also...)
			if len(rows) != len(want) || rows[0] != want[0] || !strings.HasPrefix(rows[1], strings.TrimSuffix(want[1], " blocking")) || !slices.Equal(rows[2:], want[2:]) {
				t.Errorf("open\n%s\nwant\n%s", strings.Join(rows, "\n"), strings.Join(want, "\n"))
			}
			if got := s.sourceStatus("SRR0000002"); got != c.column {
				t.Errorf("source_status %s, want %s", got, c.column)
			}
			if n := len(discrepancies(t, s)); n != len(want) {
				t.Errorf("%d rows after three fetches that found the same", n)
			}
		})
	}
}

func TestAStudyWhoseOnlyRunVanishedIsNotAFailureOfTheSource(t *testing.T) {
	for _, accession := range []string{"SRR0000003", "PRJEB0003"} {
		t.Run(accession, func(t *testing.T) {
			s := newStudy(t)
			file := enafake.File{Base: "SRR0000003.fastq.gz", Data: enafake.Gzip(t, enafake.FASTQ("SRR0000003", 20, 60, 'G'))}
			s.ena.AddRun("PRJEB0003", "SRR0000003", "SINGLE", file)
			s.fetched(accession)
			s.ena.Withdraw("SRR0000003", "suppressed")
			var kept int
			for range 2 {
				res := s.fetched(accession)
				if res.Complete || res.ExitCode(false) != verifier.ExitIncomplete || res.ExitCode(true) != verifier.ExitOK || res.Experiment != accession || len(res.Files) != 0 {
					t.Fatalf("complete %v exit %d %+v", res.Complete, res.ExitCode(false), res)
				}
				if len(res.Unlisted) != 1 || res.Unlisted[0].Status != "suppressed" {
					t.Fatalf("unlisted %+v", res.Unlisted)
				}
				before := kept
				if err := s.query(`SELECT count(*) FROM raw_responses WHERE accession = ?`, accession).Scan(&kept); err != nil || kept < before+3 {
					t.Fatalf("%d answers kept (%v): what the archives said is the evidence", kept, err)
				}
			}
			var expected int
			if err := s.query(`SELECT expected_file_count FROM experiments`).Scan(&expected); err != nil || expected != 0 {
				t.Fatalf("%d files declared (%v)", expected, err)
			}
			if got := s.openRows(); len(got) != 3 || s.sourceStatus("SRR0000003") != "suppressed" {
				t.Fatalf("open %q", got)
			}
			s.ena.AddRun("PRJEB0003", "SRR0000003", "SINGLE", file)
			if res := s.fetched(accession); res.Complete || res.SetChanged == nil || len(res.Unlisted) != 0 || len(res.Files) != 1 {
				t.Fatalf("the run is listed again: %+v", res)
			}
			if res := s.fetched(accession); !res.Complete || len(s.openRows()) != 0 || s.sourceStatus("SRR0000003") != "public" {
				t.Fatalf("complete %v, open %q", res.Complete, s.openRows())
			}
		})
	}
}

func TestAnAccessionTheStudyNeverHeldIsAFailureThatSaysWhy(t *testing.T) {
	s := newStudy(t)
	s.pairedAndSingle()
	s.ena.Withdraw("SRR0000002", "suppressed")
	for accession, why := range map[string]string{"SRR0000002": "the archive withdrew it (suppressed)", "SRR0000009": "no archive says that it withdrew it"} {
		_, err := s.run(s.enaRequest(accession))
		var failed *SourceFailedError
		var absent *upstream.NotListedError
		if !errors.As(err, &failed) || !errors.As(err, &absent) || !strings.Contains(err.Error(), why) {
			t.Errorf("%s: %v", accession, err)
		}
	}
	var experiments, answers int
	if err := s.query(`SELECT (SELECT count(*) FROM experiments), (SELECT count(*) FROM raw_responses)`).Scan(&experiments, &answers); err != nil || experiments != 0 || answers < 4 {
		t.Errorf("%d experiments, %d answers kept (%v)", experiments, answers, err)
	}
}

func words(res Result) string {
	var out []string
	for _, u := range res.Unlisted {
		out = append(out, u.Accession+" "+u.Status+" "+strings.TrimPrefix(u.Reason, "the source no longer lists it: "))
	}
	return strings.Join(out, "\n")
}

func (s *study) single(run string) {
	s.ena.AddRun("PRJEB0001", run, "SINGLE", enafake.File{Base: run + ".fastq.gz", Data: enafake.Gzip(s.t, enafake.FASTQ(run, 30, 70, 'T'))})
}

func TestTheWordOfAWithdrawnRunIsKeptWhenTheArchiveIsOutOfReach(t *testing.T) {
	s := newStudy(t)
	s.pairedAndSingle()
	s.single("SRR0000003")
	s.fetched("PRJEB0001")
	s.ena.Withdraw("SRR0000002", "suppressed")
	s.ena.Withdraw("SRR0000003", "unpublished")
	const said = "SRR0000002 suppressed the archive withdrew it (suppressed)\nSRR0000003 unpublished the archive withdrew it (unpublished)"
	if got := words(s.fetched("PRJEB0001")); got != said {
		t.Fatalf("the archive answers:\n%s", got)
	}
	known := s.openRows()
	s.ena.ServeRunMembers(listOutOfReach)
	if got := words(s.fetched("PRJEB0001")); got != said {
		t.Errorf("the archive is out of reach:\n%s", got)
	}
	if got := s.openRows(); !slices.Equal(got, known) || s.sourceStatus("SRR0000002") != "suppressed" || s.sourceStatus("SRR0000003") != "unpublished" {
		t.Errorf("open %q, before %q", got, known)
	}
	s.ena.ServeRunMembers(nil)
	s.ena.Withdraw("SRR0000002", "live")
	const taken = "SRR0000002  no archive says that it withdrew it\nSRR0000003 unpublished the archive withdrew it (unpublished)"
	if got := words(s.fetched("PRJEB0001")); got != taken || s.sourceStatus("SRR0000002") != "none" {
		t.Errorf("the archive takes its word back:\n%s\nsource_status %s", got, s.sourceStatus("SRR0000002"))
	}
}

func TestAnArchiveThatStopsHalfwayTakesNoWordFromAnyRun(t *testing.T) {
	s := newStudy(t)
	s.single("DRR0000009")
	s.single("DRR0000001")
	s.single("DRR0000010")
	s.single("DRR0000002")
	s.fetched("PRJEB0001")
	s.ena.Withdraw("DRR0000009", "suppressed")
	s.fetched("PRJEB0001")
	s.ena.Withdraw("DRR0000001", "unpublished")
	s.ena.Withdraw("DRR0000010", "suppressed")
	s.ena.AnswerAtDDBJ("DRR0000009", http.StatusServiceUnavailable)
	res := s.fetched("PRJEB0001")
	want := "DRR0000001 unpublished the archive withdrew it (unpublished)\n" +
		"DRR0000009 suppressed the archive withdrew it (suppressed)\n" +
		"DRR0000010  the archive may have withdrawn it, and could not be asked: "
	if got := words(res); !strings.HasPrefix(got, want) {
		t.Errorf("unlisted\n%s\nwant\n%s", got, want)
	}
	if got := s.sourceStatus("DRR0000001") + " " + s.sourceStatus("DRR0000009") + " " + s.sourceStatus("DRR0000010"); got != "unpublished suppressed public" {
		t.Errorf("source_status %s", got)
	}
}

func TestAFileThatARunNoLongerDeclaresKeepsEveryFetchIncomplete(t *testing.T) {
	s := newStudy(t)
	s.pairedAndSingle()
	s.fetched("PRJEB0001")
	s.ena.Publish("SRR0000001", enafake.File{Base: "SRR0000001_1.fastq.gz", Data: enafake.Gzip(t, enafake.FASTQ("SRR0000001", 40, 50, 'A'))})
	for i := range 2 {
		res := s.fetched("PRJEB0001")
		if res.Complete || len(res.Unlisted) != 0 || len(res.Undeclared) != 1 || res.Undeclared[0].String() != "ena/PRJEB0001/SRR0000001_2.fastq.gz" || (res.SetChanged != nil) != (i == 0) {
			t.Fatalf("fetch %d: complete %v, not declared %v, set %+v", i, res.Complete, res.Undeclared, res.SetChanged)
		}
	}
}

func TestAskingForFewerFilesOfAReleaseIsNotAFileTheSourceDropped(t *testing.T) {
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
	asking := func(kinds ...string) Result {
		t.Helper()
		res, err := s.run(Request{Source: gencode.New(gencode.WithTransport(s.net), gencode.WithBaseURL(base), gencode.WithAssets(kinds...)), Accession: "44", Classification: "public"})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	asking(gencode.KindGTF, gencode.KindTranscripts)
	for i := range 2 {
		if res := asking(gencode.KindGTF); len(res.Files) != 1 || len(res.Undeclared) != 0 || (res.SetChanged != nil) != (i == 0) {
			t.Fatalf("fetch %d: %d files, not declared %v, set %+v", i, len(res.Files), res.Undeclared, res.SetChanged)
		}
	}
}

func TestARunWithoutFilesThatVanishedIsNamedToo(t *testing.T) {
	s := newStudy(t)
	s.pairedAndSingle()
	s.ena.AddRun("PRJEB0001", "ERR0000009", "SINGLE")
	s.fetched("PRJEB0001")
	s.ena.Withdraw("ERR0000009", "suppressed")
	res := s.fetched("PRJEB0001")
	if res.Complete || len(res.Empty) != 0 || len(res.Unlisted) != 1 || res.Unlisted[0].Accession != "ERR0000009" || res.SetChanged != nil {
		t.Fatalf("complete %v, empty %v, unlisted %+v, set %+v", res.Complete, res.Empty, res.Unlisted, res.SetChanged)
	}
}

type silent struct{ source.Source }

func (s silent) Fetch(ctx context.Context, accession string) (source.Fetched, error) {
	fetched, err := s.Source.Fetch(ctx, accession)
	var absent *model.NotFoundError
	if errors.As(err, &absent) {
		return source.Fetched{}, err
	}
	return fetched, err
}

func TestAnAccessionThatIsGoneIsStillItsExperimentWhenTheAdapterSaysNothingOfIt(t *testing.T) {
	s := newStudy(t)
	s.pairedAndSingle()
	s.fetched("PRJEB0001")
	s.ena.Withdraw("SRR0000001", "suppressed")
	s.ena.Withdraw("SRR0000002", "suppressed")
	req := s.enaRequest("PRJEB0001")
	req.Source = silent{req.Source}
	res, err := s.run(req)
	if err != nil || res.Experiment != "PRJEB0001" || len(res.Unlisted) != 2 || res.ExitCode(false) != verifier.ExitIncomplete {
		t.Fatalf("%v: %+v", err, res)
	}
	if open := s.openRows(); !slices.ContainsFunc(open, func(row string) bool {
		return strings.HasPrefix(row, "source_accession_unlisted SRR0000001 ")
	}) {
		t.Errorf("open %q", open)
	}
}
