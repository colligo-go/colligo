package model

// Assertion is one thing that was asked of a file. Mode is the way to fail that
// it looks for (docs/RELIABILITY.md §2). One that is Skipped was not asked, which
// is not the same as Passed, and SkippedBy says why.
type Assertion struct {
	ID          string   `json:"id"`
	Mode        string   `json:"mode"`
	Severity    Severity `json:"severity"`
	Passed      bool     `json:"passed"`
	Skipped     bool     `json:"skipped,omitempty"`
	SkippedBy   string   `json:"skipped_by,omitempty"`
	Declared    string   `json:"declared"`
	Observed    string   `json:"observed"`
	Observation string   `json:"observation,omitempty"`
	Cause       string   `json:"probable_cause,omitempty"`
	Action      string   `json:"suggested_action,omitempty"`
}
