// Package upstream asks a source what it declares now, and its archive what
// became of the runs that it no longer lists (RELIABILITY.md M16). It knows no
// file and no database, so both doors ask through it.
package upstream

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/colligo-go/colligo/internal/diagnoses"
	"github.com/colligo-go/colligo/internal/format"
	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
	"github.com/colligo-go/colligo/source"
)

type archive interface {
	Withdrawn(ctx context.Context, runs []string) (map[string]string, []model.RawResponse, error)
}

// Answer is what a source declares for an accession, with the runs held that it
// sets aside among the Samples, and what its archive, if it has one, says of the
// ones Missing: the word for each one Withdrawn, or in Unconfirmed why not.
type Answer struct {
	source.Fetched
	Absent       *NotListedError
	Missing      []string
	AskedArchive bool
	Withdrawn    map[string]string
	Unconfirmed  error
}

// NotListedError is an accession for which the source lists no run that a study
// takes, only the ones SetAside. Status is the word of the archive that withdrew
// it, empty when none is known.
type NotListedError struct {
	Status      string
	SetAside    []model.Sample
	Unconfirmed error
	Err         *model.NotFoundError
}

func (e *NotListedError) Error() string { return e.Err.Error() + ": " + e.reason() }

func (e *NotListedError) Unwrap() error { return e.Err }

func (*NotListedError) Severity() model.Severity { return model.Blocking }

func (e *NotListedError) reason() string {
	accession := e.Err.Accession
	switch {
	case e.Status != "":
		return Why(e.Status, nil)
	case len(e.SetAside) > 0:
		return "the source lists only runs that a study does not take: " + Summary(e.SetAside)
	case e.Unconfirmed != nil:
		return fmt.Sprintf("the number may be mistyped, or withdrawn by the archive, which could not be asked: %v", e.Unconfirmed)
	case e.Err.Source == "pdb":
		return "the number may be mistyped, or be that of an entry that is not released yet"
	case e.Err.Source == "encode":
		return "the number may be mistyped, or be that of an experiment that has no FASTQ files or is not released yet, or that of a series or a project, which only join experiments: give the number of each one"
	case e.Err.Source == "gencode":
		return "the release may be mistyped, or not published yet"
	case e.Err.Source == "ensembl":
		return "the species or the release may be mistyped: ftp.ensembl.org ends at release 116, and publishes no checksum of an annotation before release 72"
	case e.Err.Source == "dfam":
		return "the release may be mistyped: Dfam publishes a checksum of the curated families since release 3.6, of the library of RepeatMasker since 3.8 and of its peptides since 3.9"
	case e.Err.Source != "" && e.Err.Source != "ena":
		return "the accession may be mistyped, or the source no longer lists it"
	case strings.HasPrefix(accession, "GSE"):
		return "the number may be mistyped, or be that of a SuperSeries, which only joins other series: give the number of each one; a series of microarrays has no reads, and a few series are listed only under the BioProject that their page at GEO names"
	case strings.HasPrefix(accession, "GSM"):
		return "the number may be mistyped, or be that of a microarray, which has no reads, or the archive withdrew every run of it; the number of one of its runs tells which"
	case len(accession) < 3 || accession[1:3] != "RR":
		return "the number may be mistyped, or the archive withdrew every run of it; the number of one of its runs tells which"
	}
	return "the number may be mistyped; " + Why("", nil)
}

// Fetch asks the source for an accession, and its archive about the runs held
// that the answer does not have. An accession without a run to take or held is
// a *NotListedError, whatever the archive says of it, beside the Answer.
func Fetch(ctx context.Context, src source.Source, accession string, held []string) (Answer, error) {
	fetched, err := src.Fetch(ctx, accession)
	answer := Answer{Fetched: fetched}
	var absent *model.NotFoundError
	if err != nil && !errors.As(err, &absent) {
		return answer, err
	}
	answer.takeBack(held)
	if len(answer.Samples) > 0 {
		absent = nil
	}
	if asked, able := src.(archive); able {
		runs := answer.Missing
		if absent != nil {
			runs = append([]string{accession}, runs...)
		}
		words, raw, err := asked.Withdrawn(ctx, runs)
		if ctx.Err() != nil {
			return answer, ctx.Err()
		}
		answer.AskedArchive, answer.Withdrawn, answer.Unconfirmed = true, words, err
		answer.Raw = append(answer.Raw, raw...)
	}
	if absent != nil {
		answer.Experiment.ID = cmp.Or(answer.Experiment.ID, accession)
		answer.Absent = &NotListedError{Status: answer.Withdrawn[accession], SetAside: answer.SetAside, Unconfirmed: answer.Unconfirmed, Err: absent}
		return answer, answer.Absent
	}
	return answer, nil
}

