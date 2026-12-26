package upstream_test

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/internal/diagnoses"
	"github.com/colligo-go/colligo/internal/upstream"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
	"github.com/colligo-go/colligo/source"
)

const experiment = "ENCSR000AEM"

type listing struct {
	source.Source
	fetched source.Fetched
	err     error
}

func (l listing) Fetch(context.Context, string) (source.Fetched, error) { return l.fetched, l.err }

func fileOf(t *testing.T, number, status string) model.Artifact {
	t.Helper()
	address, err := secret.NewEndpoint("https://www.encodeproject.org/files/" + number + "/@@download/" + number + ".fastq.gz")
	if err != nil {
		t.Fatal(err)
	}
	return model.Artifact{URL: address, Name: secret.NewName(number + ".fastq.gz"), SourceStatus: status}
}

func runOf(t *testing.T, status string, files ...string) model.Sample {
	t.Helper()
	s := model.Sample{ID: files[0], ExperimentID: experiment, Accession: files[0], SourceStatus: "public"}
	if status == "revoked" || status == "rejected reads" {
		s.SourceStatus = status
	}
	for _, number := range files {
		s.Artifacts = append(s.Artifacts, fileOf(t, number, status))
	}
	return s
}

func portal(t *testing.T) source.Fetched {
	t.Helper()
	replaced := runOf(t, "archived, superseded by ENCFF001REF", "ENCFF000OLD", "ENCFF000OLE")
	replaced.ReplacedBy = "ENCFF001RED"
	return source.Fetched{
		Experiment: model.Experiment{ID: experiment, Source: "encode"},
		Samples:    []model.Sample{runOf(t, "public", "ENCFF001RED", "ENCFF001RDZ")},
		SetAside: []model.Sample{
			replaced,
			runOf(t, "archived", "ENCFF002ARC"),
			runOf(t, "revoked", "ENCFF009REV", "ENCFF009REW"),
		},
	}
}

func named(samples []model.Sample) []string {
	var out []string
	for _, s := range samples {
		out = append(out, s.Accession)
	}
	return out
}

func TestARunHeldThatTheSourceSetsAsideIsDeclaredStill(t *testing.T) {
	for _, tc := range []struct {
		title    string
		held     []string
		samples  []string
		setAside []string
		missing  []string
	}{
		{"none held", nil, []string{"ENCFF001RED"}, []string{"ENCFF000OLD", "ENCFF002ARC", "ENCFF009REV"}, nil},
		{"one that is listed", []string{"ENCFF001RED"}, []string{"ENCFF001RED"}, []string{"ENCFF000OLD", "ENCFF002ARC", "ENCFF009REV"}, nil},
		{"the second file of one listed", []string{"ENCFF001RDZ"}, []string{"ENCFF001RED"}, []string{"ENCFF000OLD", "ENCFF002ARC", "ENCFF009REV"}, nil},
		{"one revoked", []string{"ENCFF009REV"}, []string{"ENCFF001RED", "ENCFF009REV"}, []string{"ENCFF000OLD", "ENCFF002ARC"}, nil},
		{"both files of one revoked", []string{"ENCFF009REW", "ENCFF009REV"}, []string{"ENCFF001RED", "ENCFF009REV"}, []string{"ENCFF000OLD", "ENCFF002ARC"}, nil},
		{"in the order of the numbers", []string{"ENCFF009REV", "ENCFF002ARC", "ENCFF000OLE"}, []string{"ENCFF000OLD", "ENCFF001RED", "ENCFF002ARC", "ENCFF009REV"}, nil, nil},
		{"one that is nowhere", []string{"ENCFF404GON", "ENCFF404GON"}, []string{"ENCFF001RED"}, []string{"ENCFF000OLD", "ENCFF002ARC", "ENCFF009REV"}, []string{"ENCFF404GON"}},
	} {
		t.Run(tc.title, func(t *testing.T) {
			given := portal(t)
			answer, err := upstream.Fetch(context.Background(), listing{fetched: given}, experiment, tc.held)
			if err != nil || answer.Absent != nil || answer.AskedArchive {
				t.Fatalf("%v, absent %v, asked %v", err, answer.Absent, answer.AskedArchive)
			}
			if got := named(answer.Samples); !slices.Equal(got, tc.samples) {
				t.Errorf("declared %q, want %q", got, tc.samples)
			}
			if got := named(answer.SetAside); !slices.Equal(got, tc.setAside) {
				t.Errorf("set aside %q, want %q", got, tc.setAside)
			}
			if !slices.Equal(answer.Missing, tc.missing) {
				t.Errorf("missing %q, want %q", answer.Missing, tc.missing)
			}
			if got := named(given.SetAside); !slices.Equal(got, []string{"ENCFF000OLD", "ENCFF002ARC", "ENCFF009REV"}) {
				t.Errorf("the answer of the source was changed: %q", got)
			}
		})
	}
}

