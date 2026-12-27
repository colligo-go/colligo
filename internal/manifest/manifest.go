package manifest

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"time"
	"unicode/utf8"

	"github.com/colligo-go/colligo/internal/buildinfo"
	"github.com/colligo-go/colligo/internal/facts"
	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/internal/lockfile"
	"github.com/colligo-go/colligo/secret"
)

const (
	SchemaVersion = 1
	// OutboardSuffix names the folder of the outboards after the manifest they
	// go with.
	OutboardSuffix = ".outboard"
	// MaxBytes is the largest manifest that is written or read, one of about
	// 300 thousand files.
	MaxBytes = 256 << 20
)

// Manifest is what a study holds, written for who receives a copy of its files
// (SPEC §13).
type Manifest struct {
	SchemaVersion  int         `json:"schema_version"`
	StudyID        string      `json:"study_id"`
	Classification string      `json:"classification"`
	Redacted       bool        `json:"redacted"`
	CreatedAt      string      `json:"created_at"`
	Tool           Tool        `json:"tool"`
	Files          []File      `json:"files"`
	Derived        []Derived   `json:"derived"`
	References     []Reference `json:"references"`
	LeftOut        []LeftOut   `json:"left_out"`
	Incomplete     []Shortfall `json:"incomplete"`
}

// File is a file of the study, whose name is relative to one folder. Without a
// BLAKE3Root the study never read it, and only its custody is known. Outboard
// is the file, relative to the manifest, that tells which group differs.
type File struct {
	ID               string          `json:"id"`
	Name             secret.Name     `json:"name"`
	Source           string          `json:"source"`
	Experiment       string          `json:"experiment"`
	Sample           string          `json:"sample"`
	URL              secret.Endpoint `json:"url,omitzero"`
	Size             *int64          `json:"size,omitempty"`
	Format           string          `json:"format,omitempty"`
	GroupSize        int64           `json:"group_size"`
	BLAKE3Root       string          `json:"blake3_root,omitempty"`
	Outboard         string          `json:"outboard,omitempty"`
	MD5              string          `json:"md5,omitempty"`
	SHA256           string          `json:"sha256,omitempty"`
	Reads            *int64          `json:"reads,omitempty"`
	Bases            *int64          `json:"bases,omitempty"`
	CustodyState     string          `json:"custody_state"`
	VerifiedFraction float64         `json:"verified_fraction"`
	SourceChecksum   string          `json:"source_checksum,omitempty"`
	Signals          []Signal        `json:"signals,omitempty"`
	LastVerifiedAt   string          `json:"last_verified_at,omitempty"`
}

// What the source of a file published to compare it with, when that was neither
// an MD5 nor a SHA-256: a sum of 16 bits, or nothing.
const (
	WeakChecksum = "weak"
	NoChecksum   = "none"
)

// SourceChecksum returns WeakChecksum or NoChecksum, and nothing for a file whose
// source published an MD5 or a SHA-256.
func SourceChecksum(md5, sha256, bsdSum string) string {
	switch {
	case md5 != "" || sha256 != "":
		return ""
	case bsdSum != "":
		return WeakChecksum
	}
	return NoChecksum
}

// Signal is what Source observed of the content of a file after the pipeline of
// the study (CONTRACT.md §4), and no read of the file can tell.
type Signal struct {
	Signal string `json:"signal"`
	Source string `json:"source"`
}

// Reference is what the study knows of a file of a reference release, by the ID
// of that file.
type Reference struct {
	ID                string `json:"file_id"`
	Kind              string `json:"asset_kind"`
	Assembly          string `json:"assembly"`
	Release           string `json:"release,omitempty"`
	ReleaseConfidence string `json:"release_confidence"`
	ChromosomeNaming  string `json:"chromosome_naming,omitempty"`
	SeqcolDigest      string `json:"seqcol_digest,omitempty"`
	CoordDigest       string `json:"coord_digest,omitempty"`
}

// Derived is how a file of the study was made, by the ID of that file. ParamsHash
// stands for how the builder was run, and a restricted study leaves it out.
type Derived struct {
	ID             string   `json:"file_id"`
	Classification string   `json:"classification"`
	Builder        string   `json:"builder"`
	BuilderVersion string   `json:"builder_version"`
	ParamsHash     string   `json:"params_hash,omitempty"`
	BuiltAt        string   `json:"built_at"`
	Parents        []Parent `json:"parents"`
}

