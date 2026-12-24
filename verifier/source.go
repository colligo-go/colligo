package verifier

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/colligo-go/colligo/diagnoses"
	"github.com/colligo-go/colligo/facts"
	"github.com/colligo-go/colligo/format"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
)

const (
	NotDeclared   = "not_declared"
	NoFilesListed = "no_files_listed"
	NoReadOrder   = "no_read_order"
	MateRepeated  = "mate_repeated"
	NoPair        = "no_pair"

	LinkedByName = "name"
	LinkedByMD5  = "md5"

	statusPublic = "public"
	layoutSingle = "SINGLE"
	layoutPaired = "PAIRED"
)

// Declaration is what a source adapter returned for one accession, reduced
// to model types so that verifier never imports source/*.
type Declaration struct {
	Source    string
	Accession string
	// From says how the accession was obtained when the person did not type
	// it as it is used: "link", "deduced" or "normalized". It is empty
	// otherwise.
	From    string
	Samples []model.Sample
	Issues  []model.ValidationIssue
}

type SourceReport struct {
	ID        string `json:"id"`
	Accession string `json:"accession"`
	// AccessionFrom is set only when the accession was read from what the
	// person gave and not typed as is: "link", "deduced" or "normalized".
	AccessionFrom string            `json:"accession_from,omitempty"`
	Runs          []*RunReport      `json:"runs"`
	Assertions    []model.Assertion `json:"assertions"`
}

type RunReport struct {
	Accession  string            `json:"accession"`
	Layout     string            `json:"layout"`
	Status     string            `json:"status"`
	Declared   model.RunCounts   `json:"declared"`
	Files      []RunFile         `json:"files"`
	Assertions []model.Assertion `json:"assertions"`
	Measured   *RunTotals        `json:"-"`
}

// RunTotals are the reads and bases counted over every file of a run. It is
// nil on a RunReport when the totals could not be counted: a file failed
// before the comparison, or one of them held no FASTQ records.
type RunTotals struct {
	Reads int64
	Bases int64
}

// RunFile is one file the source lists for a run. Local is nil when no
// checked file stands for it, and LinkedBy then is empty; otherwise LinkedBy
// says whether the file was matched by its name or by its content.
type RunFile struct {
	Name     secret.Name  `json:"name"`
	Local    *secret.Name `json:"local"`
	LinkedBy string       `json:"linked_by,omitempty"`
	MD5      string       `json:"md5,omitempty"`
	Size     int64        `json:"size"`
}

func (s *SourceReport) Worst() model.Severity {
	if s == nil {
		return ""
	}
	worst := worstOf(s.Assertions)
	for _, r := range s.Runs {
		if w := worstOf(r.Assertions); w.Rank() > worst.Rank() {
			worst = w
		}
	}
	return worst
}

type declaredRef struct {
	sample   int
	artifact int
}

type role int

const (
	roleLinked role = iota
	roleShadowed
	roleAmbiguous
)

type claim struct {
	ref    declaredRef
	role   role
	exact  bool
	byMD5  bool
	by     int
	rivals int
}

func link(names []secret.Name, samples []model.Sample) (map[int]*claim, map[declaredRef]int, map[declaredRef]int) {
	declared := map[string]declaredRef{}
	for i, s := range samples {
		for j, a := range s.Artifacts {
			base := filepath.Base(a.Name.String())
			if _, seen := declared[base]; !seen {
				declared[base] = declaredRef{sample: i, artifact: j}
			}
		}
	}
	claims := map[int]*claim{}
	exact, copies := map[declaredRef][]int{}, map[declaredRef][]int{}
	var order []declaredRef
	for k, n := range names {
		base := filepath.Base(n.String())
		ref, isExact := declared[base]
		if !isExact {
			var ok bool
			if ref, ok = declared[base+".gz"]; !ok {
				continue
			}
		}
		if len(exact[ref])+len(copies[ref]) == 0 {
			order = append(order, ref)
		}
		claims[k] = &claim{ref: ref, exact: isExact}
		if isExact {
			exact[ref] = append(exact[ref], k)
		} else {
			copies[ref] = append(copies[ref], k)
		}
	}
	files, rivals := map[declaredRef]int{}, map[declaredRef]int{}
	for _, ref := range order {
		winners, losers := exact[ref], copies[ref]
		if len(winners) == 0 {
			winners, losers = losers, nil
		}
		if len(winners) > 1 {
			rivals[ref] = len(winners) + len(losers)
			for _, k := range append(winners, losers...) {
				claims[k].role, claims[k].rivals = roleAmbiguous, rivals[ref]
			}
			continue
		}
		files[ref] = winners[0]
		claims[winners[0]].role = roleLinked
		for _, k := range losers {
			claims[k].role, claims[k].by = roleShadowed, winners[0]
		}
	}
	return claims, files, rivals
}

