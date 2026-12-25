package verifier

import (
	"encoding/json"
	"fmt"

	"github.com/colligo-go/colligo/internal/diagnoses"
	"github.com/colligo-go/colligo/internal/format"
	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/model"
)

type readEnds struct {
	First string `json:"first"`
	Last  string `json:"last"`
}

type readOrder struct {
	BLAKE3 string `json:"blake3"`
}

func readOrderOf(r *FileReport) (string, bool) {
	f, ok := r.Result.Fact("read_order")
	if !ok {
		return "", false
	}
	var o readOrder
	return o.BLAKE3, json.Unmarshal(f.Value, &o) == nil && o.BLAKE3 != ""
}

type readSample struct {
	Mate  int     `json:"mate"`
	Reads *string `json:"reads"`
}

func readEndsOf(r *FileReport) (ends readEnds, sample readSample, ok bool) {
	f, ok := r.Result.Fact("read_ends")
	if !ok {
		return readEnds{}, readSample{}, false
	}
	ok = json.Unmarshal(f.Value, &ends) == nil && json.Unmarshal(f.Value, &sample) == nil
	return ends, sample, ok
}

type mate struct {
	report  *FileReport
	records int64
	bases   int64
	ends    readEnds
	order   string
	sample  readSample
}

func (m mate) readNames() string {
	return fmt.Sprintf("first=%s last=%s", quoted(m.report.Name, m.ends.First), quoted(m.report.Name, m.ends.Last))
}

func pairable(r *FileReport) (mate, bool) {
	if r.Content != format.ContentFastq || r.Status == StatusUnreadable || failedAtOrAbove(r.Assertions, model.Blocking) != "" {
		return mate{}, false
	}
	rec, ok := recordsOf(r.Result)
	if !ok {
		return mate{}, false
	}
	ends, sample, ok := readEndsOf(r)
	if !ok {
		return mate{}, false
	}
	order, _ := readOrderOf(r)
	return mate{report: r, records: rec.Records, bases: rec.Bases, ends: ends, order: order, sample: sample}, true
}

func matesAgree(a, b mate) bool {
	return a.records == b.records && a.ends == b.ends && a.order != "" && a.order == b.order && sampled(a, b) && !sameReads(a, b)
}

func sampled(a, b mate) bool { return a.sample.Reads != nil && b.sample.Reads != nil }

func sameReads(a, b mate) bool {
	return sampled(a, b) && *a.sample.Reads != "" && *a.sample.Reads == *b.sample.Reads
}

func numberedSamples(a, b mate) bool {
	return a.sample.Mate != 0 && a.sample.Mate == b.sample.Mate && !format.SaysMate(a.report.pairName()) && !sameReads(a, b)
}

const orderDigits = 12

var pairIDs = []string{diagnoses.PairCount, diagnoses.PairIDs, diagnoses.PairOrder, diagnoses.PairSameReads}

const (
	collapsedMateBases = 4
	collapsedMateRatio = 0.05
)

func perRead(m mate) float64 {
	return float64(m.bases) / float64(m.records)
}

func collapsedMate(m1, m2 mate) (short, long mate, found bool) {
	if m1.records == 0 || m1.records != m2.records {
		return mate{}, mate{}, false
	}
	short, long = m1, m2
	if perRead(m2) < perRead(m1) {
		short, long = m2, m1
	}
	collapsed := perRead(short) < collapsedMateBases && perRead(short) < collapsedMateRatio*perRead(long)
	return short, long, collapsed
}

func flagCollapsedMate(m1, m2 mate) {
	short, long, found := collapsedMate(m1, m2)
	if !found {
		return
	}
	short.report.Assertions = append(short.report.Assertions, newAssertion(diagnoses.MateCollapsed, false, diagnoses.Values{
		Declared: fmt.Sprintf("%.1f bases per read in %s", perRead(long), long.report.Name.Base()),
		Observed: fmt.Sprintf("%.1f bases per read", perRead(short))}))
	short.report.finalize()
}

