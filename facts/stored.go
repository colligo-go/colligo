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

// Reusable reports whether facts kept for a root were taken by the
// current version of every extractor that read the content: each format
// named by a structure fact has one from its current extractor. Facts of
// an older extractor are taken again, in the same read (SPEC §7).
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

// WithStored is the Result of a read that ran no extractor
// (Options.SkipExtractors), completed with the facts kept for its root by
// the current extractors: the hashes and the size come from the read, the
// format facts and the content from the store. It holds only when the
// root of the read is the one the facts were kept for.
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
