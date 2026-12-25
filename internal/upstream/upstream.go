// Package upstream asks a source what it declares now, and its archive what
// became of the runs that it no longer lists (RELIABILITY.md M16). It knows no
// file and no database, so both doors ask through it.
package upstream

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/colligo-go/colligo/internal/diagnoses"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/source"
)

type archive interface {
	Withdrawn(ctx context.Context, runs []string) (map[string]string, []model.RawResponse, error)
}

// Answer is what a source declares for an accession and what its archive says
// of the runs held that are Missing from it: the word for each one Withdrawn,
// or in Unconfirmed why it could not be asked.
type Answer struct {
	source.Fetched
	Absent      *NotListedError
	Missing     []string
	Withdrawn   map[string]string
	Unconfirmed error
}

// NotListedError is an accession the source lists nothing for. Status is the
// word of the archive that withdrew it, empty when none is known.
type NotListedError struct {
	Status      string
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
	case e.Unconfirmed != nil:
		return fmt.Sprintf("the number may be mistyped, or withdrawn by the archive, which could not be asked: %v", e.Unconfirmed)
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
// that the answer does not list. An accession the source lists nothing for is
// a *NotListedError, whatever the archive says of it, beside the Answer.
func Fetch(ctx context.Context, src source.Source, accession string, held []string) (Answer, error) {
	fetched, err := src.Fetch(ctx, accession)
	answer := Answer{Fetched: fetched}
	asked, able := src.(archive)
	var absent *model.NotFoundError
	if !able || err != nil && !errors.As(err, &absent) {
		return answer, err
	}
	seen := map[string]bool{}
	for _, s := range fetched.Samples {
		seen[s.Accession] = true
	}
	for _, issue := range fetched.Issues {
		seen[issue.Subject] = true
	}
	for _, run := range held {
		if !seen[run] {
			seen[run] = true
			answer.Missing = append(answer.Missing, run)
		}
	}
	runs := answer.Missing
	if absent != nil {
		runs = append([]string{accession}, runs...)
	}
	words, raw, err := asked.Withdrawn(ctx, runs)
	if ctx.Err() != nil {
		return answer, ctx.Err()
	}
	answer.Withdrawn, answer.Unconfirmed = words, err
	answer.Raw = append(answer.Raw, raw...)
	if absent != nil {
		answer.Absent = &NotListedError{Status: words[accession], Unconfirmed: err, Err: absent}
		return answer, answer.Absent
	}
	return answer, nil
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
	return "no archive says that it withdrew the run"
}

// Declared returns the samples and the issues of the source with what the
// archive says beside them: each withdrawn run is a sample without files under
// its word, and what is not listed with no word for it is an advisory issue.
func (a Answer) Declared() ([]model.Sample, []model.ValidationIssue) {
	samples, issues := slices.Clone(a.Samples), slices.Clone(a.Issues)
	for _, run := range slices.Sorted(maps.Keys(a.Withdrawn)) {
		samples = append(samples, model.Sample{ID: run, ExperimentID: a.Experiment.ID, Accession: run, SourceStatus: a.Withdrawn[run]})
	}
	if a.Absent != nil && a.Absent.Status == "" {
		issues = append(issues, unlisted(a.Absent.Err.Accession, a.Absent.reason()))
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
