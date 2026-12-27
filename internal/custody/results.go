package custody

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/colligo-go/colligo/internal/store"
	"github.com/colligo-go/colligo/model"
)

// Results is what the study expects of every sample after the pipeline: a value
// that is not stale in each of the Fields of its record in Table (CONTRACT.md §7).
type Results struct {
	Table  string
	Fields []string
}

func expectResults(ctx context.Context, st *store.Store, want Results, experiments []ExperimentSummary, files []store.FileRecord, signals map[string][]store.Signal) error {
	why, err := unprocessed(ctx, st, want, files, signals)
	if err != nil {
		return err
	}
	for i := range experiments {
		e := &experiments[i]
		for j := range e.Samples {
			s := &e.Samples[j]
			if s.IsReference {
				continue
			}
			s.Expected, s.Unprocessed = true, why(s.Accession)
			if s.Unprocessed != "" && e.Complete {
				e.Complete, e.Reason = false, "a sample does not have its results in "+want.Table
			}
		}
	}
	return nil
}

func unprocessed(ctx context.Context, st *store.Store, want Results, files []store.FileRecord, signals map[string][]store.Signal) (func(sample string) string, error) {
	unfilled, err := st.Unfilled(ctx, want.Table, want.Fields)
	var absent *store.TableError
	if errors.As(err, &absent) {
		return func(string) string { return absent.Error() }, nil
	}
	if err != nil {
		return nil, err
	}
	edges, err := st.Edges(ctx)
	if err != nil {
		return nil, err
	}
	type value struct{ sample, field string }
	stale := map[value]bool{}
	for result, fields := range staleFields(edges, doubted(files, signals)) {
		if result.Table != want.Table {
			continue
		}
		sample, err := st.SampleOf(ctx, result)
		if err != nil {
			return nil, err
		}
		for _, f := range want.Fields {
			if slices.Contains(fields, f) || slices.Contains(fields, "") {
				stale[value{sample, f}] = true
			}
		}
	}
	return func(sample string) string {
		without, recorded := unfilled[sample]
		var past []string
		for _, f := range want.Fields {
			if stale[value{sample, f}] {
				past = append(past, f)
			}
		}
		switch {
		case !recorded:
			return want.Table + " has no record of it"
		case len(without) > 0:
			return fmt.Sprintf("its record in %s has no value for %s", want.Table, strings.Join(without, ", "))
		case len(past) > 0:
			return fmt.Sprintf("its record in %s has a stale value for %s, and scribo stale says why", want.Table, strings.Join(past, ", "))
		}
		return ""
	}, nil
}

func doubted(files []store.FileRecord, signals map[string][]store.Signal) map[string]bool {
	out := map[string]bool{}
	for _, f := range files {
		withdrawn := f.SourceStatus != "" && !strings.EqualFold(f.SourceStatus, "public")
		if f.Root != "" && (withdrawn || f.Status == model.StatusStale || f.Status == model.StatusInvalid || f.Status == model.StatusSuperseded) {
			out[f.Root] = true
		}
	}
	for root, on := range signals {
		if custody, _ := ofAnother(on); custody != "" {
			out[root] = true
		}
	}
	return out
}

func staleFields(edges []store.Edge, doubted map[string]bool) map[store.Result][]string {
	users := map[store.Result][]store.Edge{}
	var broken []store.Edge
	for _, e := range edges {
		if e.Used != (store.Result{}) {
			users[e.Used] = append(users[e.Used], e)
		}
		if e.Changed || doubted[e.Root] {
			broken = append(broken, e)
		}
	}
	stale := map[store.Result][]string{}
	for ; len(broken) > 0; broken = broken[1:] {
		e := broken[0]
		if len(stale[e.Result]) == 0 {
			broken = append(broken, users[e.Result]...)
		}
		stale[e.Result] = append(stale[e.Result], e.Field)
	}
	return stale
}
