package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCrossCheckThatCannotBeWrittenFailsLoudWithExit2(t *testing.T) {
	cases := map[string]func(t *testing.T, dir string){
		"colligo.sha256 is a directory": func(t *testing.T, dir string) {
			if err := os.Mkdir(filepath.Join(dir, "colligo.sha256"), 0o755); err != nil {
				t.Fatal(err)
			}
		},
		"colligo.b3 is a directory": func(t *testing.T, dir string) {
			if err := os.Mkdir(filepath.Join(dir, "colligo.b3"), 0o755); err != nil {
				t.Fatal(err)
			}
		},
	}
	if os.Geteuid() != 0 {
		cases["the folder is not writable"] = func(t *testing.T, dir string) {
			if err := os.Chmod(dir, 0o555); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { os.Chmod(dir, 0o755) })
		}
	}
	for name, block := range cases {
		t.Run(name, func(t *testing.T) {
			data := t.TempDir()
			p := put(t, data, "s.fastq", fastq("S", 30))
			work := t.TempDir()
			block(t, work)
			t.Chdir(work)
			code, out, errText := invoke("check", p, "--cross-check")
			if code != 2 {
				t.Fatalf("exit %d, want 2\nstdout:\n%s\nstderr:\n%s", code, out, errText)
			}
			if !strings.HasPrefix(errText, "colligo: ") || !strings.Contains(errText, "colligo.") {
				t.Errorf("stderr %q does not say what failed", errText)
			}
		})
	}
}

func TestCrossCheckFilesAreReplacedAndNeverWrittenInPlace(t *testing.T) {
	p := put(t, t.TempDir(), "s.fastq", fastq("S", 30))
	work := t.TempDir()
	t.Chdir(work)
	files := []string{"colligo.sha256", "colligo.b3"}
	for _, f := range files {
		if err := os.Link(put(t, work, f, []byte("old\n")), f+".old"); err != nil {
			t.Fatal(err)
		}
	}
	if code, out, errText := invoke("check", p, "--cross-check"); code != 0 {
		t.Fatalf("exit %d\nstdout:\n%s\nstderr:\n%s", code, out, errText)
	}
	for _, f := range files {
		if raw, err := os.ReadFile(f); err != nil || !strings.HasSuffix(strings.TrimSpace(string(raw)), p) {
			t.Errorf("%s: %v %q", f, err, raw)
		}
		if held, err := os.ReadFile(f + ".old"); err != nil || string(held) != "old\n" {
			t.Errorf("%s was written over the bytes of the old one: %v %q", f, err, held)
		}
	}
}
