package main

import (
	"bytes"
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/colligo-go/colligo/internal/enafake"
	"github.com/colligo-go/colligo/internal/exttool"
	"github.com/colligo-go/colligo/internal/manifest"
	"github.com/colligo-go/colligo/internal/mutants"
	"github.com/colligo-go/colligo/internal/verifier"
)

type place struct {
	t      *testing.T
	dir    string
	source *enafake.Server
	env    []string
	inside []string
}

func settle(t *testing.T, w mutants.World) *place {
	t.Helper()
	p := &place{t: t, dir: t.TempDir(), source: enafake.New(t)}
	p.env = append(os.Environ(), p.source.Environment()...)
	for _, base := range slices.Sorted(maps.Keys(w.Files)) {
		put(t, p.dir, base, w.Files[base])
	}
	if w.Publish != nil {
		w.Publish(p.source)
	}
	return p
}

func (p *place) run(program string, args ...string) (int, string) {
	p.t.Helper()
	command := slices.Concat(p.inside, []string{program}, args)
	cmd := exec.Command(command[0], command[1:]...)
	cmd.Dir, cmd.Env = p.dir, p.env
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		p.t.Fatal(err)
	}
	return cmd.ProcessState.ExitCode(), string(out)
}

func (p *place) judge(class mutants.Class, w mutants.World) (int, string) {
	p.t.Helper()
	code, out, _ := p.timed(class, w)
	return code, out
}

func (p *place) timed(class mutants.Class, w mutants.World) (int, string, time.Duration) {
	p.t.Helper()
	if w.Done != nil {
		if code, out := p.run(binaryPath, w.Done...); code != verifier.ExitOK {
			p.t.Fatalf("colligo %s: exit %d\n%s", strings.Join(w.Done, " "), code, out)
		}
	}
	if w.Change != nil {
		w.Change(p.source)
	}
	start := time.Now()
	code, out := p.run(binaryPath, class.Command...)
	return code, out, time.Since(start)
}

var passing = regexp.MustCompile(`\d+(\.\d+)? m?s\b`)

func TestEachKindOfDamageIsCaughtAndTheIntactFilesAreNot(t *testing.T) {
	for _, class := range mutants.Classes() {
		t.Run(class.Label, func(t *testing.T) {
			seeds := 1
			if class.Drawn {
				seeds = 12
			}
			for seed := range int64(seeds) {
				intact, damaged := class.Worlds(seed, 60)
				code, before := settle(t, intact).judge(class, intact)
				if want := verifier.ExitOK; class.Finding != "" && code != want {
					t.Fatalf("seed %d: the intact files: exit %d\n%s", seed, code, before)
				}
				code, after := settle(t, damaged).judge(class, damaged)
				if code != class.Exit || !strings.Contains(after, class.Finding) {
					t.Fatalf("seed %d: exit %d, want %d and %q\n%s", seed, code, class.Exit, class.Finding, after)
				}
				if class.Finding == "" && passing.ReplaceAllString(after, "") != passing.ReplaceAllString(before, "") {
					t.Fatalf("colligo tells the damaged file from the intact one: the class is no longer a miss\n%s\n%s", before, after)
				}
			}
		})
	}
}

func TestTheIndependentVerifierAgreesOnEveryDamagedFile(t *testing.T) {
	exe := exttool.Python(t)
	for _, class := range mutants.Classes() {
		_, damaged := class.Worlds(1, 60)
		p := settle(t, damaged)
		for base := range damaged.Files {
			if !strings.HasSuffix(base, ".gz") {
				continue
			}
			p.run(binaryPath, "check", "--certificate", base)
			if code, out := p.run(exe, repository(t, "tools", "verify_cert.py"), base+manifest.CertificateSuffix); code != 0 {
				t.Errorf("%s, %s: exit %d\n%s", class.Label, base, code, out)
			}
		}
	}
}

func repository(t *testing.T, parts ...string) string {
	t.Helper()
	path, err := filepath.Abs(filepath.Join(append([]string{"..", ".."}, parts...)...))
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func TestTheClassesAreTheOnesOfTheDocument(t *testing.T) {
	doc, err := os.ReadFile(filepath.Join("..", "..", "docs", "TESTING.md"))
	if err != nil {
		t.Fatal(err)
	}
	_, table, _ := bytes.Cut(doc, []byte("| Class "))
	table, _, _ = bytes.Cut(table, []byte("\n\n"))
	var written, made []string
	for _, row := range regexp.MustCompile("(?m)^\\| `([a-z-]+)` +\\|.*\\| ([^|]+?) +\\|$").FindAllSubmatch(table, -1) {
		written = append(written, string(row[1])+" "+string(row[2]))
	}
	for _, class := range mutants.Classes() {
		made = append(made, class.Label+" "+class.Mode)
	}
	if !slices.Equal(written, made) {
		t.Fatalf("docs/TESTING.md §7 lists\n%s\nand internal/mutants makes\n%s", strings.Join(written, "\n"), strings.Join(made, "\n"))
	}
}