// Parent is a file that a derived one was made from. The manifest may not list
// it, as when its source replaced it later, and the root says which it was.
type Parent struct {
	ID         string `json:"file_id"`
	BLAKE3Root string `json:"blake3_root"`
}

// LeftOut is a run, or one file, that the configuration of the study takes out
// of an experiment, with the reason it gives. The manifest lists no file of it.
type LeftOut struct {
	Experiment string      `json:"experiment"`
	Run        string      `json:"run,omitempty"`
	File       secret.Name `json:"file,omitzero"`
	Reason     string      `json:"reason"`
}

// Shortfall is the reason an experiment was not complete when the study wrote
// its manifest, which then does not list all that there is.
type Shortfall struct {
	Experiment string `json:"experiment"`
	Reason     string `json:"reason"`
}

// Subject is what is left out: the run, or the name of the file.
func (l LeftOut) Subject() string {
	if l.Run != "" {
		return l.Run
	}
	return l.File.String()
}

// New returns the manifest of a public study without a file yet.
func New(study string, at time.Time) Manifest {
	return Manifest{
		SchemaVersion: SchemaVersion, StudyID: study, Classification: "public",
		CreatedAt: at.UTC().Format(time.RFC3339),
		Tool:      Tool{Version: buildinfo.Version(), GitSHA: buildinfo.GitSHA()},
		Files:     []File{}, Derived: []Derived{}, References: []Reference{}, LeftOut: []LeftOut{}, Incomplete: []Shortfall{},
	}
}

// FormatError is a file that is not a manifest this colligo can use.
type FormatError struct{ Reason string }

func (e *FormatError) Error() string { return "the manifest cannot be used: " + e.Reason }

// Read reads the manifest at name. One of another version, or with a
// file that nothing could be compared with is a FormatError.
func Read(name secret.Name) (Manifest, error) {
	f, err := fsaccess.Open(name.Raw)
	if err != nil {
		return Manifest{}, fmt.Errorf("%s: %w", name, err)
	}
	defer f.Close()
	return read(f, MaxBytes)
}

func read(r io.Reader, limit int64) (Manifest, error) {
	var doc struct {
		Manifest
		Files []struct {
			File
			Called string `json:"name"`
			From   string `json:"url"`
		} `json:"files"`
		LeftOut []struct {
			LeftOut
			Called string `json:"file"`
		} `json:"left_out"`
	}
	bounded := &io.LimitedReader{R: r, N: limit + 1}
	text := json.NewDecoder(bounded)
	err := text.Decode(&doc)
	tooLarge := &FormatError{Reason: fmt.Sprintf("it is larger than %d bytes, the most that colligo reads", limit)}
	var unread *fs.PathError
	switch {
	case errors.As(err, &unread):
		return Manifest{}, err
	case bounded.N == 0:
		return Manifest{}, tooLarge
	case err == io.EOF || err == io.ErrUnexpectedEOF:
		return Manifest{}, &FormatError{Reason: "it was cut, and the document in it never closes"}
	case err != nil:
		return Manifest{}, &FormatError{Reason: err.Error()}
	}
	_, err = text.Token()
	switch {
	case bounded.N == 0:
		return Manifest{}, tooLarge
	case err != io.EOF:
		return Manifest{}, &FormatError{Reason: "something follows the end of the document"}
	}
	m := doc.Manifest
	switch {
	case m.SchemaVersion == 0 || m.StudyID == "" || doc.Files == nil:
		return Manifest{}, &FormatError{Reason: "it has no schema_version, study_id or files, which every manifest of colligo has"}
	case m.SchemaVersion != SchemaVersion:
		return Manifest{}, &FormatError{Reason: fmt.Sprintf("it is of version %d, and this colligo reads version %d", m.SchemaVersion, SchemaVersion)}
	}
	seen := map[string]bool{}
	for _, read := range doc.Files {
		file := read.File
		file.Name = secret.NewName(read.Called)
		if file.URL, err = secret.NewEndpoint(read.From); err != nil {
			return Manifest{}, &FormatError{Reason: fmt.Sprintf("the url of %s is not one", file.Name)}
		}
		if problem := file.problem(); problem != "" {
			return Manifest{}, &FormatError{Reason: fmt.Sprintf("%s: %s", file.Name, problem)}
		}
		if seen[read.Called] {
			return Manifest{}, &FormatError{Reason: fmt.Sprintf("%s is there twice", file.Name)}
		}
		seen[read.Called] = true
		m.Files = append(m.Files, file)
	}
	for _, read := range doc.LeftOut {
		out := read.LeftOut
		out.File = secret.NewName(read.Called)
		m.LeftOut = append(m.LeftOut, out)
	}
	return m, nil
}

