package manifest

import (
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"strconv"
	"strings"

	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/internal/lockfile"
	"github.com/colligo-go/colligo/secret"
)

// What a table is written as, and the extension of its file.
const (
	TSV  = "tsv"
	CSV  = "csv"
	JSON = "json"
)

const (
	// SidecarSuffix names the sidecar after the table it goes beside.
	SidecarSuffix = ".custody.json"
	tableVersion  = 1
)

type row struct {
	Experiment        string          `json:"experiment"`
	Sample            string          `json:"sample"`
	Name              secret.Name     `json:"name"`
	Format            string          `json:"format"`
	Size              *int64          `json:"size"`
	Reads             *int64          `json:"reads"`
	Bases             *int64          `json:"bases"`
	CustodyState      string          `json:"custody_state"`
	LastVerifiedAt    string          `json:"last_verified_at"`
	VerifiedFraction  float64         `json:"verified_fraction"`
	SourceChecksum    string          `json:"source_checksum"`
	Signals           []string        `json:"signals"`
	Incomplete        string          `json:"incomplete"`
	Source            string          `json:"source"`
	URL               secret.Endpoint `json:"url"`
	MD5               string          `json:"md5"`
	SHA256            string          `json:"sha256"`
	BLAKE3Root        string          `json:"blake3_root"`
	Assembly          string          `json:"assembly"`
	Release           string          `json:"release"`
	ReleaseConfidence string          `json:"release_confidence"`
	ChromosomeNaming  string          `json:"chromosome_naming"`
	DerivedFrom       []string        `json:"derived_from"`
	Builder           string          `json:"builder"`
	BuilderVersion    string          `json:"builder_version"`
}

var columns = []string{"experiment", "sample", "name", "format", "size", "reads", "bases", "custody_state", "last_verified_at", "verified_fraction", "source_checksum", "signals", "incomplete",
	"source", "url", "md5", "sha256", "blake3_root", "assembly", "release", "release_confidence", "chromosome_naming", "derived_from", "builder", "builder_version"}

func (r row) cells() []string {
	return []string{r.Experiment, r.Sample, r.Name.String(), r.Format, count(r.Size), count(r.Reads), count(r.Bases), r.CustodyState, r.LastVerifiedAt, strconv.FormatFloat(r.VerifiedFraction, 'f', -1, 64), r.SourceChecksum, strings.Join(r.Signals, ";"), r.Incomplete,
		r.Source, r.URL.String(), r.MD5, r.SHA256, r.BLAKE3Root, r.Assembly, r.Release, r.ReleaseConfidence, r.ChromosomeNaming, strings.Join(r.DerivedFrom, ";"), r.Builder, r.BuilderVersion}
}

func count(n *int64) string {
	if n == nil {
		return ""
	}
	return strconv.FormatInt(*n, 10)
}

func (m Manifest) rows() []row {
	incomplete, references, derived, names := map[string]string{}, map[string]Reference{}, map[string]Derived{}, map[string]string{}
	for _, s := range m.Incomplete {
		incomplete[s.Experiment] = s.Reason
	}
	for _, r := range m.References {
		references[r.ID] = r
	}
	for _, d := range m.Derived {
		derived[d.ID] = d
	}
	for _, f := range m.Files {
		names[f.ID] = f.Name.String()
	}
	rows := make([]row, len(m.Files))
	for i, f := range m.Files {
		reference, made := references[f.ID], derived[f.ID]
		rows[i] = row{Experiment: f.Experiment, Sample: f.Sample, Name: f.Name, Format: f.Format, Size: f.Size, Reads: f.Reads, Bases: f.Bases,
			CustodyState: f.CustodyState, LastVerifiedAt: f.LastVerifiedAt, VerifiedFraction: f.VerifiedFraction, SourceChecksum: f.SourceChecksum, Signals: []string{}, Incomplete: incomplete[f.Experiment],
			Source: f.Source, URL: f.URL, MD5: f.MD5, SHA256: f.SHA256, BLAKE3Root: f.BLAKE3Root,
			Assembly: reference.Assembly, Release: reference.Release, ReleaseConfidence: reference.ReleaseConfidence, ChromosomeNaming: reference.ChromosomeNaming,
			DerivedFrom: []string{}, Builder: made.Builder, BuilderVersion: made.BuilderVersion}
		for _, s := range f.Signals {
			rows[i].Signals = append(rows[i].Signals, s.Signal+":"+s.Source)
		}
		for _, p := range made.Parents {
			parent, listed := names[p.ID]
			if !listed {
				parent = "blake3:" + p.BLAKE3Root
			}
			rows[i].DerivedFrom = append(rows[i].DerivedFrom, parent)
		}
	}
	return rows
}