func linkByContent(reports []*FileReport, samples []model.Sample, claims map[int]*claim, files map[declaredRef]int, rivals map[declaredRef]int) {
	byLocal := map[int][]declaredRef{}
	byRef := map[declaredRef][]int{}
	var order []declaredRef
	for i, s := range samples {
		for j, a := range s.Artifacts {
			ref := declaredRef{sample: i, artifact: j}
			_, linked := files[ref]
			if linked || rivals[ref] > 0 || a.MD5 == "" || a.Size <= 0 {
				continue
			}
			for k, r := range reports {
				if _, taken := claims[k]; taken || r.MD5 == "" {
					continue
				}
				if strings.EqualFold(r.MD5, a.MD5) && r.Size == a.Size {
					if len(byRef[ref]) == 0 {
						order = append(order, ref)
					}
					byRef[ref] = append(byRef[ref], k)
					byLocal[k] = append(byLocal[k], ref)
				}
			}
		}
	}
	for _, ref := range order {
		locals := byRef[ref]
		contested := len(locals)
		for _, k := range locals {
			contested = max(contested, len(byLocal[k]))
		}
		if contested > 1 {
			rivals[ref] = contested
			for _, k := range locals {
				claims[k] = &claim{ref: ref, role: roleAmbiguous, rivals: contested, byMD5: true}
			}
			continue
		}
		files[ref] = locals[0]
		claims[locals[0]] = &claim{ref: ref, role: roleLinked, byMD5: true}
	}
}

func basesWereCompared(content []model.Assertion) bool {
	for _, a := range content {
		if a.ID == diagnoses.CountMismatch {
			return !a.Skipped
		}
	}
	return false
}

func dropAssertion(r *FileReport, id string) {
	kept := r.Assertions[:0:0]
	for _, a := range r.Assertions {
		if a.ID != id {
			kept = append(kept, a)
		}
	}
	if len(kept) != len(r.Assertions) {
		r.Assertions = kept
		r.finalize()
	}
}

func releaseMatesFoundByContent(reports []*FileReport, samples []model.Sample, claims map[int]*claim, files map[declaredRef]int) {
	foundByContent := map[string]bool{}
	for ref, k := range files {
		if claims[k].byMD5 {
			foundByContent[filepath.Base(samples[ref.sample].Artifacts[ref.artifact].Name.String())] = true
		}
	}
	if len(foundByContent) == 0 {
		return
	}
	for _, r := range reports {
		kept := r.Assertions[:0:0]
		for _, a := range r.Assertions {
			if a.ID == diagnoses.PairMissing && !a.Passed && foundByContent[a.Declared] {
				continue
			}
			kept = append(kept, a)
		}
		if len(kept) != len(r.Assertions) {
			r.Assertions = kept
			r.finalize()
		}
	}
}

// CheckAgainstSource checks the files and then compares them with what the
// source declares, following RELIABILITY.md M15 and M16: the bases of every
// file of a run are the blocking comparison, read_count is matched against
// the readings seen in real runs and is never blocking, a single label on a
// pair is advisory, and a status other than public is blocking. Each file the
// source lists and each file checked appears in the report, linked or not.
//
// A local file stands for the declared file of the same name, or of the same
// name plus .gz, because a locally extracted FASTQ is the case M15 exists for.
// Only an exact name is held to the published MD5 and size. A declared file
// that no name reached is then matched, after the read, to the unclaimed local
// file with the same MD5 and size, which is how a renamed download is found;
// equal MD5 and size already are the integrity check of that file. A name
// always wins over a content match, and two files with the same content for one
// declared file are ambiguous. The files of a run
// that fails get source_run_failed rather than a copy of the run assertion,
// whose observed count is not the count of any one file.
func CheckAgainstSource(ctx context.Context, names []secret.Name, decl Declaration, opts Options) (report Report, err error) {
	start := time.Now()
	defer func() { report.Elapsed = time.Since(start) }()
	links, expected := linkToSource(names, decl)
	reports, err := checkFiles(ctx, names, opts, expected)
	if err != nil {
		return Report{}, err
	}
	EvaluatePairs(reports)
	return Report{Files: reports, Source: links.compare(reports, decl)}, nil
}