func comparePair(m1, m2 mate, where1, where2 string) []model.Assertion {
	out := []model.Assertion{newAssertion(diagnoses.PairCount, m1.records == m2.records, diagnoses.Values{
		Declared: fmt.Sprint(m1.records) + where1, Observed: fmt.Sprint(m2.records) + where2})}
	if m1.records != m2.records {
		return out
	}
	out = append(out, newAssertion(diagnoses.PairIDs, m1.ends == m2.ends, diagnoses.Values{
		Declared: m1.readNames() + where1, Observed: m2.readNames() + where2}))
	if m1.ends != m2.ends {
		return out
	}
	if m1.order == "" || m2.order == "" {
		return append(out, skipped([]string{diagnoses.PairOrder, diagnoses.PairSameReads}, NoReadOrder)...)
	}
	out = append(out, newAssertion(diagnoses.PairOrder, m1.order == m2.order, diagnoses.Values{
		Declared: m1.order[:min(len(m1.order), orderDigits)] + where1,
		Observed: m2.order[:min(len(m2.order), orderDigits)] + where2}))
	if m1.order != m2.order {
		return out
	}
	if !sampled(m1, m2) {
		return append(out, skipped([]string{diagnoses.PairSameReads}, NoReadOrder)...)
	}
	same, observed := sameReads(m1, m2), "different"
	switch {
	case same:
		observed = "identical"
	case *m1.sample.Reads == "" || *m2.sample.Reads == "":
		observed = "no base called"
	}
	return append(out, newAssertion(diagnoses.PairSameReads, !same, diagnoses.Values{
		Declared: "different", Observed: observed, Detail: fmt.Sprint(min(m1.records, format.ComparedReads))}))
}

// EvaluatePairs forms pairs by file-name suffix and confirms them by their
// facts (RELIABILITY M5). A mate there in two copies makes every check of the
// pair skipped, and one whose other half is absent gets pair_missing.
func EvaluatePairs(reports []*FileReport) {
	type group struct {
		mates    [3]*FileReport
		all      []*FileReport
		repeated bool
	}
	groups := map[fsaccess.Key]*group{}
	var order []fsaccess.Key
	for _, r := range reports {
		stem, n, ok := format.PairKey(r.pairName())
		if !ok {
			continue
		}
		key := fsaccess.KeyOf(stem.Raw)
		g, seen := groups[key]
		if !seen {
			g = &group{}
			groups[key] = g
			order = append(order, key)
		}
		g.repeated = g.repeated || g.mates[n] != nil
		g.mates[n] = r
		g.all = append(g.all, r)
	}
	for _, key := range order {
		g := groups[key]
		if g.repeated {
			for _, r := range g.all {
				r.Assertions = append(r.Assertions, skipped(pairIDs, MateRepeated)...)
				r.finalize()
			}
			continue
		}
		first, second := g.mates[1], g.mates[2]
		if first == nil || second == nil {
			flagMissingMate(reports, first, second)
			continue
		}
		m1, ok1 := pairable(first)
		m2, ok2 := pairable(second)
		if !ok1 || !ok2 {
			continue
		}
		if numberedSamples(m1, m2) {
			flagSameMate(m1)
			flagSameMate(m2)
			continue
		}
		as := comparePair(m1, m2, "", "")
		for _, r := range []*FileReport{first, second} {
			r.Assertions = append(r.Assertions, as...)
			r.finalize()
		}
		if matesAgree(m1, m2) {
			flagCollapsedMate(m1, m2)
		}
	}
}

func flagSameMate(m mate) {
	m.report.Assertions = append(m.report.Assertions, newAssertion(diagnoses.PairSameMate, false, diagnoses.Values{
		Declared: "one of each mate", Observed: fmt.Sprint(m.sample.Mate)}))
	m.report.finalize()
}

func flagMissingMate(reports []*FileReport, first, second *FileReport) {
	lone := first
	if lone == nil {
		lone = second
	}
	if len(reports) < 2 || lone.Status == StatusUnreadable {
		return
	}
	expected, ok := format.MateName(lone.Name)
	if !ok {
		return
	}
	lone.Assertions = append(lone.Assertions, newAssertion(diagnoses.PairMissing, false, diagnoses.Values{Declared: expected.String(), Observed: "absent"}))
	lone.finalize()
}
