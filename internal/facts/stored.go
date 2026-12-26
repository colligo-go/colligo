package facts

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/colligo-go/colligo/internal/format"
	"github.com/colligo-go/colligo/model"
)

type structureLabel struct {
	Format string `json:"format"`
}

// Reusable reports whether the facts kept for a root were taken by the current
// version of every extractor that read the content, and name what it holds and
// not only its container. Other ones are taken again (SPEC §7).
func Reusable(stored []model.Fact) bool {
	current := map[string]bool{}
	named := false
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
		named = named || (ok && !v.Compressed())
	}
	if !named {
		return false
	}
	for _, ok := range current {
		if !ok {
			return false
		}
	}
	return true
}

// Newest returns, of the facts kept for a root, the ones that the newest version
// of each extractor found.
func Newest(stored []model.Fact) []model.Fact {
	newest := map[string]int{}
	for _, f := range stored {
		extractor, version := extractorOf(f)
		newest[extractor] = max(newest[extractor], version)
	}
	var out []model.Fact
	for _, f := range stored {
		if extractor, version := extractorOf(f); version == newest[extractor] {
			out = append(out, f)
		}
	}
	return out
}

// Kept returns what a study kept of the content of a root, as a read of it
// would: its digests, and what the newest version of each extractor found.
func Kept(root string, stored []model.Fact) (Result, error) {
	sum, err := Digest(root)
	if err != nil {
		return Result{}, err
	}
	res := Result{Root: sum, Size: -1, Facts: Newest(stored)}
	for _, f := range res.Facts {
		if f.Kind != "digests" {
			continue
		}
		var v digestsValue
		if err := json.Unmarshal(f.Value, &v); err != nil {
			return Result{}, err
		}
		md5, err := hex.DecodeString(v.MD5)
		if err != nil || len(md5) != len(res.MD5) {
			return Result{}, fmt.Errorf("the MD5 kept for %s is not one", root)
		}
		if res.SHA256, err = Digest(v.SHA256); err != nil {
			return Result{}, fmt.Errorf("the SHA-256 kept for %s is not one", root)
		}
		res.MD5, res.Size = [16]byte(md5), v.Size
	}
	if res.Size < 0 {
		return Result{}, fmt.Errorf("the study kept no digest for %s", root)
	}
	return res, nil
}

// Digest reads a root, the chaining value of a group or a SHA-256 written in
// hexadecimal.
func Digest(text string) ([32]byte, error) {
	raw, err := hex.DecodeString(text)
	if err != nil || len(raw) != 32 {
		return [32]byte{}, fmt.Errorf("%q is not the 64 hexadecimal digits of a digest", text)
	}
	return [32]byte(raw), nil
}

func extractorOf(f model.Fact) (string, int) {
	i := strings.LastIndexByte(f.ExtractorVersion, '-')
	version, _ := strconv.Atoi(f.ExtractorVersion[i+1:])
	return f.ExtractorVersion[:max(i, 0)], version
}

// WithStored completes a read that ran no extractor (Options.SkipExtractors)
// with the facts kept for its root. It holds only when the root of the read is
// the one they were kept for.
func WithStored(read Result, stored []model.Fact) Result {
	out := read
	current := format.Versions()
	out.Facts = nil
	for _, f := range read.Facts {
		if f.Kind == "digests" {
			out.Facts = append(out.Facts, f)
		}
	}
	for _, f := range stored {
		if !slices.Contains(current, f.ExtractorVersion) {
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
