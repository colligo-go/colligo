package acquire

import (
	"errors"
	"fmt"

	"github.com/colligo-go/colligo/internal/downloader"
	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/logf"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
)

// BusyError is a directory another colligo process is writing in: this one
// read and wrote nothing there.
type BusyError struct{ Dir secret.Name }

func (e *BusyError) Error() string {
	return fmt.Sprintf("another colligo process is writing in %s; run this again when it ends", e.Dir)
}

func (*BusyError) Severity() model.Severity { return model.Blocking }

// Hold keeps every other get and fetch out of opts.Dir until release is
// called. Where the filesystem has no locks it only logs a warning.
func Hold(opts Options) (release func(), err error) {
	opts = opts.settled()
	lock, err := opts.FS.Lock(within(opts.Dir, fsaccess.LockFileName).Raw)
	switch {
	case errors.Is(err, fsaccess.ErrLocked):
		return nil, &BusyError{Dir: opts.Dir}
	case errors.Is(err, errors.ErrUnsupported):
		opts.Logger.Warn("this filesystem has no locks: run one colligo at a time in this directory", logf.Name("dir", opts.Dir))
		return func() {}, nil
	case err != nil:
		return nil, &downloader.DiskError{Name: opts.Dir, Op: "lock", Err: err}
	}
	return func() {
		if err := lock.Close(); err != nil {
			opts.Logger.Warn("the lock file could not be removed", logf.Name("dir", opts.Dir), logf.Err(err))
		}
	}, nil
}
