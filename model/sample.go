package model

// Experiment is what a source was asked for: a study, a run, or the release of a
// reference. ID is its accession, in the one form that the adapter gives it.
type Experiment struct {
	ID     string `json:"id"`
	Source string `json:"source"`
}

// RunCounts are the totals the source declares for a whole run, summed over
// every file of the run. They are not per-file values. A nil count is one the
// source left empty: not declared, which is not the same as zero.
type RunCounts struct {
	ReadCount *int64 `json:"read_count"`
	BaseCount *int64 `json:"base_count"`
}

// Sample is one run as the source describes it. Layout and what the library is
// are the source's own labels and are not verified against the files. GEOSample
// is the GSM that the run is of, empty when the run is not of GEO.
type Sample struct {
	ID              string `json:"id"`
	ExperimentID    string `json:"experiment_id"`
	Accession       string `json:"accession"`
	GEOSample       string `json:"geo_sample"`
	Layout          string `json:"layout"`
	LibraryStrategy string `json:"library_strategy"`
	LibrarySource   string `json:"library_source"`
	SourceStatus    string `json:"source_status"`
	// ReplacedBy is the run that the source lists in the place of this one, with
	// the same reads. It is empty when there is none.
	ReplacedBy string     `json:"replaced_by"`
	Declared   RunCounts  `json:"declared"`
	Artifacts  []Artifact `json:"artifacts"`
}
