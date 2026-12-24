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

func TestANameIsAskedAboutWithoutBeingShown(t *testing.T) {
	name := func(FSAccess) string { return "study/reads.fastq.gz.part" }
	if !HasSuffix(name, ".part") || HasSuffix(name, ".gz") {
		t.Error("HasSuffix does not read the end of the name")
	}
	if !HasBase(name, "reads.fastq.gz.part") || HasBase(name, "study/reads.fastq.gz.part") || HasBase(name, "study") {
		t.Error("HasBase does not read the last element of the name")
	}
}

func TestAFileNameStaysInItsFolder(t *testing.T) {
	for raw, reason := range map[string]string{
		"":                       "is not a file name",
		".":                      "is not a file name",
		"..":                     "is not a file name",
		"../patient-7.fastq":     "holds a separator",
		`run\patient-7.fastq`:    "holds a separator",
		"patient-7\x00.fastq":    "a NUL byte",
		"patient-7\xff":          "is not UTF-8",
		"patient-7\x1b[2K.fastq": "holds a control character",
		strings.Repeat("7", 256): "is longer than 255 bytes",
	} {
		err := CheckFileName(func(FSAccess) string { return raw })
		if err == nil || !strings.Contains(err.Error(), reason) || strings.Contains(err.Error(), "patient") {
			t.Errorf("%q: %v, want one that %s and does not show the name", raw, err, reason)
		}
	}
	for _, raw := range []string{"SRR1_1.fastq.gz", ".hidden", "a b.fastq", strings.Repeat("7", 255)} {
		if err := CheckFileName(func(FSAccess) string { return raw }); err != nil {
			t.Errorf("%q: %v", raw, err)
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
