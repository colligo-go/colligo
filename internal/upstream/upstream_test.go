package upstream_test

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/internal/diagnoses"
	"github.com/colligo-go/colligo/internal/enafake"
	"github.com/colligo-go/colligo/internal/upstream"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
	"github.com/colligo-go/colligo/source"
	"github.com/colligo-go/colligo/source/ena"
	"github.com/colligo-go/colligo/transport"
)

const study = "PRJEB0001"

type network struct {
	transport.Transport
	asked []string
}

func (n *network) Get(ctx context.Context, endpoint secret.Endpoint, rng *transport.ByteRange) (*transport.Response, error) {
	n.asked = append(n.asked, endpoint.String())
	return n.Transport.Get(ctx, endpoint, rng)
}

func archives(t *testing.T, runs ...string) (*enafake.Server, *network, source.Source) {
	t.Helper()
	server := enafake.New(t)
	for _, run := range runs {
		server.AddRun(study, run, "SINGLE", enafake.File{Base: run + ".fastq.gz", Data: enafake.Gzip(t, enafake.FASTQ(run, 3, 20, 'A'))})
	}
	client, err := transport.New(ena.New().Hosts(),
		transport.WithHTTPClient(server.HTTPClient()),
		transport.WithRate("ebi.ac.uk", 100000),
		transport.WithRate("ncbi.nlm.nih.gov", 100000),
		transport.WithDefaultRate(100000),
		transport.WithMaxAttempts(1))
	if err != nil {
		t.Fatal(err)
	}
	net := &network{Transport: client}
	return server, net, ena.New(ena.WithTransport(net))
}

func statuses(samples []model.Sample) map[string]string {
	out := map[string]string{}
	for _, s := range samples {
		out[s.Accession] = s.SourceStatus
	}
	return out
}

func TestARunHeldThatTheSourceStillListsIsNotAskedAbout(t *testing.T) {
	_, net, src := archives(t, "SRR0000001", "SRR0000002")
	answer, err := upstream.Fetch(context.Background(), src, study, []string{"SRR0000002", "SRR0000001"})
	if err != nil {
		t.Fatal(err)
	}
	if len(net.asked) != 1 || len(answer.Missing) != 0 || len(answer.Withdrawn) != 0 {
		t.Fatalf("asked %v, missing %v, withdrawn %v", net.asked, answer.Missing, answer.Withdrawn)
	}
	samples, issues := answer.Declared()
	if want := map[string]string{"SRR0000001": "public", "SRR0000002": "public"}; !maps.Equal(statuses(samples), want) || len(issues) != 0 {
		t.Fatalf("samples %v, issues %v", statuses(samples), issues)
	}
}

