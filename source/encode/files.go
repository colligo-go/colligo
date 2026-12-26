package encode

import (
	"cmp"
	"encoding/json"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
)

const (
	released = "released"
	archived = "archived"
	public   = "public"

	reads      = "reads"
	indexReads = "index reads"

	pairedEnded = "paired-ended"
	singleEnded = "single-ended"

	extension = ".fastq.gz"
)

var md5Pattern = regexp.MustCompile(`^[0-9a-f]{32}$`)

type file struct {
	Accession  string   `json:"accession"`
	Status     string   `json:"status"`
	Output     string   `json:"output_type"`
	Assay      string   `json:"assay_title"`
	RunType    string   `json:"run_type"`
	End        string   `json:"paired_end"`
	Mate       string   `json:"paired_with"`
	IndexOf    []string `json:"index_of"`
	Reads      *int64   `json:"read_count"`
	NotThere   bool     `json:"no_file_available"`
	Address    string   `json:"href"`
	Size       *int64   `json:"file_size"`
	MD5        string   `json:"md5sum"`
	Successors []string `json:"superseded_by"`
	Replicate  struct {
		Library struct {
			Accession string `json:"accession"`
		} `json:"library"`
	} `json:"replicate"`
}

func (f file) status() string {
	switch {
	case f.Status == released:
		return public
	case f.Status == archived && len(f.Successors) > 0:
		return archived + ", superseded by " + path.Base(f.Successors[0])
	}
	return f.Status
}

func (f file) goesWith(mate file) bool {
	return path.Base(f.Mate) == mate.Accession && path.Base(mate.Mate) == f.Accession &&
		f.Output == mate.Output && (f.End == "1" && mate.End == "2" || f.End == "2" && mate.End == "1")
}

type run []file

func (r run) accession() string { return r[0].Accession }

func (r run) paired() bool { return len(r) > 1 && r[0].goesWith(r[1]) }

func (r run) archived() bool {
	return !slices.ContainsFunc(r, func(f file) bool { return f.Status != archived })
}

func (r run) reads() *int64 {
	var sum int64
	for _, f := range r {
		if f.Reads == nil || *f.Reads < 0 {
			return nil
		}
		sum += *f.Reads
	}
	return &sum
}

func (r run) status() string {
	for _, f := range r {
		if f.Status != released && f.Status != archived {
			return f.Status
		}
	}
	if r[0].Output != reads {
		return r[0].Output
	}
	return public
}

func (r run) replacedBy(other run) bool {
	for _, f := range r {
		for _, successor := range f.Successors {
			if other.has(successor) {
				return true
			}
		}
	}
	library, count, others := r[0].Replicate.Library.Accession, r.reads(), other.reads()
	return library != "" && library == other[0].Replicate.Library.Accession &&
		count != nil && others != nil && *count > 0 && *count == *others
}

func (r run) has(link string) bool {
	return slices.ContainsFunc(r, func(f file) bool { return f.Accession == path.Base(link) })
}

func parseSearch(body []byte) ([]file, []model.ValidationIssue, error) {
	var answer struct {
		Records []json.RawMessage `json:"@graph"`
		Total   int               `json:"total"`
	}
	if err := json.Unmarshal(body, &answer); err != nil || answer.Records == nil {
		return nil, nil, refused(model.SourceNotTabular, "the body is not the JSON of a search", nil)
	}
	if len(answer.Records) != answer.Total {
		return nil, nil, refused(model.SourceNotTabular, fmt.Sprintf("the answer has %d of the %d files that it says", len(answer.Records), answer.Total), nil)
	}
	var files []file
	var issues []model.ValidationIssue
	seen := map[string]bool{}
	for i, record := range answer.Records {
		var f file
		err := json.Unmarshal(record, &f)
		subject := f.Accession
		if !filePattern.MatchString(subject) {
			subject = fmt.Sprintf("file %d", i+1)
		}
		switch {
		case err != nil:
			issues = append(issues, blocking("bad_record", subject, "a field of the record is of another type"))
		case subject != f.Accession:
			issues = append(issues, blocking("bad_accession", subject, "accession is not the number of a file"))
		case f.Status == "" || f.Output == "":
			issues = append(issues, blocking("empty_field", subject, "status or output_type is empty"))
		case seen[subject]:
			issues = append(issues, blocking("duplicate_file", subject, "the file appears more than once"))
		default:
			seen[subject] = true
			files = append(files, f)
		}
	}
	slices.SortFunc(files, func(a, b file) int { return cmp.Compare(a.Accession, b.Accession) })
	return files, issues, nil
}

func runsOf(files []file) []run {
	listed := map[string]file{}
	for _, f := range files {
		listed[f.Accession] = f
	}
	var runs []run
	for _, f := range files {
		mate, found := listed[path.Base(f.Mate)]
		paired := found && f.goesWith(mate)
		switch {
		case f.Output == indexReads || paired && f.End == "2":
		case paired:
			runs = append(runs, run{f, mate})
		default:
			runs = append(runs, run{f})
		}
	}
	for _, f := range files {
		if f.Output != indexReads {
			continue
		}
		i := slices.IndexFunc(runs, func(r run) bool { return slices.ContainsFunc(f.IndexOf, r.has) })
		if i < 0 {
			runs = append(runs, run{f})
			continue
		}
		runs[i] = append(runs[i], f)
	}
	return runs
}