func (m Manifest) table(kind string) ([]byte, error) {
	rows := m.rows()
	if kind == JSON {
		return indented(struct {
			SchemaVersion int    `json:"schema_version"`
			StudyID       string `json:"study_id"`
			Files         []row  `json:"files"`
		}{tableVersion, m.StudyID, rows})
	}
	var out bytes.Buffer
	table := csv.NewWriter(&out)
	if kind == TSV {
		table.Comma = '\t'
	}
	lines := [][]string{columns}
	for _, r := range rows {
		lines = append(lines, r.cells())
	}
	err := table.WriteAll(lines)
	return out.Bytes(), err
}

type sidecar struct {
	SchemaVersion  int            `json:"schema_version"`
	StudyID        string         `json:"study_id"`
	Classification string         `json:"classification"`
	Redacted       bool           `json:"redacted"`
	CreatedAt      string         `json:"created_at"`
	Tool           Tool           `json:"tool"`
	Table          written        `json:"table"`
	Custody        map[string]int `json:"custody"`
	Complete       bool           `json:"complete"`
	Incomplete     []Shortfall    `json:"incomplete"`
	LeftOut        []LeftOut      `json:"left_out"`
}

type written struct {
	Name   secret.Name `json:"name"`
	Rows   int         `json:"rows"`
	SHA256 string      `json:"sha256"`
}

func (m Manifest) sidecar(name secret.Name, table []byte) sidecar {
	sum := sha256.Sum256(table)
	out := sidecar{SchemaVersion: tableVersion, StudyID: m.StudyID, Classification: m.Classification, Redacted: m.Redacted, CreatedAt: m.CreatedAt, Tool: m.Tool,
		Table: written{Name: name.Base(), Rows: len(m.Files), SHA256: hex.EncodeToString(sum[:])}, Custody: map[string]int{}, Complete: len(m.Incomplete) == 0, Incomplete: m.Incomplete, LeftOut: m.LeftOut}
	for _, f := range m.Files {
		out.Custody[f.CustodyState]++
	}
	return out
}

// WriteTable writes the files of m at name as a table of kind, and beside it the
// sidecar that says of which study it is and what that study goes without. A file
// there that is not as colligo wrote it is kept, and is an error.
func (m Manifest) WriteTable(name secret.Name, kind string) error {
	beside := name.WithSuffix(SidecarSuffix)
	if err := replaceableTable(name, beside); err != nil {
		return err
	}
	if err := m.unwritable(); err != nil {
		return err
	}
	table, err := m.table(kind)
	if err != nil {
		return err
	}
	said, err := indented(m.sidecar(name, table))
	if err != nil {
		return err
	}
	if err := fsaccess.WriteAtomically(fsaccess.OS{}, name, table); err != nil {
		return fmt.Errorf("%s was not written: %w", name, err)
	}
	if err := fsaccess.WriteAtomically(fsaccess.OS{}, beside, said); err != nil {
		return errors.Join(fmt.Errorf("%s was not written, and a table is not left without it: %w", beside, err), fsaccess.OS{}.Remove(name.Raw))
	}
	return nil
}

func replaceableTable(name, beside secret.Name) error {
	sum, err := sumOf(name)
	if err != nil {
		return err
	}
	said, err := contents(beside, MaxBytes)
	switch {
	case errors.Is(err, fs.ErrNotExist) && sum == "":
		return nil
	case errors.Is(err, fs.ErrNotExist):
		return &lockfile.PlaceError{Name: name, Reason: "is there and was not replaced: no " + SidecarSuffix + " beside it says that colligo export wrote it"}
	case err != nil:
		return err
	}
	var kept struct {
		SchemaVersion int                     `json:"schema_version"`
		Table         struct{ SHA256 string } `json:"table"`
	}
	switch err := json.Unmarshal(said, &kept); {
	case err != nil || kept.SchemaVersion == 0 || kept.Table.SHA256 == "":
		return &lockfile.PlaceError{Name: beside, Reason: "is there and was not replaced: it is not one that colligo export wrote"}
	case sum != "" && sum != kept.Table.SHA256:
		return &lockfile.PlaceError{Name: name, Reason: "is there and was not replaced: it changed since colligo export wrote it"}
	}
	return nil
}

func sumOf(name secret.Name) (string, error) {
	f, err := fsaccess.Open(name.Raw)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("%s: %w", name, err)
	}
	defer f.Close()
	sum := sha256.New()
	if _, err := io.Copy(sum, f); err != nil {
		return "", fmt.Errorf("%s: %w", name, err)
	}
	return hex.EncodeToString(sum.Sum(nil)), nil
}
