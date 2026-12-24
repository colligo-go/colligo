package fsaccess

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRevealCallsFnWithAnFSAccess(t *testing.T) {
	called := false
	got := Reveal(func(fs FSAccess) string {
		called = true
		return "value"
	})
	if !called {
		t.Fatal("Reveal did not call fn")
	}
	if got != "value" {
		t.Errorf("Reveal() = %q, want %q", got, "value")
	}
}

func TestResolvePlacesAPathNextToTheNamedFile(t *testing.T) {
	name := func(FSAccess) string { return "study/inputs/samples.csv" }
	if got, want := Resolve(name, "reads/r1.fq"), "study/inputs/reads/r1.fq"; got != want {
		t.Fatalf("Resolve() = %q, want %q", got, want)
	}
	bare := func(FSAccess) string { return "samples.csv" }
	if got, want := Resolve(bare, "r1.fq"), "r1.fq"; got != want {
		t.Fatalf("Resolve() = %q, want %q", got, want)
	}
}

func TestAKeyIsTheAbsolutePathAndNeverPrintsIt(t *testing.T) {
	here, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	name := func(raw string) func(FSAccess) string { return func(FSAccess) string { return raw } }
	want := KeyOf(name("dir/r1.fq"))
	for _, same := range []string{"dir/./sub/../r1.fq", "./dir/r1.fq", filepath.Join(here, "dir", "r1.fq")} {
		if KeyOf(name(same)) != want {
			t.Errorf("%s has another key than dir/r1.fq", same)
		}
	}
	if KeyOf(name("dir/r2.fq")) == want {
		t.Error("two files have one key")
	}
	for _, printed := range []string{fmt.Sprint(want), fmt.Sprintf("%#v", want), fmt.Sprintf("%+v", want)} {
		if strings.Contains(printed, "r1.fq") {
			t.Errorf("a key prints its path: %s", printed)
		}
	}
}

func TestRelStaysInsideTheDirectory(t *testing.T) {
	path := func(raw string) func(FSAccess) string { return func(FSAccess) string { return raw } }
	for target, want := range map[string]string{"/study/PRJ1/a.fastq.gz": "PRJ1/a.fastq.gz", "/study/x": "x"} {
		got, err := Rel(path("/study"), path(target))
		if err != nil || got != want {
			t.Errorf("Rel(%s) = %q, %v; want %q", target, got, err, want)
		}
	}
	for _, outside := range []string{"/other/a", "/study/../a", "/"} {
		if _, err := Rel(path("/study"), path(outside)); err == nil {
			t.Errorf("Rel(%s) did not refuse a path outside the directory", outside)
		}
	}
}