// Computed is a file whose facts were already taken by the single read that
// brought it to disk, such as the download of get (SPEC §7, "Single read").
// PairAs, when set, is the name the file pairs under instead of Name: a
// file that superseded another sits in a directory of its own and still
// pairs with the mates beside the name it replaced.
type Computed struct {
	Name   secret.Name
	Result facts.Result
	PairAs secret.Name
}

// CheckComputedAgainstSource is CheckAgainstSource over facts that were
// already computed: no file is opened or read again. The facts must be those
// of the whole file, read in one pass; each file is held to what the source
// declares exactly as CheckAgainstSource holds a file it read.
func CheckComputedAgainstSource(files []Computed, decl Declaration, opts Options) Report {
	names := make([]secret.Name, len(files))
	for i, f := range files {
		names[i] = f.Name
	}
	links, expected := linkToSource(names, decl)
	reports := make([]*FileReport, len(files))
	for i, f := range files {
		reports[i] = reportFromFacts(newReport(f.Name, StatusVerified), f.Result, expected[i], opts)
		reports[i].PairAs = f.PairAs
	}
	EvaluatePairs(reports)
	return Report{Files: reports, Source: links.compare(reports, decl)}
}

type sourceLinks struct {
	claims map[int]*claim
	files  map[declaredRef]int
	rivals map[declaredRef]int
}

func linkToSource(names []secret.Name, decl Declaration) (sourceLinks, []Expected) {
	claims, files, rivals := link(names, decl.Samples)
	expected := make([]Expected, len(names))
	for k, c := range claims {
		if c.role != roleLinked || !c.exact {
			continue
		}
		a := decl.Samples[c.ref.sample].Artifacts[c.ref.artifact]
		expected[k] = Expected{MD5: a.MD5, SHA256: a.SHA256}
		if a.Size > 0 {
			size := a.Size
			expected[k].Size = &size
		}
	}
	return sourceLinks{claims: claims, files: files, rivals: rivals}, expected
}

func (l sourceLinks) compare(reports []*FileReport, decl Declaration) *SourceReport {
	claims, files, rivals := l.claims, l.files, l.rivals
	linkByContent(reports, decl.Samples, claims, files, rivals)
	releaseMatesFoundByContent(reports, decl.Samples, claims, files)

	src := &SourceReport{ID: decl.Source, Accession: decl.Accession, AccessionFrom: decl.From, Assertions: issueAssertions(decl.Issues), Runs: []*RunReport{}}
	where := decl.Source + " " + decl.Accession
	for k, r := range reports {
		c, claimed := claims[k]
		switch {
		case !claimed:
			r.Assertions = append(r.Assertions, newAssertion(diagnoses.SourceFileUnlisted, false, diagnoses.Values{
				Declared: where, Observed: r.Name.String()}))
		case c.role == roleShadowed:
			r.Assertions = append(r.Assertions, newAssertion(diagnoses.SourceFileUnlisted, false, diagnoses.Values{
				Declared: where, Observed: fmt.Sprintf("%s (a copy; %s stands for %s)", r.Name, reports[c.by].Name, declaredName(decl, c.ref))}))
		case c.role == roleAmbiguous:
			r.Assertions = append(r.Assertions, newAssertion(diagnoses.SourceFileAmbiguous, false, diagnoses.Values{
				Declared: declaredName(decl, c.ref), Observed: fmt.Sprint(c.rivals), Detail: decl.Samples[c.ref.sample].Accession}))
		default:
			continue
		}
		r.finalize()
	}

	for i, s := range decl.Samples {
		run := &RunReport{Accession: s.Accession, Layout: s.Layout, Status: s.SourceStatus, Declared: s.Declared, Files: []RunFile{}}
		linked := make([]*FileReport, len(s.Artifacts))
		blocker := ""
		for j, a := range s.Artifacts {
			ref := declaredRef{sample: i, artifact: j}
			rf := RunFile{Name: a.Name, MD5: a.MD5, Size: a.Size}
			if k, ok := files[ref]; ok {
				local := reports[k].Name
				rf.Local = &local
				rf.LinkedBy = LinkedByName
				if claims[k].byMD5 {
					rf.LinkedBy = LinkedByMD5
				}
				linked[j] = reports[k]
			}
			run.Files = append(run.Files, rf)
			switch {
			case rivals[ref] > 0:
				blocker = firstOf(blocker, diagnoses.SourceFileAmbiguous)
			case linked[j] == nil:
				run.Assertions = append(run.Assertions, newAssertion(diagnoses.SourceFileMissing, false, diagnoses.Values{
					Declared: a.Name.String(), Observed: "absent", Detail: s.Accession}))
				blocker = firstOf(blocker, diagnoses.SourceFileMissing)
			default:
				blocker = firstOf(blocker, failedAtOrAbove(linked[j].Assertions, model.Blocking))
			}
		}
		run.Assertions = append([]model.Assertion{statusAssertion(s)}, run.Assertions...)
		content, totals := contentAssertions(s, linked, blocker)
		if basesWereCompared(content) {
			for _, f := range linked {
				if f != nil {
					dropAssertion(f, diagnoses.MateCollapsed)
				}
			}
		}
		run.Assertions = append(run.Assertions, content...)
		run.Measured = totals
		condemn(s.Accession, run.Assertions, linked)
		src.Runs = append(src.Runs, run)
	}
	return src
}