func contents(name secret.Name, limit int64) ([]byte, error) {
	f, err := fsaccess.Open(name.Raw)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return data, nil
}

func (f File) problem() string {
	if problem := lockfile.NameProblem(f.Name.String()); problem != "" {
		return problem
	}
	if f.BLAKE3Root == "" {
		return ""
	}
	if _, err := facts.Digest(f.BLAKE3Root); err != nil {
		return "its blake3_root: " + err.Error()
	}
	switch {
	case f.Size == nil || *f.Size < 0:
		return "it has no size"
	case f.GroupSize != facts.GroupSize:
		return fmt.Sprintf("its groups have %d bytes, and this colligo computes groups of %d", f.GroupSize, facts.GroupSize)
	case f.Outboard != "" && lockfile.NameProblem(f.Outboard) != "":
		return "its outboard: " + lockfile.NameProblem(f.Outboard)
	}
	return ""
}

// Write writes the manifest at name, whole or not at all, in place of the one
// there. Another file there is kept, and is an error.
func (m Manifest) Write(name secret.Name) error {
	if err := Replaceable(name); err != nil {
		return err
	}
	if err := m.unwritable(); err != nil {
		return err
	}
	text, err := m.encode(MaxBytes)
	if err == nil {
		err = fsaccess.WriteAtomically(fsaccess.OS{}, name, text)
	}
	if err != nil {
		return fmt.Errorf("%s was not written: %w", name, err)
	}
	return nil
}

func (m Manifest) unwritable() error {
	for _, f := range m.Files {
		if !utf8.ValidString(f.Name.String()) {
			return &lockfile.PlaceError{Name: f.Name, Reason: "has a name that is not UTF-8, which a JSON document cannot hold; rename it"}
		}
	}
	return nil
}

func (m Manifest) encode(limit int) ([]byte, error) {
	text, err := indented(m)
	if err != nil {
		return nil, err
	}
	if len(text) > limit {
		return nil, fmt.Errorf("the manifest of %d files is larger than %d bytes, the most that colligo reads", len(m.Files), limit)
	}
	return text, nil
}

func indented(doc any) ([]byte, error) {
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetIndent("", "  ")
	err := enc.Encode(doc)
	return out.Bytes(), err
}

// Replaceable is an error when a manifest cannot be written at name because a
// file that is not one is there.
func Replaceable(name secret.Name) error {
	_, err := Read(name)
	var malformed *FormatError
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case errors.As(err, &malformed):
		return &lockfile.PlaceError{Name: name, Reason: "is there and was not replaced: " + malformed.Reason}
	}
	return err
}

// SaveOutboard writes the outboard of the content of root beside the manifest
// at name, and returns what the manifest calls it. A file of one group has
// none: its root is its group.
func SaveOutboard(name secret.Name, root [32]byte, size int64, groups [][32]byte) (string, error) {
	if len(groups) == 1 {
		return "", nil
	}
	folder := name.WithSuffix(OutboardSuffix)
	if err := fsaccess.MkdirAll(folder); err != nil {
		return "", fmt.Errorf("%s: %w", folder, err)
	}
	base := fmt.Sprintf("%x.obao%d", root, facts.GroupLog)
	file, outboard := folder.Join(secret.NewName(base)), facts.Outboard(size, groups)
	if held, err := contents(file, int64(len(outboard))+1); err != nil || !bytes.Equal(held, outboard) {
		if err := fsaccess.WriteAtomically(fsaccess.OS{}, file, outboard); err != nil {
			return "", fmt.Errorf("%s was not written: %w", file, err)
		}
	}
	called, err := file.Rel(name.Dir())
	return called.String(), err
}
