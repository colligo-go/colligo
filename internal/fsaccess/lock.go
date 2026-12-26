package fsaccess

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"time"
)

// LockFileName is the lock file of a directory that receives files.
const LockFileName = ".colligo-mutex"

// CanaryFileName is the file of known content of a study (RELIABILITY.md M9).
const CanaryFileName = ".colligo-canary"

const (
	lockAttempts = 10
	lockPause    = 20 * time.Millisecond
)

// ErrLocked is a lock another process holds.
var ErrLocked = errors.New("another process holds the lock")

type heldLock struct{ f *os.File }

func (l heldLock) Close() error {
	removed := os.Remove(l.f.Name())
	if errors.Is(removed, fs.ErrNotExist) {
		removed = nil
	}
	return sanitize(errors.Join(removed, l.f.Close()))
}

func (OS) Lock(n Name) (io.Closer, error) {
	perm, _ := permissions(n)
	for attempt := 1; ; attempt++ {
		f, err := lockFile(Reveal(n.Raw), perm)
		if err == nil {
			return heldLock{f}, nil
		}
		if !errors.Is(err, ErrLocked) || attempt == lockAttempts {
			return nil, sanitize(err)
		}
		time.Sleep(lockPause)
	}
}

// Locked reports whether a process holds the lock at p now.
func Locked(p Path) (bool, error) {
	held, err := lockHeld(Reveal(p))
	return held, sanitize(err)
}
