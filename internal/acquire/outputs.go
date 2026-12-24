package acquire

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"slices"

	"lukechampine.com/blake3"

	"github.com/colligo-go/colligo/internal/downloader"
	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/secret"
)

const (
	recordName          = ".colligo-outputs.json"
	recordSchemaVersion = 1
	maxRecordBytes      = 1 << 20
)

// Kept is a samplesheet or lock left as it was, because its content is not
// what get wrote. Edited means get wrote there exactly what it would write
// now, so nothing is missing; otherwise the output of this run is.
type Kept struct {
	Name   secret.Name
	Edited bool
}

type outputRecord struct {
	SchemaVersion int                 `json:"schema_version"`
	BLAKE3        map[string][]string `json:"blake3"`
}

type outputs struct {
	opts   Options
	record outputRecord
	result *Result
}

func openOutputs(opts Options, r *Result) (*outputs, error) {
	out := &outputs{opts: opts, result: r, record: outputRecord{SchemaVersion: recordSchemaVersion, BLAKE3: map[string][]string{}}}
	name := within(opts.Dir, recordName)
	f, err := opts.FS.Open(name.Raw)
	if errors.Is(err, fs.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return nil, &downloader.DiskError{Name: name, Op: "open", Err: err}
	}
	defer f.Close()
	raw, err := io.ReadAll(io.NewSectionReader(f, 0, maxRecordBytes))
	if err != nil {
		return nil, &downloader.DiskError{Name: name, Op: "read", Err: err}
	}
	var held outputRecord
	if json.Unmarshal(raw, &held) == nil && held.SchemaVersion == recordSchemaVersion && held.BLAKE3 != nil {
		out.record = held
	}
	return out, nil
}

func (o *outputs) write(base string, data []byte) error {
	name := within(o.opts.Dir, base)
	sum := blake3.Sum256(data)
	next := hex.EncodeToString(sum[:])
	held, err := sumOnDisk(o.opts.FS, name)
	if err != nil {
		return err
	}
	written := o.record.BLAKE3[base]
	known := []string{next}
	switch {
	case held == "" || held == next:
	case slices.Contains(written, held):
		known = append(known, held)
	default:
		o.result.Kept = append(o.result.Kept, Kept{Name: name, Edited: len(written) > 0 && written[0] == next})
		return nil
	}
	o.record.BLAKE3[base] = known
	raw, err := json.MarshalIndent(o.record, "", "  ")
	if err != nil {
		return err
	}
	if err := writeAtomically(o.opts.FS, within(o.opts.Dir, recordName), append(raw, '\n')); err != nil {
		return err
	}
	if err := writeAtomically(o.opts.FS, name, data); err != nil {
		return err
	}
	o.result.Written = append(o.result.Written, name)
	return nil
}

func (o *outputs) remove(base string) error {
	name := within(o.opts.Dir, base)
	held, err := sumOnDisk(o.opts.FS, name)
	if err != nil || held == "" {
		return err
	}
	if !slices.Contains(o.record.BLAKE3[base], held) {
		o.result.Kept = append(o.result.Kept, Kept{Name: name})
		return nil
	}
	if err := o.opts.FS.Remove(name.Raw); err != nil {
		return &downloader.DiskError{Name: name, Op: "remove", Err: err}
	}
	o.result.Removed = append(o.result.Removed, name)
	return nil
}

func sumOnDisk(fsys fsaccess.FS, name secret.Name) (string, error) {
	f, err := fsys.Open(name.Raw)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", &downloader.DiskError{Name: name, Op: "open", Err: err}
	}
	defer f.Close()
	size, err := f.Size()
	if err != nil {
		return "", &downloader.DiskError{Name: name, Op: "stat", Err: err}
	}
	h := blake3.New(32, nil)
	if _, err := io.Copy(h, io.NewSectionReader(f, 0, size)); err != nil {
		return "", &downloader.DiskError{Name: name, Op: "read", Err: err}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