func (s *Source) divide(experiment string, runs []run) (taken, setAside []model.Sample, issues []model.ValidationIssue) {
	var current []run
	for _, r := range runs {
		if r.status() == public && !r.archived() {
			current = append(current, r)
		}
	}
	for _, r := range runs {
		sample, found, usable := s.sampleOf(experiment, r)
		switch {
		case r.status() != public:
			setAside = append(setAside, sample)
		case r.archived() && len(current) > 0:
			if i := slices.IndexFunc(current, r.replacedBy); i >= 0 {
				sample.ReplacedBy = current[i].accession()
			}
			if len(sample.Artifacts) == 0 {
				sample.SourceStatus = archived
			}
			setAside = append(setAside, sample)
		case !r.paired() && (r[0].RunType == pairedEnded || r[0].Mate != ""):
			issues = append(issues, blocking("no_mate", r.accession(), "the file is one read of a pair, and the other read is not listed with it"))
		default:
			issues = append(issues, found...)
			if usable {
				taken = append(taken, sample)
			}
		}
	}
	return taken, setAside, issues
}

func (s *Source) sampleOf(experiment string, r run) (model.Sample, []model.ValidationIssue, bool) {
	first := r[0]
	strategy, material := libraryOf(first.Assay)
	sample := model.Sample{
		ID:              first.Accession,
		ExperimentID:    experiment,
		Accession:       first.Accession,
		Layout:          layoutOf(first.RunType),
		LibraryStrategy: strategy,
		LibrarySource:   material,
		SourceStatus:    r.status(),
		Declared:        model.RunCounts{ReadCount: r.reads()},
	}
	if slices.ContainsFunc(r, func(f file) bool { return f.NotThere }) {
		return sample, append([]model.ValidationIssue{advisory("no_file", first.Accession, "the portal has no file to give, as for data under controlled access")}, emptyFields(sample)...), true
	}
	var defects []model.ValidationIssue
	for i, f := range r {
		artifact, bad := s.artifactOf(first.Accession, f)
		defects = append(defects, bad...)
		if r.paired() && i < 2 {
			artifact.Name = secret.NewName(first.Accession + "_" + f.End + extension)
			artifact.PairID = first.Accession
		}
		sample.Artifacts = append(sample.Artifacts, artifact)
	}
	if len(defects) > 0 {
		sample.Artifacts = nil
		return sample, defects, false
	}
	return sample, emptyFields(sample), true
}

func emptyFields(sample model.Sample) []model.ValidationIssue {
	var notes []model.ValidationIssue
	if sample.Layout == "" {
		notes = append(notes, advisory("empty_field", sample.Accession, "run_type is empty"))
	}
	if sample.Declared.ReadCount == nil {
		notes = append(notes, advisory("empty_field", sample.Accession, "read_count is empty"))
	}
	return notes
}

func (s *Source) artifactOf(run string, f file) (model.Artifact, []model.ValidationIssue) {
	var defects []model.ValidationIssue
	artifact := model.Artifact{
		URL:          s.base.Join(nil, f.Address),
		Name:         secret.NewName(f.Accession + extension),
		MD5:          f.MD5,
		Format:       "fastq",
		SourceStatus: f.status(),
	}
	if artifact.URL.Base() == (secret.Name{}) {
		defects = append(defects, blocking("bad_url", run, "href of "+f.Accession+" does not lead to a file"))
	}
	if !md5Pattern.MatchString(f.MD5) {
		defects = append(defects, blocking("bad_md5", run, "md5sum of "+f.Accession+" is not 32 hex digits"))
	}
	if f.Size == nil || *f.Size < 0 {
		defects = append(defects, blocking("bad_number", run, "file_size of "+f.Accession+" is not a non-negative integer"))
	} else {
		artifact.Size = *f.Size
	}
	if f.Reads != nil && *f.Reads < 0 {
		defects = append(defects, blocking("bad_number", run, "read_count of "+f.Accession+" is not a non-negative integer"))
	}
	return artifact, defects
}

func layoutOf(runType string) string {
	switch runType {
	case pairedEnded:
		return "PAIRED"
	case singleEnded:
		return "SINGLE"
	}
	return ""
}

func libraryOf(assay string) (strategy, material string) {
	switch {
	case strings.HasSuffix(assay, "scRNA-seq"), strings.HasSuffix(assay, "snRNA-seq"):
		return "RNA-Seq", "TRANSCRIPTOMIC SINGLE CELL"
	case strings.HasSuffix(assay, " RNA-seq"):
		return "RNA-Seq", "TRANSCRIPTOMIC"
	case strings.HasSuffix(assay, "ChIP-seq"):
		return "ChIP-Seq", "GENOMIC"
	}
	return assay, ""
}

func blocking(code, subject, message string) model.ValidationIssue {
	return model.ValidationIssue{Severity: model.Blocking, Code: code, Subject: subject, Message: message}
}

func advisory(code, subject, message string) model.ValidationIssue {
	return model.ValidationIssue{Severity: model.Advisory, Code: code, Subject: subject, Message: message}
}