func TestARunHeldThatTheArchiveWithdrewComesBackWithItsWord(t *testing.T) {
	server, _, src := archives(t, "SRR0000001", "SRR0000002")
	server.Withdraw("SRR0000002", "suppressed")
	answer, err := upstream.Fetch(context.Background(), src, study, []string{"SRR0000001", "SRR0000002", "SRR0000002"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(answer.Missing, []string{"SRR0000002"}) || answer.Withdrawn["SRR0000002"] != "suppressed" || answer.Unconfirmed != nil || answer.Absent != nil {
		t.Fatalf("%+v", answer)
	}
	if len(answer.Raw) < 3 {
		t.Fatalf("the answers of the archives are evidence and must be kept: %d", len(answer.Raw))
	}
	if len(answer.Samples) != 1 {
		t.Fatalf("what the source declares must stay as it came: %+v", answer.Samples)
	}
	samples, issues := answer.Declared()
	if want := map[string]string{"SRR0000001": "public", "SRR0000002": "suppressed"}; !maps.Equal(statuses(samples), want) || len(issues) != 0 {
		t.Fatalf("samples %v, issues %v", statuses(samples), issues)
	}
	if gone := samples[1]; gone.ID != "SRR0000002" || gone.ExperimentID != study || len(gone.Artifacts) != 0 {
		t.Fatalf("%+v", gone)
	}
}

func TestARunOfAnotherStudyIsMissingAndNotWithdrawn(t *testing.T) {
	server, _, src := archives(t, "SRR0000001")
	server.AddRun("PRJEB0002", "SRR0000009", "SINGLE")
	answer, err := upstream.Fetch(context.Background(), src, study, []string{"SRR0000009"})
	if err != nil {
		t.Fatal(err)
	}
	samples, issues := answer.Declared()
	if !slices.Equal(answer.Missing, []string{"SRR0000009"}) || len(answer.Withdrawn) != 0 || len(samples) != 1 || len(issues) != 0 {
		t.Fatalf("missing %v, withdrawn %v, samples %v, issues %v", answer.Missing, answer.Withdrawn, statuses(samples), issues)
	}
}

type rejecting struct{ source.Source }

func (rejecting) Withdrawn(_ context.Context, runs []string) (map[string]string, []model.RawResponse, error) {
	if len(runs) > 0 {
		panic("a run whose row was rejected is one the source lists")
	}
	return nil, nil, nil
}

func (r rejecting) Fetch(context.Context, string) (source.Fetched, error) {
	return source.Fetched{Issues: []model.ValidationIssue{{Severity: model.Blocking, Subject: "SRR0000001"}}}, nil
}

func TestARunWhoseRowWasRejectedIsStillListed(t *testing.T) {
	answer, err := upstream.Fetch(context.Background(), rejecting{}, study, []string{"SRR0000001"})
	if err != nil || len(answer.Missing) != 0 {
		t.Fatalf("missing %v, %v", answer.Missing, err)
	}
}

func TestAnAccessionTheSourceDoesNotListIsAnErrorThatSaysWhy(t *testing.T) {
	outOfReach := func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) }
	for name, c := range map[string]struct {
		accession string
		prepare   func(*enafake.Server)
		status    string
		says      string
	}{
		"withdrawn run":     {"SRR0000001", func(s *enafake.Server) { s.Withdraw("SRR0000001", "suppressed") }, "suppressed", "the archive withdrew it (suppressed)"},
		"run in no list":    {"SRR0000001", func(s *enafake.Server) { s.Withdraw("SRR0000001", "") }, "", "the number may be mistyped; no archive says that it withdrew the run"},
		"list out of reach": {"SRR0000001", func(s *enafake.Server) { s.Withdraw("SRR0000001", "suppressed"); s.ServeRunMembers(outOfReach) }, "", "which could not be asked: source ena: "},
		"study":             {"PRJEB0404", func(*enafake.Server) {}, "", "the number may be mistyped, or the archive withdrew every run of it; the number of one of its runs tells which"},
		"series of GEO":     {"GSE47792", func(*enafake.Server) {}, "", "or be that of a SuperSeries, which only joins other series: give the number of each one"},
		"sample of GEO":     {"GSM1", func(*enafake.Server) {}, "", "or be that of a microarray, which has no reads"},
	} {
		t.Run(name, func(t *testing.T) {
			server, _, src := archives(t, "SRR0000001", "SRR0000002")
			c.prepare(server)
			answer, err := upstream.Fetch(context.Background(), src, c.accession, nil)
			var absent *upstream.NotListedError
			if !errors.As(err, &absent) || absent != answer.Absent || absent.Status != c.status || absent.Severity() != model.Blocking {
				t.Fatalf("%v", err)
			}
			if !strings.HasPrefix(err.Error(), "source ena: accession "+c.accession+" not found: ") || !strings.Contains(err.Error(), c.says) {
				t.Fatalf("%v", err)
			}
			var notFound *model.NotFoundError
			if !errors.As(err, &notFound) || notFound.Accession != c.accession {
				t.Fatalf("%v does not hold the error of the source", err)
			}
			var other *model.SourceError
			if errors.As(err, &other) {
				t.Fatalf("an accession that is not listed is not a failure of the source: %v", other)
			}
		})
	}
}

func TestAWithdrawnRunAskedByItsOwnNumberIsDeclaredWithoutFiles(t *testing.T) {
	server, _, src := archives(t, "SRR0000001")
	server.Withdraw("SRR0000001", "suppressed")
	answer, err := upstream.Fetch(context.Background(), src, "SRR0000001", []string{"SRR0000001"})
	if err == nil || !slices.Equal(answer.Missing, []string{"SRR0000001"}) {
		t.Fatalf("missing %v, %v", answer.Missing, err)
	}
	samples, issues := answer.Declared()
	if want := map[string]string{"SRR0000001": "suppressed"}; !maps.Equal(statuses(samples), want) || len(samples) != 1 || len(issues) != 0 {
		t.Fatalf("samples %v, issues %v", samples, issues)
	}
}

func TestAStudyThatVanishedSaysSoBesideItsWithdrawnRuns(t *testing.T) {
	server, _, src := archives(t, "SRR0000001", "SRR0000002")
	server.Withdraw("SRR0000001", "suppressed")
	server.Withdraw("SRR0000002", "")
	answer, err := upstream.Fetch(context.Background(), src, study, []string{"SRR0000001", "SRR0000002"})
	if err == nil || !slices.Equal(answer.Missing, []string{"SRR0000001", "SRR0000002"}) {
		t.Fatalf("missing %v, %v", answer.Missing, err)
	}
	samples, issues := answer.Declared()
	if want := map[string]string{"SRR0000001": "suppressed"}; !maps.Equal(statuses(samples), want) {
		t.Fatalf("samples %v", statuses(samples))
	}
	if len(issues) != 1 || issues[0].Code != diagnoses.SourceAccessionUnlisted || issues[0].Severity != model.Advisory || issues[0].Subject != study || !strings.Contains(issues[0].Message, "withdrew every run of it") {
		t.Fatalf("issues %+v", issues)
	}
}

