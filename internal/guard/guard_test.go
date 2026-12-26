package guard

import (
	"errors"
	"strings"
	"testing"

	"golang.org/x/sync/errgroup"
)

func TestAPanicIsAnErrorThatSaysWhereAndNotWhat(t *testing.T) {
	var reads []int
	for what, c := range map[string]struct {
		work func() error
		kind string
	}{
		"a text":                {func() error { panic("patient-7 has no mate") }, "string"},
		"an error":              {func() error { panic(errors.New("patient-7 has no mate")) }, "*errors.errorString"},
		"an index out of range": {func() error { return errors.New(string(rune(reads[7]))) }, "runtime.boundsError"},
	} {
		var g errgroup.Group
		Go(&g, c.work)
		err := g.Wait()
		var stopped *PanicError
		if !errors.As(err, &stopped) || stopped.Kind != c.kind {
			t.Fatalf("%s: got %v", what, err)
		}
		if strings.Contains(err.Error(), "patient") || !strings.Contains(stopped.Place, "guard.TestAPanic") || !strings.Contains(stopped.Place, "guard_test.go:") {
			t.Errorf("%s: it says %q", what, err)
		}
	}
}

func TestWorkThatDoesNotPanicKeepsItsError(t *testing.T) {
	want := errors.New("the disk is full")
	for _, want := range []error{nil, want} {
		var g errgroup.Group
		Go(&g, func() error { return want })
		if err := g.Wait(); err != want {
			t.Errorf("got %v, want %v", err, want)
		}
	}
}