func (a *Answer) takeBack(held []string) {
	seen := map[fsaccess.Key]bool{}
	see := func(numbers []fsaccess.Key) {
		for _, number := range numbers {
			seen[number] = true
		}
	}
	for _, s := range a.Samples {
		see(numbersOf(s))
	}
	for _, issue := range a.Issues {
		see([]fsaccess.Key{numberOf(issue.Subject)})
	}
	left := slices.Clone(a.SetAside)
	for _, run := range held {
		number := numberOf(run)
		if seen[number] {
			continue
		}
		see([]fsaccess.Key{number})
		i := slices.IndexFunc(left, func(s model.Sample) bool { return slices.Contains(numbersOf(s), number) })
		if i < 0 {
			a.Missing = append(a.Missing, run)
			continue
		}
		see(numbersOf(left[i]))
		a.Samples = append(a.Samples, left[i])
		left = slices.Delete(left, i, i+1)
	}
	if len(left) < len(a.SetAside) {
		slices.SortFunc(a.Samples, func(a, b model.Sample) int { return strings.Compare(a.Accession, b.Accession) })
	}
	a.SetAside = left
}

func numbersOf(s model.Sample) []fsaccess.Key {
	numbers := []fsaccess.Key{numberOf(s.Accession)}
	for _, a := range s.Artifacts {
		numbers = append(numbers, format.RunKey(a.URL.Base()))
	}
	return numbers
}

func numberOf(accession string) fsaccess.Key {
	return fsaccess.KeyOf(secret.NewName(accession).Raw)
}

// Reason is what the source says of a run that it sets aside: the status of the
// run, or of a file of it, and which run it lists in its place.
func Reason(s model.Sample) string {
	reason := s.SourceStatus
	for _, a := range s.Artifacts {
		if strings.EqualFold(reason, "public") {
			reason = a.SourceStatus
		}
	}
	if s.ReplacedBy != "" {
		word, _, _ := strings.Cut(reason, ",")
		return word + ", replaced by " + s.ReplacedBy
	}
	return reason
}

// Summary counts the runs that a source sets aside by the first word of their
// Reason, and names some of each.
func Summary(runs []model.Sample) string {
	const some = 3
	byWord := map[string][]string{}
	for _, s := range runs {
		word, _, _ := strings.Cut(Reason(s), ",")
		byWord[word] = append(byWord[word], s.Accession)
	}
	var parts []string
	for _, word := range slices.Sorted(maps.Keys(byWord)) {
		names, count := byWord[word], len(byWord[word])
		if count > some {
			names = append(names[:some:some], "…")
		}
		parts = append(parts, fmt.Sprintf("%d %s (%s)", count, word, strings.Join(names, ", ")))
	}
	return strings.Join(parts, ", ")
}

// Why says what is known of a run that the source no longer lists: the word of
// the archive that withdrew it, the error that kept the archive from being
// asked, or that it says no such thing.
func Why(word string, unconfirmed error) string {
	switch {
	case word != "":
		return "the archive withdrew it (" + word + ")"
	case unconfirmed != nil:
		return fmt.Sprintf("the archive may have withdrawn it, and could not be asked: %v", unconfirmed)
	}
	return "no archive says that it withdrew it"
}

// Declared returns the samples and the issues of the source, with each withdrawn
// run as a sample without files under its word. What is not listed and has no
// word is an advisory issue, and so are the runs that stay set aside.
func (a Answer) Declared() ([]model.Sample, []model.ValidationIssue) {
	samples, issues := slices.Clone(a.Samples), slices.Clone(a.Issues)
	for _, run := range slices.Sorted(maps.Keys(a.Withdrawn)) {
		samples = append(samples, model.Sample{ID: run, ExperimentID: a.Experiment.ID, Accession: run, SourceStatus: a.Withdrawn[run]})
	}
	switch {
	case a.Absent != nil && a.Absent.Status == "":
		issues = append(issues, unlisted(a.Absent.Err.Accession, a.Absent.reason()))
	case a.Absent == nil && len(a.SetAside) > 0:
		issues = append(issues, model.ValidationIssue{Severity: model.Advisory, Code: diagnoses.SourceRunsSetAside, Subject: a.Experiment.ID, Message: Summary(a.SetAside)})
	}
	if a.Unconfirmed != nil {
		unknown := slices.DeleteFunc(slices.Clone(a.Missing), func(run string) bool { return a.Withdrawn[run] != "" })
		if len(unknown) > 0 {
			issues = append(issues, unlisted(strings.Join(unknown, ", "), Why("", a.Unconfirmed)))
		}
	}
	return samples, issues
}

func unlisted(subject, message string) model.ValidationIssue {
	return model.ValidationIssue{Severity: model.Advisory, Code: diagnoses.SourceAccessionUnlisted, Subject: subject, Message: message}
}