func condemn(accession string, as []model.Assertion, files []*FileReport) {
	for _, a := range as {
		if a.Passed || a.Skipped || (a.ID != diagnoses.CountMismatch && a.ID != diagnoses.SourceStatus) {
			continue
		}
		for _, f := range files {
			if f == nil {
				continue
			}
			f.Assertions = append(f.Assertions, newAssertion(diagnoses.SourceRunFailed, false, diagnoses.Values{
				Declared: "run " + accession + " agrees with the source", Observed: a.ID, Detail: accession}))
			f.finalize()
		}
	}
}

func firstOf(current, candidate string) string {
	if current != "" {
		return current
	}
	return candidate
}

func declaredName(decl Declaration, ref declaredRef) string {
	return decl.Samples[ref.sample].Artifacts[ref.artifact].Name.String()
}

func notDeclared(id string) model.Assertion {
	a := skipped([]string{id}, NotDeclared)[0]
	a.Declared = "not declared"
	return a
}

func statusAssertion(s model.Sample) model.Assertion {
	if s.SourceStatus == "" {
		return notDeclared(diagnoses.SourceStatus)
	}
	return newAssertion(diagnoses.SourceStatus, strings.EqualFold(s.SourceStatus, statusPublic), diagnoses.Values{
		Declared: statusPublic, Observed: s.SourceStatus, Detail: s.Accession})
}

func issueAssertions(issues []model.ValidationIssue) []model.Assertion {
	out := []model.Assertion{}
	for _, issue := range issues {
		id := diagnoses.SourceFieldEmpty
		if issue.Severity == model.Blocking {
			id = diagnoses.SourceRowRejected
		}
		out = append(out, newAssertion(id, false, diagnoses.Values{
			Declared: issue.Code, Observed: issue.Message, Detail: issue.Subject}))
	}
	return out
}

var contentIDs = []string{diagnoses.CountMismatch, diagnoses.ReadCountUnexplained, diagnoses.LayoutMismatch}

type runContent struct {
	records    []int64
	bases      int64
	pairs      [][2]int
	unreadable string
}

func contentAssertions(s model.Sample, linked []*FileReport, blocker string) ([]model.Assertion, *RunTotals) {
	if len(s.Artifacts) == 0 {
		return skipped(contentIDs, NoFilesListed), nil
	}
	if blocker != "" {
		return skipped(contentIDs, blocker), nil
	}
	c := measure(s, linked)
	var totals *RunTotals
	if c.unreadable == "" {
		totals = &RunTotals{Reads: sumOf(c.records), Bases: c.bases}
	}
	var out []model.Assertion
	baseHolds := true
	if s.Declared.BaseCount == nil {
		out = append(out, notDeclared(diagnoses.CountMismatch))
	} else {
		observed := fmt.Sprint(c.bases)
		if c.unreadable != "" {
			observed = "0 (no FASTQ records read in " + c.unreadable + ")"
		}
		baseHolds = c.unreadable == "" && c.bases == *s.Declared.BaseCount
		out = append(out, newAssertion(diagnoses.CountMismatch, baseHolds, diagnoses.Values{
			Declared: fmt.Sprint(*s.Declared.BaseCount), Observed: observed,
			Detail: fmt.Sprintf("bases over the %d file(s) of run %s", len(linked), s.Accession)}))
	}
	switch {
	case !baseHolds:
		out = append(out, skipped([]string{diagnoses.ReadCountUnexplained}, diagnoses.CountMismatch)...)
	case s.Declared.ReadCount == nil:
		out = append(out, notDeclared(diagnoses.ReadCountUnexplained))
	default:
		out = append(out, readCountAssertion(s, c))
	}
	if a, applies := layoutAssertion(s, c); applies {
		out = append(out, a)
	}
	return out, totals
}

