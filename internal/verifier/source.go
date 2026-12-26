package verifier

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/colligo-go/colligo/internal/diagnoses"
	"github.com/colligo-go/colligo/internal/facts"
	"github.com/colligo-go/colligo/internal/format"
	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/internal/library"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
)

const (
	NotDeclared   = "not_declared"
	NoFilesListed = "no_files_listed"
	NoReadOrder   = "no_read_order"
	MateRepeated  = "mate_repeated"
	NoPair        = "no_pair"
	NoExtractor   = "no_extractor"
	NotDerived    = "not_derived"
	NotListed     = "not_listed"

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
	From string
	// Type and Chemistry are the ones that the study gives the experiment
	// (DESIGN.md §4), empty when it gives none.
	Type      string
	Chemistry string
	Samples   []model.Sample
	Issues    []model.ValidationIssue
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

// RunFile is one file of a run, and SourceName its name at the source when that
// is another. Local is nil when no checked file stands for it, and LinkedBy then
// is empty; otherwise LinkedBy says whether its name or its content matched.
type RunFile struct {
	Name       secret.Name  `json:"name"`
	SourceName secret.Name  `json:"-"`
	Local      *secret.Name `json:"local"`
	LinkedBy   string       `json:"linked_by,omitempty"`
	MD5        string       `json:"md5,omitempty"`
	Size       int64        `json:"size"`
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
	roleOfRun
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
	declared := map[fsaccess.Key]declaredRef{}
	for i, s := range samples {
		for j, a := range s.Artifacts {
			for _, base := range []secret.Name{a.Name.Base(), a.URL.Base()} {
				if _, seen := declared[fsaccess.KeyOf(base.Raw)]; !seen && base != (secret.Name{}) {
					declared[fsaccess.KeyOf(base.Raw)] = declaredRef{sample: i, artifact: j}
				}
			}
		}
	}
	claims := map[int]*claim{}
	exact, copies := map[declaredRef][]int{}, map[declaredRef][]int{}
	var order []declaredRef
	for k, n := range names {
		base := n.Base()
		ref, isExact := declared[fsaccess.KeyOf(base.Raw)]
		if !isExact {
			var ok bool
			if ref, ok = declared[fsaccess.KeyOf(base.WithSuffix(".gz").Raw)]; !ok {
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

func filesOfWithdrawnRuns(reports []*FileReport, samples []model.Sample, claims map[int]*claim) map[int][]*FileReport {
	withdrawn := map[fsaccess.Key]int{}
	for i, s := range samples {
		if status := statusAssertion(s); !status.Passed && !status.Skipped {
			withdrawn[fsaccess.KeyOf(secret.NewName(s.Accession).Raw)] = i
		}
	}
	files := map[int][]*FileReport{}
	for k, r := range reports {
		i, named := withdrawn[format.RunKey(r.Name)]
		c, claimed := claims[k]
		if !named || claimed && c.role == roleLinked {
			continue
		}
		files[i] = append(files[i], r)
		if !claimed {
			claims[k] = &claim{ref: declaredRef{sample: i}, role: roleOfRun}
		}
	}
	return files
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
	foundByContent := map[fsaccess.Key]bool{}
	for ref, k := range files {
		if claims[k].byMD5 {
			foundByContent[fsaccess.KeyOf(samples[ref.sample].Artifacts[ref.artifact].Name.Base().Raw)] = true
		}
	}
	for _, r := range reports {
		if mate, ok := format.MateName(r.Name); ok && foundByContent[fsaccess.KeyOf(mate.Raw)] {
			dropAssertion(r, diagnoses.PairMissing)
		}
	}
}

// CheckAgainstSource compares the files with what the source declares
// (RELIABILITY.md M15 and M16). A local file stands for the declared one of its
// name, here or at the source, with or without .gz, or of its MD5 and size.
func CheckAgainstSource(ctx context.Context, names []secret.Name, decl Declaration, opts Options) (report Report, err error) {
	start := time.Now()
	defer func() { report.Elapsed = time.Since(start) }()
	links, expected := linkToSource(names, decl)
	reports, err := checkFiles(ctx, names, opts, expected)
	if err != nil {
		return Report{}, err
	}
	for k, c := range links.claims {
		if c.role == roleLinked {
			reports[k].PairAs = names[k].Dir().Join(artifactOf(decl, c.ref).Name.Base())
		}
	}
	EvaluatePairs(reports)
	return Report{Files: reports, Source: links.compare(reports, decl)}, nil
}

// CheckRuns judges the runs without their files: by what the source declares of
// them, and by the facts that the study kept of the BarcodeRead of each one, by
// its accession. A run without them is not held to the chemistry.
func CheckRuns(decl Declaration, kept map[string]facts.Result) Report {
	src := &SourceReport{ID: decl.Source, Accession: decl.Accession}
	for _, s := range decl.Samples {
		run := reportOfRun(decl, s)
		if read1, ok := kept[s.Accession]; ok && decl.Chemistry != "" {
			run.Assertions = append(run.Assertions, chemistryAssertion(decl.Chemistry, s.Accession, read1))
		}
		src.Runs = append(src.Runs, run)
	}
	return Report{Source: src}
}

// Computed is a file whose facts were already taken, by the read that brought
// it to disk. PairAs, when set, is the name it pairs under instead of Name, and
// Format is what the source says, which counts when no extractor reads it.
type Computed struct {
	Name   secret.Name
	Result facts.Result
	PairAs secret.Name
	Format string
}

// CheckComputedAgainstSource is CheckAgainstSource over facts already
// computed: no file is opened. They must come from one read of the whole file.
func CheckComputedAgainstSource(files []Computed, decl Declaration, opts Options) Report {
	names := make([]secret.Name, len(files))
	for i, f := range files {
		names[i] = f.Name
	}
	links, expected := linkToSource(names, decl)
	reports := make([]*FileReport, len(files))
	for i, f := range files {
		judged := opts
		if format.Unread(f.Format) {
			judged.Format = f.Format
		}
		reports[i] = reportFromFacts(newReport(f.Name, StatusVerified), f.Result, expected[i], judged)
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
		a := artifactOf(decl, c.ref)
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
	unlinked := filesOfWithdrawnRuns(reports, decl.Samples, claims)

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
				Declared: where, Observed: fmt.Sprintf("%s (a copy; %s stands for %s)", r.Name, reports[c.by].Name, declaredName(artifactOf(decl, c.ref)))}))
		case c.role == roleAmbiguous:
			r.Assertions = append(r.Assertions, newAssertion(diagnoses.SourceFileAmbiguous, false, diagnoses.Values{
				Declared: declaredName(artifactOf(decl, c.ref)), Observed: fmt.Sprint(c.rivals), Detail: decl.Samples[c.ref.sample].Accession}))
		default:
			continue
		}
		r.finalize()
	}

	for i, s := range decl.Samples {
		run := reportOfRun(decl, s)
		linked := make([]*FileReport, len(s.Artifacts))
		blocker := ""
		for j, a := range s.Artifacts {
			ref := declaredRef{sample: i, artifact: j}
			rf := RunFile{Name: a.Name, SourceName: sourceName(a), MD5: a.MD5, Size: a.Size}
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
					Declared: declaredName(a), Observed: "absent", Detail: s.Accession}))
				blocker = firstOf(blocker, diagnoses.SourceFileMissing)
			default:
				blocker = firstOf(blocker, uncountable(linked[j].Assertions))
			}
		}
		content, totals := contentAssertions(s, linked, blocker)
		if s.Declared.BaseCount != nil && basesWereCompared(content) {
			for _, f := range linked {
				if f != nil {
					dropAssertion(f, diagnoses.MateCollapsed)
				}
			}
		}
		run.Assertions = append(run.Assertions, content...)
		if decl.Chemistry != "" {
			run.Assertions = append(run.Assertions, chemistryOfRun(decl.Chemistry, s, linked))
		}
		run.Measured = totals
		condemn(s.Accession, run.Assertions, append(linked, unlinked[i]...))
		src.Runs = append(src.Runs, run)
	}
	return src
}