func TestARunTakenBackKeepsWhatTheSourceSaysOfIt(t *testing.T) {
	answer, err := upstream.Fetch(context.Background(), listing{fetched: portal(t)}, experiment, []string{"ENCFF009REV", "ENCFF000OLD"})
	if err != nil {
		t.Fatal(err)
	}
	samples, _ := answer.Declared()
	if want := map[string]string{"ENCFF000OLD": "public", "ENCFF001RED": "public", "ENCFF009REV": "revoked"}; !maps.Equal(statuses(samples), want) {
		t.Errorf("statuses %v", statuses(samples))
	}
	if samples[0].ReplacedBy != "ENCFF001RED" || len(samples[0].Artifacts) != 2 || len(samples[2].Artifacts) != 2 {
		t.Errorf("%+v", samples)
	}
}

func TestTheRunsSetAsideAreOneAdvisoryIssue(t *testing.T) {
	given := portal(t)
	for _, number := range []string{"ENCFF003REV", "ENCFF004REV", "ENCFF005REV"} {
		given.SetAside = append(given.SetAside, runOf(t, "revoked", number))
	}
	given.SetAside = append(given.SetAside, runOf(t, "rejected reads", "ENCFF006REJ"))
	answer, err := upstream.Fetch(context.Background(), listing{fetched: given}, experiment, nil)
	if err != nil {
		t.Fatal(err)
	}
	samples, issues := answer.Declared()
	if len(samples) != 1 || len(issues) != 1 {
		t.Fatalf("samples %q, issues %+v", named(samples), issues)
	}
	want := model.ValidationIssue{Severity: model.Advisory, Code: diagnoses.SourceRunsSetAside, Subject: experiment,
		Message: "2 archived (ENCFF000OLD, ENCFF002ARC), 1 rejected reads (ENCFF006REJ), 4 revoked (ENCFF009REV, ENCFF003REV, ENCFF004REV, …)"}
	if issues[0] != want {
		t.Errorf("%+v\nwant %+v", issues[0], want)
	}
	all, err := upstream.Fetch(context.Background(), listing{fetched: portal(t)}, experiment, []string{"ENCFF009REV", "ENCFF002ARC", "ENCFF000OLD"})
	if err != nil {
		t.Fatal(err)
	}
	if _, issues := all.Declared(); len(issues) != 0 {
		t.Errorf("every run is held, and %+v", issues)
	}
}

func TestWhyARunIsSetAside(t *testing.T) {
	var got []string
	for _, s := range portal(t).SetAside {
		got = append(got, upstream.Reason(s))
	}
	if want := []string{"archived, replaced by ENCFF001RED", "archived", "revoked"}; !slices.Equal(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
	condemned := runOf(t, "revoked", "ENCFF009REV", "ENCFF009REW")
	condemned.Artifacts[1].SourceStatus = "public"
	if got := upstream.Reason(condemned); got != "revoked" {
		t.Errorf("a run with one file that is still public: %q", got)
	}
	noFile := model.Sample{Accession: "ENCFF002ARC", SourceStatus: "archived"}
	if got := upstream.Reason(noFile); got != "archived" {
		t.Errorf("a run without files: %q", got)
	}
}

func TestAnExperimentWithoutARunToTakeSaysWhichOnesItHas(t *testing.T) {
	given := portal(t)
	given.Samples = nil
	absent := &model.NotFoundError{Source: "encode", Accession: experiment}
	src := listing{fetched: given, err: absent}
	answer, err := upstream.Fetch(context.Background(), src, experiment, nil)
	var notListed *upstream.NotListedError
	if !errors.As(err, &notListed) || notListed != answer.Absent || !errors.Is(err, absent) {
		t.Fatalf("%v", err)
	}
	const why = "the source lists only runs that a study does not take: 2 archived (ENCFF000OLD, ENCFF002ARC), 1 revoked (ENCFF009REV)"
	if !strings.HasSuffix(err.Error(), "accession ENCSR000AEM not found: "+why) {
		t.Errorf("%v", err)
	}
	samples, issues := answer.Declared()
	if len(samples) != 0 || len(issues) != 1 || issues[0].Code != diagnoses.SourceAccessionUnlisted || issues[0].Message != why {
		t.Errorf("samples %q, issues %+v", named(samples), issues)
	}

	answer, err = upstream.Fetch(context.Background(), src, experiment, []string{"ENCFF009REV"})
	if err != nil || answer.Absent != nil || !slices.Equal(named(answer.Samples), []string{"ENCFF009REV"}) {
		t.Errorf("the run held is listed, so the experiment is found: %q, %v", named(answer.Samples), err)
	}
}

func TestAnAccessionThatIsNotListedSaysWhatItMayBe(t *testing.T) {
	for from, says := range map[string]string{
		"encode":  "or be that of an experiment that has no FASTQ files",
		"gencode": "the release may be mistyped, or not published yet",
		"ensembl": "ftp.ensembl.org ends at release 116",
		"dfam":    "of the library of RepeatMasker since 3.8",
		"pdb":     "or be that of an entry that is not released yet",
	} {
		absent := &model.NotFoundError{Source: from, Accession: "X"}
		answer, err := upstream.Fetch(context.Background(), listing{err: absent}, "X", []string{"Y"})
		if !errors.Is(err, absent) || answer.Absent == nil || !strings.Contains(err.Error(), says) {
			t.Errorf("%s: %v", from, err)
		}
		if !slices.Equal(answer.Missing, []string{"Y"}) || len(answer.Withdrawn) != 0 || answer.AskedArchive {
			t.Errorf("%s: %+v", from, answer)
		}
	}
}