func sumOf(counts []int64) int64 {
	var total int64
	for _, n := range counts {
		total += n
	}
	return total
}

func measure(s model.Sample, linked []*FileReport) runContent {
	c := runContent{records: make([]int64, len(linked))}
	type slot [3]int
	stems := map[string]*slot{}
	var order []string
	for j, r := range linked {
		rec, ok := recordsOf(r.Result)
		if !ok && c.unreadable == "" {
			c.unreadable = r.Name.String()
		}
		c.records[j], c.bases = rec.Records, c.bases+rec.Bases
		stem, mate, ok := format.PairKey(s.Artifacts[j].Name)
		if !ok {
			continue
		}
		g, seen := stems[stem]
		if !seen {
			g = &slot{-1, -1, -1}
			stems[stem] = g
			order = append(order, stem)
		}
		g[mate] = j
	}
	for _, stem := range order {
		g := stems[stem]
		if g[1] < 0 || g[2] < 0 {
			continue
		}
		m1, ok1 := pairable(linked[g[1]])
		m2, ok2 := pairable(linked[g[2]])
		if ok1 && ok2 && matesAgree(m1, m2) {
			c.pairs = append(c.pairs, [2]int{g[1], g[2]})
		}
	}
	return c
}

func readCountAssertion(s model.Sample, c runContent) model.Assertion {
	want := *s.Declared.ReadCount
	each := len(c.records) > 0
	var sum int64
	for _, n := range c.records {
		each = each && n == want
		sum += n
	}
	inPair := map[int]bool{}
	var pairsPlusUnpaired int64
	for _, p := range c.pairs {
		inPair[p[0]], inPair[p[1]] = true, true
		pairsPlusUnpaired += c.records[p[0]]
	}
	for j, n := range c.records {
		if !inPair[j] {
			pairsPlusUnpaired += n
		}
	}
	declared := fmt.Sprint(want)
	values := diagnoses.Values{Declared: declared, Detail: s.Accession}
	switch {
	case each:
		values.Observed = declared + " in each file"
	case sum == want:
		values.Observed = declared + ", the sum of the files"
	case len(c.pairs) > 0 && pairsPlusUnpaired == want:
		values.Observed = declared + ", the pairs plus the unpaired files"
	default:
		values.Observed = fmt.Sprintf("per file %s, sum %d, pairs plus unpaired %d", joinCounts(c.records), sum, pairsPlusUnpaired)
		return newAssertion(diagnoses.ReadCountUnexplained, false, values)
	}
	return newAssertion(diagnoses.ReadCountUnexplained, true, values)
}

func joinCounts(counts []int64) string {
	parts := make([]string, len(counts))
	for i, n := range counts {
		parts[i] = fmt.Sprint(n)
	}
	return strings.Join(parts, ", ")
}

func layoutAssertion(s model.Sample, c runContent) (model.Assertion, bool) {
	label := strings.ToUpper(s.Layout)
	paired := len(c.pairs) > 0
	observed := "no pair"
	if paired {
		p := c.pairs[0]
		observed = s.Artifacts[p[0]].Name.String() + " and " + s.Artifacts[p[1]].Name.String()
	}
	values := diagnoses.Values{Declared: label, Observed: observed, Detail: s.Accession}
	switch {
	case label == layoutSingle:
		return newAssertion(diagnoses.LayoutMismatch, !paired, values), true
	case label == layoutPaired && paired:
		return newAssertion(diagnoses.LayoutMismatch, true, values), true
	case label == layoutPaired:
		a := skipped([]string{diagnoses.LayoutMismatch}, NoPair)[0]
		a.Declared, a.Observed = label, observed
		return a, true
	}
	return model.Assertion{}, false
}
