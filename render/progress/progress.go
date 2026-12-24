// Package progress draws the bar of a long read on a terminal. It is meant
// for stderr and is never part of a report.
package progress

import (
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/colligo-go/colligo/render/format"
	"github.com/colligo-go/colligo/render/theme"
)

const (
	interval = 100 * time.Millisecond
	barWidth = 24
)

type Bar struct {
	mu    sync.Mutex
	w     io.Writer
	verb  string
	theme theme.Theme
	now   func() time.Time
	last  time.Time
	drawn bool
}

func New(w io.Writer, t theme.Theme) *Bar {
	return NewWithVerb(w, t, "reading")
}

// NewWithVerb draws a bar whose line starts with verb instead of reading.
func NewWithVerb(w io.Writer, t theme.Theme, verb string) *Bar {
	return &Bar{w: w, verb: verb, theme: t, now: time.Now, last: time.Now()}
}

// Update redraws at most every 100 ms, so a fast read draws nothing.
func (b *Bar) Update(done, total int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if total <= 0 || b.now().Sub(b.last) < interval {
		return
	}
	b.last = b.now()
	filled := int(float64(barWidth) * float64(min(done, total)) / float64(total))
	line := fmt.Sprintf("%s  [%s%s] %3d%%  %s of %s", b.verb,
		strings.Repeat("#", filled), strings.Repeat("-", barWidth-filled),
		min(done, total)*100/total, format.Size(done), format.Size(total))
	fmt.Fprint(b.w, "\r\x1b[2K"+b.theme.Apply(theme.Dim, line))
	b.drawn = true
}

// Write erases the bar and writes p in its place, so a log line written
// while the bar is there starts on a clean line. The next Update redraws it.
func (b *Bar) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.erase()
	return b.w.Write(p)
}

// Finish erases the bar, so the report starts on a clean line.
func (b *Bar) Finish() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.erase()
}

func (b *Bar) erase() {
	if b.drawn {
		fmt.Fprint(b.w, "\r\x1b[2K")
		b.drawn = false
	}
}
