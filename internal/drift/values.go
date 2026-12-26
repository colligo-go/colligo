package drift

import (
	"fmt"
	"strconv"

	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/source"
)

// DiffValues lists how the values Colligo uses changed between the recorded
// response and the one of today. They are public metadata the fixtures already
// hold, so they are reported as they are.
func DiffValues(baseline, live source.Fetched) []string {
	var lines []string
	nowListed := runsOf(live)
	liveRuns := map[string]listed{}
	for _, r := range nowListed {
		liveRuns[r.Accession] = r
	}
	seen := map[string]bool{}
	for _, was := range runsOf(baseline) {
		seen[was.Accession] = true
		now, ok := liveRuns[was.Accession]
		if !ok {
			lines = append(lines, fmt.Sprintf("run %s: no longer returned", was.Accession))
			continue
		}
		lines = append(lines, diffRun(was, now)...)
	}
	for _, now := range nowListed {
		if !seen[now.Accession] {
			lines = append(lines, fmt.Sprintf("run %s: newly returned", now.Accession))
		}
	}
	return lines
}

type listed struct {
	model.Sample
	place string
}

func runsOf(f source.Fetched) []listed {
	var runs []listed
	for _, s := range f.Samples {
		runs = append(runs, listed{s, "taken"})
	}
	for _, s := range f.SetAside {
		runs = append(runs, listed{s, "set aside"})
	}
	return runs
}

func diffRun(was, now listed) []string {
	var lines []string
	field := func(label, before, after string) {
		if before != after {
			lines = append(lines, fmt.Sprintf("run %s: %s was %s, is now %s", was.Accession, label, shown(before), shown(after)))
		}
	}
	field("it", was.place, now.place)
	field("status", was.SourceStatus, now.SourceStatus)
	field("the run in its place", was.ReplacedBy, now.ReplacedBy)
	field("library_layout", was.Layout, now.Layout)
	field("read_count", count(was.Declared.ReadCount), count(now.Declared.ReadCount))
	field("base_count", count(was.Declared.BaseCount), count(now.Declared.BaseCount))
	field("sample of GEO", was.GEOSample, now.GEOSample)
	field("library_strategy", was.LibraryStrategy, now.LibraryStrategy)
	field("library_source", was.LibrarySource, now.LibrarySource)

	liveFiles := map[fsaccess.Key]model.Artifact{}
	for _, a := range now.Artifacts {
		liveFiles[fsaccess.KeyOf(a.Name.Raw)] = a
	}
	seen := map[fsaccess.Key]bool{}
	for _, a := range was.Artifacts {
		key := fsaccess.KeyOf(a.Name.Raw)
		seen[key] = true
		b, ok := liveFiles[key]
		if !ok {
			lines = append(lines, fmt.Sprintf("run %s: file %s no longer listed", was.Accession, a.Name))
			continue
		}
		field("size of "+a.Name.String(), strconv.FormatInt(a.Size, 10), strconv.FormatInt(b.Size, 10))
		field("md5 of "+a.Name.String(), a.MD5, b.MD5)
		field("sum of "+a.Name.String(), a.BSDSum, b.BSDSum)
		field("status of "+a.Name.String(), a.SourceStatus, b.SourceStatus)
	}
	for _, b := range now.Artifacts {
		if !seen[fsaccess.KeyOf(b.Name.Raw)] {
			lines = append(lines, fmt.Sprintf("run %s: file %s newly listed", was.Accession, b.Name))
		}
	}
	return lines
}

func count(n *int64) string {
	if n == nil {
		return ""
	}
	return strconv.FormatInt(*n, 10)
}

func shown(v string) string {
	if v == "" {
		return "empty"
	}
	return v
}