func uncountable(as []model.Assertion) string {
	if slices.ContainsFunc(as, func(a model.Assertion) bool { return a.SkippedBy == NoExtractor }) {
		return NoExtractor
	}
	return failedAtOrAbove(as, model.Blocking)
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

func artifactOf(decl Declaration, ref declaredRef) model.Artifact {
	return decl.Samples[ref.sample].Artifacts[ref.artifact]
}

func declaredName(a model.Artifact) string {
	if listed := sourceName(a); listed != (secret.Name{}) {
		return fmt.Sprintf("%s (%s at the source)", a.Name, listed)
	}
	return a.Name.String()
}

func sourceName(a model.Artifact) secret.Name {
	listed := a.URL.Base()
	if fsaccess.KeyOf(listed.Raw) == fsaccess.KeyOf(a.Name.Base().Raw) {
		return secret.Name{}
	}
	return listed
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

func reportOfRun(decl Declaration, s model.Sample) *RunReport {
	run := &RunReport{Accession: s.Accession, Layout: s.Layout, Status: s.SourceStatus, Declared: s.Declared, Files: []RunFile{}, Assertions: []model.Assertion{statusAssertion(s)}}
	if a, applies := archivedAssertion(decl, s); applies {
		run.Assertions = append(run.Assertions, a)
	}
	if decl.Type != "" {
		labelled := s.LibraryStrategy + s.LibrarySource
		if s.LibraryStrategy != "" && s.LibrarySource != "" {
			labelled = s.LibraryStrategy + " (" + s.LibrarySource + ")"
		}
		run.Assertions = append(run.Assertions, newAssertion(diagnoses.LibraryMismatch, !library.Contradicts(decl.Type, s), diagnoses.Values{
			Declared: decl.Type, Observed: labelled, Detail: s.Accession}))
	}
	if decl.Chemistry != "" {
		run.Assertions = append(run.Assertions, barcodeReadAssertion(decl.Chemistry, s))
	}
	return run
}

func archivedAssertion(decl Declaration, s model.Sample) (model.Assertion, bool) {
	if s.ReplacedBy != "" && slices.ContainsFunc(decl.Samples, func(other model.Sample) bool { return other.Accession == s.ReplacedBy }) {
		return newAssertion(diagnoses.SourceRunReplaced, false, diagnoses.Values{
			Declared: s.ReplacedBy, Observed: s.Accession, Detail: s.Accession}), true
	}
	if !strings.EqualFold(s.SourceStatus, statusPublic) {
		return model.Assertion{}, false
	}
	for _, a := range s.Artifacts {
		if a.SourceStatus != "" && !strings.EqualFold(a.SourceStatus, statusPublic) {
			return newAssertion(diagnoses.SourceArchived, false, diagnoses.Values{
				Declared: statusPublic, Observed: a.SourceStatus, Detail: s.Accession}), true
		}
	}
	return model.Assertion{}, false
}

func issueAssertions(issues []model.ValidationIssue) []model.Assertion {
	out := []model.Assertion{}
	for _, issue := range issues {
		id := diagnoses.SourceFieldEmpty
		switch {
		case issue.Severity == model.Blocking:
			id = diagnoses.SourceRowRejected
		case issue.Code == diagnoses.SourceAccessionUnlisted, issue.Code == diagnoses.SourceRunsSetAside:
			id = issue.Code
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
	switch {
	case s.Declared.BaseCount == nil && s.Declared.ReadCount != nil && !published(s, linked) && !readCountAssertion(s, c).Passed:
		baseHolds = false
		out = append(out, newAssertion(diagnoses.CountMismatch, false, diagnoses.Values{
			Declared: fmt.Sprint(*s.Declared.ReadCount), Observed: joinCounts(c.records, " + ") + " reads",
			Detail: fmt.Sprintf("over the %d file(s) of run %s", len(linked), s.Accession)}))
	case s.Declared.BaseCount == nil:
		out = append(out, notDeclared(diagnoses.CountMismatch))
	default:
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

func published(s model.Sample, linked []*FileReport) bool {
	for j, f := range linked {
		if want := s.Artifacts[j].MD5; want == "" || !strings.EqualFold(want, f.MD5) {
			return false
		}
	}
	return true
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
	stems := map[fsaccess.Key]*slot{}
	var order []fsaccess.Key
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
		key := fsaccess.KeyOf(stem.Raw)
		g, seen := stems[key]
		if !seen {
			g = &slot{-1, -1, -1}
			stems[key] = g
			order = append(order, key)
		}
		g[mate] = j
	}
	for _, key := range order {
		g := stems[key]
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
		values.Observed = fmt.Sprintf("per file %s, sum %d, pairs plus unpaired %d", joinCounts(c.records, ", "), sum, pairsPlusUnpaired)
		return newAssertion(diagnoses.ReadCountUnexplained, false, values)
	}
	return newAssertion(diagnoses.ReadCountUnexplained, true, values)
}

func joinCounts(counts []int64, by string) string {
	parts := make([]string, len(counts))
	for i, n := range counts {
		parts[i] = fmt.Sprint(n)
	}
	return strings.Join(parts, by)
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
