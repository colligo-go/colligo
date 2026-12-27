package fsaccess

import (
	"crypto/rand"
	"errors"
	"fmt"
	"path/filepath"
)

const probeBase = ".colligo-probe-"

type inFolder struct {
	Name
	base string
}

func (n inFolder) Raw(a FSAccess) string { return filepath.Join(n.Name.Raw(a), n.base) }

// ProbeError is what a folder did not let a program do. Step is one of a few
// fixed texts and never a path.
type ProbeError struct {
	Step string
	Err  error
}

func (e *ProbeError) Error() string { return fmt.Sprintf("cannot %s in it: %v", e.Step, e.Err) }

func (e *ProbeError) Unwrap() error { return e.Err }

// Probe does in folder, with a few bytes of its own, what a download does with
// a file: writes it beside its final name, gives it that name in one step, makes
// both durable and removes it.
func Probe(fsys FS, folder Name) (err error) {
	base := probeBase + rand.Text()[:8]
	part, final := inFolder{folder, base + ".part"}, inFolder{folder, base}
	defer func() {
		for _, left := range []Name{part, final} {
			if there, _ := fsys.Exists(left.Raw); there {
				err = errors.Join(err, step("remove a file", fsys.Remove(left.Raw)))
			}
		}
	}()
	f, err := fsys.Create(part)
	if err != nil {
		return step("create a file", err)
	}
	written, err := f.WriteAt([]byte(base), 0)
	if err := errors.Join(err, shortWrite(written, len(base))); err != nil {
		return step("write a file", errors.Join(err, f.Close()))
	}
	if err := errors.Join(f.Sync(), f.Close()); err != nil {
		return step("make a file durable", err)
	}
	if err := fsys.Rename(part.Raw, final.Raw); err != nil {
		return step("give a file its final name", err)
	}
	return step("make the name of a file durable", fsys.SyncDir(final.Raw))
}

func step(what string, err error) error {
	if err == nil {
		return nil
	}
	return &ProbeError{Step: what, Err: err}
}
