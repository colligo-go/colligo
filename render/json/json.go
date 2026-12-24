// Package json writes the machine-readable documents of Colligo. The
// styling of the text report never reaches it.
package json

import (
	stdjson "encoding/json"
	"io"

	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
	"github.com/colligo-go/colligo/verifier"
)

// GetSchemaVersion is the version of the document colligo get --json writes.
const GetSchemaVersion = 1

type checkDocument struct {
	SchemaVersion int                    `json:"schema_version"`
	Files         []*verifier.FileReport `json:"files"`
	Skipped       []string               `json:"skipped,omitempty"`
	SkippedLinks  []string               `json:"skipped_directory_links,omitempty"`
	Source        *verifier.SourceReport `json:"source,omitempty"`
	ExitCode      int                    `json:"exit_code"`
}

type identifyDocument struct {
	SchemaVersion int                        `json:"schema_version"`
	Files         []*verifier.Identification `json:"files"`
	ExitCode      int                        `json:"exit_code"`
}

// Download is where one declared file of colligo get stands: Error is what
// ended it in this run, Action what the user can do about it.
type Download struct {
	Run    string       `json:"run"`
	Name   secret.Name  `json:"name"`
	Status model.Status `json:"status"`
	Error  string       `json:"error,omitempty"`
	Action string       `json:"action,omitempty"`
}

// Excluded is a run that has files but no line in the samplesheet.
type Excluded struct {
	Run    string `json:"run"`
	Reason string `json:"reason"`
}

// Kept is a samplesheet or lock that get did not write and left as it was.
// Edited is true when it is the one get would write now, changed since.
type Kept struct {
	Name   secret.Name `json:"name"`
	Edited bool        `json:"edited"`
}

// GetDocument is the outcome of colligo get. Complete is true only when
// every declared file is done and nothing blocking was found; Samplesheet
// and Lock name what was written, Removed the outputs of an earlier run
// that no longer held.
type GetDocument struct {
	Accession   string
	Complete    bool
	Downloads   []Download
	Samplesheet *secret.Name
	Lock        *secret.Name
	Removed     []secret.Name
	Kept        []Kept
	Excluded    []Excluded
	Report      verifier.Report
	ExitCode    int
}

type getDocument struct {
	SchemaVersion int                    `json:"schema_version"`
	Accession     string                 `json:"accession"`
	Complete      bool                   `json:"complete"`
	Downloads     []Download             `json:"downloads"`
	Samplesheet   *secret.Name           `json:"samplesheet,omitempty"`
	Lock          *secret.Name           `json:"lock,omitempty"`
	Removed       []secret.Name          `json:"removed,omitempty"`
	Kept          []Kept                 `json:"kept,omitempty"`
	Excluded      []Excluded             `json:"excluded,omitempty"`
	Files         []*verifier.FileReport `json:"files"`
	Source        *verifier.SourceReport `json:"source,omitempty"`
	ExitCode      int                    `json:"exit_code"`
}

func Get(w io.Writer, d GetDocument) error {
	downloads, files := d.Downloads, d.Report.Files
	if downloads == nil {
		downloads = []Download{}
	}
	if files == nil {
		files = []*verifier.FileReport{}
	}
	return encode(w, getDocument{
		SchemaVersion: GetSchemaVersion, Accession: d.Accession, Complete: d.Complete, Downloads: downloads,
		Samplesheet: d.Samplesheet, Lock: d.Lock, Removed: d.Removed, Kept: d.Kept, Excluded: d.Excluded,
		Files: files, Source: d.Report.Source, ExitCode: d.ExitCode})
}

func Check(w io.Writer, r verifier.Report, exitCode int) error {
	return encode(w, checkDocument{
		SchemaVersion: verifier.SchemaVersion, Files: r.Files, Skipped: r.Skipped,
		SkippedLinks: r.SkippedLinks, Source: r.Source, ExitCode: exitCode})
}

func Identify(w io.Writer, r verifier.IdentifyReport) error {
	files := r.Files
	if files == nil {
		files = []*verifier.Identification{}
	}
	return encode(w, identifyDocument{SchemaVersion: verifier.IdentifySchemaVersion, Files: files, ExitCode: r.ExitCode()})
}

func encode(w io.Writer, document any) error {
	enc := stdjson.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(document)
}
