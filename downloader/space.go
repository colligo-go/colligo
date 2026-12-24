package downloader

import (
	"errors"
	"fmt"
	"math"
	"sync"
	"syscall"

	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/logf"
	"github.com/colligo-go/colligo/secret"
)

const (
	spaceMargin  = 1.05
	spaceRecheck = 1 << 30
	spaceWarnAt  = 0.95
)

// SpaceGuard keeps the downloads of one run inside the free space of their
// disk (RELIABILITY.md M10). Check, before the first request, wants the free
// space to cover what is still to be written with a 5% margin. Every 1 GiB
// written by any download of the run it looks again, against what is still
// to be written then, and it warns once when the disk passes 95% of use. A
// shortage is a LowSpaceError, which ends the session as ENOSPC does: the
// synced groups are committed first. It is safe for concurrent use; a nil
// guard checks nothing.
type SpaceGuard struct {
	mu      sync.Mutex
	fs      fsaccess.FS
	at      func() secret.Name
	need    int64
	written int64
	every   int64
	crossed int64
	warned  bool
	logger  Logger
}

// NewSpaceGuard watches the filesystem that holds the directory of at, for
// a run that still has need bytes to write.
func NewSpaceGuard(fsys fsaccess.FS, at secret.Name, need int64, logger Logger) *SpaceGuard {
	if logger == nil {
		logger = (*logf.Logger)(nil)
	}
	return &SpaceGuard{fs: fsys, at: func() secret.Name { return at }, need: max(need, 0), every: spaceRecheck, logger: logger}
}

func WithSpaceGuard(g *SpaceGuard) Option {
	return func(d *Downloader) error {
		if g == nil {
			return fmt.Errorf("downloader: space guard is required")
		}
		d.space = g
		return nil
	}
}

func (g *SpaceGuard) Check() error {
	if g == nil {
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.check()
}

func (g *SpaceGuard) wrote(n int64) error {
	if g == nil {
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.written += n
	if g.written/g.every == g.crossed {
		return nil
	}
	g.crossed = g.written / g.every
	return g.check()
}

func (g *SpaceGuard) check() error {
	space, err := g.fs.Space(g.at().Raw)
	if errors.Is(err, errors.ErrUnsupported) {
		if !g.warned {
			g.warned = true
			g.logger.Warn("free space cannot be checked on this system", logf.Name("dir", g.at()))
		}
		return nil
	}
	if err != nil {
		return &DiskError{Name: g.at(), Op: "read the free space of", Err: err}
	}
	remaining := max(g.need-g.written, 0)
	want := int64(math.Ceil(float64(remaining) * spaceMargin))
	g.logger.Debug("free space", logf.Name("dir", g.at()), logf.Int("free", space.Free), logf.Int("total", space.Total), logf.Int("needed", want))
	if space.Free < want {
		return &LowSpaceError{Name: g.at(), Free: space.Free, Need: want}
	}
	if space.Used() >= spaceWarnAt && !g.warned {
		g.warned = true
		g.logger.Warn("the disk is more than 95% full", logf.Name("dir", g.at()), logf.Int("free", space.Free), logf.Int("total", space.Total))
	}
	return nil
}

// LowSpaceError is a disk whose free space does not cover what is still to
// be written, with a 5% margin (RELIABILITY.md M10). It is found before the
// disk fills up, and it is handled as ENOSPC: what was verified is kept.
type LowSpaceError struct {
	Name secret.Name
	Free int64
	Need int64
}

func (e *LowSpaceError) Error() string {
	return fmt.Sprintf("%s: %d bytes free, %d needed for what is still to download with a 5%% margin", e.Name, e.Free, e.Need)
}

func (*LowSpaceError) Unwrap() error { return syscall.ENOSPC }
