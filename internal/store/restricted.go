package store

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/csv"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"

	"lukechampine.com/blake3"

	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
)

// The two classes of a study (CONFIDENTIALITY.md §2).
const (
	Public     = "public"
	Restricted = "restricted"
)

// Hidden stands for a text that a restricted study does not print, since it may
// name anything.
const Hidden = "[REDACTED]"

const (
	saltBytes = 32
	opaqueLen = 16
)

// Exposure is what a restricted study accepts of the place it is in, and the
// folders that are copied to a cloud besides the ones known by their name.
type Exposure struct {
	LoosePermissions bool
	SyncedFolder     bool
	SyncedFolders    []secret.Name
}

// WithExposure relaxes where a restricted study can be opened. A public one can
// be anywhere.
func WithExposure(e Exposure) Option {
	return func(o *options) error {
		o.exposure = e
		return nil
	}
}

// ExposedError is a restricted study in a place that lets others reach it
// (CONFIDENTIALITY.md §5.2 and §5.3): nothing was opened.
type ExposedError struct{ Reason string }

func (e *ExposedError) Error() string { return "restricted study: " + e.Reason }

func (*ExposedError) Severity() model.Severity { return model.Blocking }

func (s *Store) checkExposure(o options) error {
	if o.platform == "windows" {
		return &ExposedError{Reason: "native Windows has no permissions that keep it for its owner alone; use Linux, macOS or WSL"}
	}
	synced := s.isSynced(o)
	switch {
	case synced && !o.exposure.SyncedFolder:
		return &ExposedError{Reason: "it is in a folder that is copied to a cloud; move it out, or --allow-synced-path goes on and is recorded"}
	case synced:
		s.warnings = append(s.warnings, "restricted study in a folder that is copied to a cloud, as allowed by --allow-synced-path")
	}
	for _, place := range []struct {
		what string
		name secret.Name
	}{{"folder of the study", s.file.Dir()}, {"study database", s.file}} {
		what := place.what
		loose, err := fsaccess.OthersMayUse(place.name.Raw)
		switch {
		case errors.Is(err, fs.ErrNotExist):
		case err != nil:
			return &OpenError{Name: s.name, Reason: "cannot read the permissions of the " + what, Err: err}
		case loose && !o.exposure.LoosePermissions:
			return &ExposedError{Reason: fmt.Sprintf("others may use the %s: run chmod go= on it, or --allow-insecure-permissions goes on and is recorded", what)}
		case loose:
			s.warnings = append(s.warnings, fmt.Sprintf("others may use the %s, as allowed by --allow-insecure-permissions", what))
		}
	}
	return nil
}

func (s *Store) isSynced(o options) bool {
	return Synced(s.name, o.exposure.SyncedFolders) || Synced(s.file, o.exposure.SyncedFolders)
}

// Synced reports whether name is in a folder that is copied to a cloud: one
// known by its name, or one of folders.
func Synced(name secret.Name, folders []secret.Name) bool {
	others := make([]fsaccess.Name, len(folders))
	for i, f := range folders {
		others[i] = f
	}
	return fsaccess.Synced(name.Raw, others)
}

func newSalt() []byte {
	salt := make([]byte, saltBytes)
	_, _ = rand.Read(salt)
	return salt
}

func (s *Store) readSalt(ctx context.Context) error {
	err := s.db.QueryRowContext(ctx, `SELECT value FROM study_meta WHERE key = 'salt'`).Scan(&s.salt)
	if err != nil {
		return &OpenError{Name: s.name, Reason: "cannot read the salt of a restricted study", Err: err}
	}
	if len(s.salt) != saltBytes {
		return &SchemaError{Reason: fmt.Sprintf("the salt of a restricted study has %d bytes, and it must have %d", len(s.salt), saltBytes)}
	}
	return nil
}

// Restricted reports whether what the study prints is opaque.
func (s *Store) Restricted() bool { return s.restricted }

// Shown is what may be printed of an identifier of the study, such as an
// accession: the text itself, or its opaque id in a restricted study, which is
// always the same there and tells nothing in another (CONFIDENTIALITY.md §4).
func (s *Store) Shown(id string) string {
	if !s.restricted || id == "" {
		return id
	}
	sum := blake3.Sum256(append(append([]byte{}, s.salt...), id...))
	return hex.EncodeToString(sum[:])[:opaqueLen]
}

// Conceal returns name as the study prints it: with an opaque id when it is
// restricted, and as it is otherwise.
func (s *Store) Conceal(name secret.Name) secret.Name {
	if !s.restricted || name == (secret.Name{}) {
		return name
	}
	return name.Restrict(s.Shown(fsaccess.Reveal(name.Raw)))
}

// Locate returns the names of a file inside the study as FileRecord has them:
// absolute, and relative to the folder of the study.
func (s *Store) Locate(file secret.Name) (name, path secret.Name, err error) {
	rel, err := fsaccess.Rel(s.root.Raw, file.Raw)
	if err != nil {
		return secret.Name{}, secret.Name{}, err
	}
	return s.named(rel)
}

// NameList is a CSV of what each name prints and of the path it stands for,
// with which colligo attest finds the files of a redacted manifest. It holds
// the real names, and goes where the files go and never with the manifest.
func NameList(files []secret.Name) ([]byte, error) {
	var out bytes.Buffer
	table := csv.NewWriter(&out)
	rows := [][]string{{"id", "path"}}
	for _, f := range files {
		rows = append(rows, []string{f.String(), fsaccess.Reveal(f.Raw)})
	}
	err := table.WriteAll(rows)
	return out.Bytes(), err
}

func (s *Store) endpoint(raw string) (secret.Endpoint, error) {
	url, err := secret.NewEndpoint(raw)
	if s.restricted {
		url = url.Restrict()
	}
	return url, err
}