func TestAnArchiveThatDoesNotAnswerIsSaidAndHidesNothingOfTheSource(t *testing.T) {
	server, _, src := archives(t, "SRR0000001", "SRR0000002", "SRR0000003")
	server.Withdraw("SRR0000002", "suppressed")
	server.Withdraw("SRR0000003", "suppressed")
	server.ServeRunMembers(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) })
	answer, err := upstream.Fetch(context.Background(), src, study, []string{"SRR0000001", "SRR0000002", "SRR0000003"})
	if err != nil || answer.Unconfirmed == nil {
		t.Fatalf("unconfirmed %v, %v", answer.Unconfirmed, err)
	}
	samples, issues := answer.Declared()
	if want := map[string]string{"SRR0000001": "public"}; !maps.Equal(statuses(samples), want) {
		t.Fatalf("samples %v", statuses(samples))
	}
	if len(issues) != 1 || issues[0].Code != diagnoses.SourceAccessionUnlisted || issues[0].Severity != model.Advisory || issues[0].Subject != "SRR0000002, SRR0000003" || !strings.Contains(issues[0].Message, answer.Unconfirmed.Error()) {
		t.Fatalf("issues %+v", issues)
	}
}

type partial struct {
	source.Source
	err error
}

func (p partial) Fetch(context.Context, string) (source.Fetched, error) {
	return source.Fetched{}, p.err
}

func (partial) Withdrawn(context.Context, []string) (map[string]string, []model.RawResponse, error) {
	return map[string]string{"SRR0000001": "suppressed"}, nil, errors.New("the DDBJ did not answer")
}

func TestAWordFoundBeforeTheArchiveFailedIsKept(t *testing.T) {
	answer, err := upstream.Fetch(context.Background(), partial{}, study, []string{"SRR0000001", "DRR0000001"})
	if err != nil {
		t.Fatal(err)
	}
	samples, issues := answer.Declared()
	if len(samples) != 1 || samples[0].SourceStatus != "suppressed" || len(issues) != 1 || issues[0].Subject != "DRR0000001" {
		t.Fatalf("samples %+v, issues %+v", samples, issues)
	}

	absent := &model.NotFoundError{Source: "ena", Accession: "DRR0000001"}
	answer, err = upstream.Fetch(context.Background(), partial{err: absent}, "DRR0000001", []string{"SRR0000001"})
	samples, issues = answer.Declared()
	if !errors.Is(err, absent) || len(samples) != 1 || len(issues) != 1 || issues[0].Subject != "DRR0000001" || !strings.Contains(issues[0].Message, "the DDBJ did not answer") {
		t.Fatalf("samples %+v, issues %+v, %v", samples, issues, err)
	}
}

type plain struct{ err error }

func (plain) ID() string                                                      { return "plain" }
func (plain) Hosts() []string                                                 { return nil }
func (p plain) Fetch(context.Context, string) (source.Fetched, error)         { return source.Fetched{}, p.err }
func (plain) Resolve(context.Context, model.Sample) ([]model.Artifact, error) { return nil, nil }

func TestASourceWithNoListOfWithdrawnRunsAnswersAsItDoes(t *testing.T) {
	missing := &model.NotFoundError{Source: "plain", Accession: "44"}
	if answer, err := upstream.Fetch(context.Background(), plain{missing}, "44", []string{"SRR1"}); err != error(missing) || len(answer.Missing) != 0 {
		t.Fatalf("%+v, %v", answer, err)
	}
}

func TestAFailureOfTheSourceIsNotTakenForAnAnswer(t *testing.T) {
	server, net, src := archives(t, "SRR0000001")
	server.Withdraw("SRR0000001", "suppressed")
	_, err := upstream.Fetch(context.Background(), src, "not an accession", []string{"SRR0000001"})
	var bad *model.SourceError
	if !errors.As(err, &bad) || bad.Kind != model.SourceInvalidAccession || len(net.asked) != 0 {
		t.Fatalf("%v after %v", err, net.asked)
	}
}

func TestACancellationIsNotAnArchiveThatDidNotAnswer(t *testing.T) {
	server, _, src := archives(t, "SRR0000001", "SRR0000002")
	server.Withdraw("SRR0000002", "suppressed")
	ctx, cancel := context.WithCancel(context.Background())
	server.ServeRunMembers(func(http.ResponseWriter, *http.Request) { cancel() })
	for _, accession := range []string{study, "SRR0000002"} {
		if _, err := upstream.Fetch(ctx, src, accession, []string{"SRR0000002"}); !errors.Is(err, context.Canceled) {
			t.Fatalf("%s: %v", accession, err)
		}
	}
}
