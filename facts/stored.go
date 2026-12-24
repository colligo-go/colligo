package facts

import (
	"encoding/json"
	"sort"

	"github.com/colligo-go/colligo/format"
	"github.com/colligo-go/colligo/model"
)

type structureLabel struct {
	Format string `json:"format"`
}

func currentVersions() map[string]bool {
	out := map[string]bool{}
	for _, v := range format.Registry() {
		out[v.Version()] = true
	}
	return out
}

// Reusable reports whether the facts kept for a root were taken by the current
// version of every extractor that read the content. Older ones are taken again
// (SPEC §7).
func Reusable(stored []model.Fact) bool {
	current := map[string]bool{}
	for _, f := range stored {
		if f.Kind != "structure" {
			continue
		}
		var label structureLabel
		if err := json.Unmarshal(f.Value, &label); err != nil {
			return false
		}
		v, ok := format.Lookup(label.Format)
		current[label.Format] = current[label.Format] || (ok && v.Version() == f.ExtractorVersion)
	}
	if len(current) == 0 {
		return false
	}
	for _, ok := range current {
		if !ok {
			return false
		}
	}
	return true
}

// WithStored completes a read that ran no extractor (Options.SkipExtractors)
// with the facts kept for its root. It holds only when the root of the read is
// the one they were kept for.
func WithStored(read Result, stored []model.Fact) Result {
	out := read
	current := currentVersions()
	out.Facts = nil
	for _, f := range read.Facts {
		if f.Kind == "digests" {
			out.Facts = append(out.Facts, f)
		}
	}
	for _, f := range stored {
		if !current[f.ExtractorVersion] {
			continue
		}
		out.Facts = append(out.Facts, f)
		if f.Kind != "structure" || out.Container == format.ContainerNone {
			continue
		}
		var label structureLabel
		if err := json.Unmarshal(f.Value, &label); err != nil {
			continue
		}
		if v, ok := format.Lookup(label.Format); ok && !v.Compressed() {
			out.Content = label.Format
		}
	}
	sort.SliceStable(out.Facts, func(i, j int) bool {
		a, b := out.Facts[i], out.Facts[j]
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		return a.ExtractorVersion < b.ExtractorVersion
	})
	return out
}
