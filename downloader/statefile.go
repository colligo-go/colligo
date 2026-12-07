package downloader

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"

	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/secret"
)

const maxStateFileBytes = 64 << 20

// StateFile is the Journal of get: a JSON file next to the data. A commit
// writes a temporary file, syncs it, renames it over the state file and
// syncs the directory (RELIABILITY.md M20, first premise), so every commit
// is durable, whatever Durability asks.
type StateFile struct {
	fs     fsaccess.FS
	name   secret.Name
	last   State
	loaded bool
}

var _ Journal = (*StateFile)(nil)

func NewStateFile(fsys fsaccess.FS, name secret.Name) *StateFile {
	return &StateFile{fs: fsys, name: name}
}

// StateFileFor names the state file of the file at name.
func StateFileFor(name secret.Name) secret.Name { return name.WithSuffix(".colligo.json") }

func (s *StateFile) Load(ctx context.Context) (State, error) {
	if err := ctx.Err(); err != nil {
		return State{}, err
	}
	f, err := s.fs.Open(s.name.Raw)
	if errors.Is(err, fs.ErrNotExist) {
		return NewState(), nil
	}
	if err != nil {
		return State{}, &JournalError{Name: s.name, Reason: "cannot open", Err: err}
	}
	defer f.Close()
	size, err := f.Size()
	if err != nil {
		return State{}, &JournalError{Name: s.name, Reason: "cannot stat", Err: err}
	}
	if size > maxStateFileBytes {
		return State{}, &JournalError{Name: s.name, Reason: fmt.Sprintf("larger than %d bytes", maxStateFileBytes)}
	}
	raw := make([]byte, size)
	if _, err := f.ReadAt(raw, 0); err != nil && !errors.Is(err, io.EOF) {
		return State{}, &JournalError{Name: s.name, Reason: "cannot read", Err: err}
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var st State
	if err := dec.Decode(&st); err != nil {
		return State{}, &JournalError{Name: s.name, Reason: "not a state file", Err: err}
	}
	if dec.More() {
		return State{}, &JournalError{Name: s.name, Reason: "not a state file", Err: errors.New("trailing data")}
	}
	if err := st.Validate(); err != nil {
		return State{}, &JournalError{Name: s.name, Reason: "inconsistent", Err: err}
	}
	s.last, s.loaded = st.clone(), true
	return st, nil
}

func (f StateFile) String() string   { return "state file " + f.name.String() }
func (f StateFile) GoString() string { return f.String() }

func (s *StateFile) Commit(ctx context.Context, st State, _ Durability) error {
	if err := st.Validate(); err != nil {
		return &JournalError{Name: s.name, Reason: "refuses an inconsistent state", Err: err}
	}
	if !s.loaded {
		if _, err := s.Load(ctx); err != nil {
			return err
		}
	}
	if err := st.Succeeds(s.last); err != nil {
		return &JournalError{Name: s.name, Reason: "refuses the commit", Err: err}
	}
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return &JournalError{Name: s.name, Reason: "cannot encode", Err: err}
	}
	raw = append(raw, '\n')
	temp := s.name.WithSuffix(".tmp")
	if err := s.writeTemp(temp, raw); err != nil {
		return &JournalError{Name: s.name, Reason: "cannot write", Err: err}
	}
	if err := s.fs.Replace(temp.Raw, s.name.Raw); err != nil {
		return &JournalError{Name: s.name, Reason: "cannot replace", Err: err}
	}
	if err := s.fs.SyncDir(s.name.Raw); err != nil {
		return &JournalError{Name: s.name, Reason: "cannot sync its directory", Err: err}
	}
	s.last = st.clone()
	return nil
}

func (s *StateFile) writeTemp(temp secret.Name, raw []byte) (err error) {
	f, err := s.fs.OpenWrite(temp.Raw)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	if err := f.Truncate(0); err != nil {
		return err
	}
	n, err := f.WriteAt(raw, 0)
	if err != nil {
		return err
	}
	if n != len(raw) {
		return io.ErrShortWrite
	}
	return f.Sync()
}
