// Package guard turns a panic into an error that says where it was and never
// what it said: the message of a panic holds values, and one of a restricted
// study may name a patient (CONFIDENTIALITY.md §5.6).
package guard

import (
	"fmt"
	"path/filepath"
	"runtime"
	"strings"

	"golang.org/x/sync/errgroup"

	"github.com/colligo-go/colligo/model"
)

// PanicError is a bug of colligo: Kind is the type of what panicked, and Place
// the function and the line.
type PanicError struct {
	Kind  string
	Place string
}

func (e *PanicError) Error() string {
	return fmt.Sprintf("colligo itself failed, a %s at %s: this is a bug of colligo and not of the data; please report this line", e.Kind, e.Place)
}

func (*PanicError) Severity() model.Severity { return model.Fatal }

// Recover, deferred, puts in err the panic of the function that defers it.
func Recover(err *error) {
	if stopped := recover(); stopped != nil {
		*err = &PanicError{Kind: fmt.Sprintf("%T", stopped), Place: place()}
	}
}

// Go runs work in g as g.Go does, and a panic of it is the error of the group.
func Go(g *errgroup.Group, work func() error) {
	g.Go(func() (err error) {
		defer Recover(&err)
		return work()
	})
}

func place() string {
	pcs := make([]uintptr, 64)
	frames := runtime.CallersFrames(pcs[:runtime.Callers(0, pcs)])
	panicked := false
	for {
		f, more := frames.Next()
		switch {
		case f.Function == "runtime.gopanic":
			panicked = true
		case panicked && !strings.HasPrefix(f.Function, "runtime."):
			return fmt.Sprintf("%s (%s:%d)", f.Function[strings.LastIndex(f.Function, "/")+1:], filepath.Base(f.File), f.Line)
		}
		if !more {
			return "a place that is not known"
		}
	}
}
