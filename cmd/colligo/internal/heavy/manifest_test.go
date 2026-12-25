package heavy

import (
	"bytes"
	"context"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/internal/facts"
	"github.com/colligo-go/colligo/internal/manifest"
	"github.com/colligo-go/colligo/internal/verifier"
	"github.com/colligo-go/colligo/secret"
)

func (c *cli) manifest(args ...string) (int, string, string) {
	c.t.Helper()
	var stdout, stderr bytes.Buffer
	code := Manifest(append([]string{"export", "--config", c.conf}, args...), &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func (c *cli) attest(out, root string) manifest.Attestation {
	c.t.Helper()
	a, err := manifest.Attest(context.Background(), secret.NewName(out), secret.NewName(root), manifest.AttestOptions{})
	if err != nil {
		c.t.Fatal(err)
	}
	return a
}

func TestTheManifestOfAStudyIsAttestedByWhoReceivesACopy(t *testing.T) {
	c := newCLI(t, publicEGA)
	c.fetched()
	big := make([]byte, facts.GroupSize+1)
	rand.New(rand.NewSource(1)).Read(big)
	adopted := c.put("lab/reads.bin", big)
	if code, out, errs := c.adopt("--source", "ega", "--experiment", "EGAD1", "--sample", "EGAN1", "--format", "vcf", adopted); code != verifier.ExitOK {
		t.Fatalf("exit %d\n%s%s", code, out, errs)
	}
	out := filepath.Join(c.dir, "study.json")
	code, said, errs := c.manifest("--out", out)
	want := "colligo manifest export: 3 files of the study demo: 2 verified, 1 adopted\n" +
		"  ! ega:EGAD1  not complete: no source has declared how many files the experiment has\n" +
		"✓ WRITTEN  " + out + ", with the outboard of 1 file in " + out + ".outboard  exit 0\n"
	if code != verifier.ExitOK || said != want {
		t.Fatalf("exit %d\n%s%s", code, said, errs)
	}
	step, shape, exit := c.lastRun()
	if step != "manifest" || shape != "manifest export --config <value> --out <value>" || exit != 0 {
		t.Fatalf("run %s %q exit %d", step, shape, exit)
	}
	if a := c.attest(out, c.dir); a.ExitCode() != verifier.ExitOK || len(a.Files) != 3 {
		t.Fatalf("exit %d: %+v", a.ExitCode(), a.Files)
	}
	c.flipKeepingStat("lab/reads.bin", facts.GroupSize)
	if a := c.attest(out, c.dir); a.ExitCode() != verifier.ExitIncomplete || a.Counts()[manifest.Diverging] != 1 {
		t.Fatalf("exit %d: %+v", a.ExitCode(), a.Files)
	}
}

func TestAManifestSaysWhichFilesNoLongerHaveTheTrustOfTheStudy(t *testing.T) {
	c := newCLI(t, publicENA)
	c.fetched()
	out := filepath.Join(c.dir, "study.json")
	c.edit(`UPDATE files SET status = 'pending', blake3_root = NULL, last_verified_at = NULL WHERE path LIKE '%_2.fastq.gz'`)
	state := "colligo manifest export: 2 files of the study demo: 1 verified, 1 unverified\n" +
		"  · ena/PRJEB0001/SRR0000001_2.fastq.gz  unverified: not downloaded (pending)\n" +
		"  ! ena:PRJEB0001  not complete: not every declared file is downloaded\n"
	code, said, errs := c.manifest("--out", out)
	if code != verifier.ExitIncomplete || said != state+"✗ NOT WRITTEN  the study is not complete; --permissive writes its manifest, which says so  exit 3\n" {
		t.Fatalf("exit %d\n%s%s", code, said, errs)
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Fatal("a refused manifest was written")
	}
	if code, said, errs = c.manifest("--out", out, "--permissive"); code != verifier.ExitOK || said != state+"! WRITTEN  "+out+", of a study that is not complete  exit 0 (--permissive)\n" {
		t.Fatalf("exit %d\n%s%s", code, said, errs)
	}
	if code, said, _ = c.manifest("--out", out, "--permissive", "--quiet"); code != verifier.ExitOK || said != "! WRITTEN  "+out+", of a study that is not complete  exit 0 (--permissive)\n" {
		t.Fatalf("exit %d\n%s", code, said)
	}
	before, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	c.manifest("--out", out)
	if after, err := os.ReadFile(out); err != nil || !bytes.Equal(after, before) {
		t.Fatalf("a refused export touched the manifest that was there (%v)", err)
	}
	if a := c.attest(out, c.dir); a.ExitCode() != verifier.ExitIncomplete || a.Counts()[manifest.NotAttestable] != 1 {
		t.Fatalf("exit %d: %+v", a.ExitCode(), a.Files)
	}
	c.edit(`UPDATE files SET status = 'superseded'`)
	if code, said, _ = c.manifest("--out", out); code != verifier.ExitIncomplete || said != "✗ NOT WRITTEN  the study holds no file; colligo status shows where it stands  exit 3\n" {
		t.Fatalf("exit %d\n%s", code, said)
	}
	if a := c.attest(out, c.dir); len(a.Files) != 2 {
		t.Fatal("an empty study replaced the manifest that was there")
	}
}

func TestAManifestOfAStudyWithADamageIsNeverAnExportThatPassed(t *testing.T) {
	c := newCLI(t, publicENA)
	c.fetched()
	out := filepath.Join(c.dir, "study.json")
	c.flipKeepingStat("ena/PRJEB0001/SRR0000001_1.fastq.gz", 33)
	c.verify("--config", c.conf, "--deep")
	code, said, _ := c.manifest("--out", out)
	if _, err := os.Stat(out); code != verifier.ExitFatal || !strings.HasSuffix(said, "✗ NOT WRITTEN  the study is not complete; --permissive writes its manifest, which says so  exit 2\n") || !os.IsNotExist(err) {
		t.Fatalf("exit %d, %v\n%s", code, err, said)
	}
	if err := os.WriteFile(c.conf, []byte(strings.Replace(publicENA, "[study]\n", "[study]\nmode = \"permissive\"\n", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, said, _ = c.manifest("--out", out); code != verifier.ExitFatal || !strings.HasSuffix(said, "! WRITTEN  "+out+", of a study that is not complete  exit 2\n") {
		t.Fatalf("exit %d\n%s", code, said)
	}
	if a := c.attest(out, c.dir); a.ExitCode() != verifier.ExitIncomplete || a.Counts()[manifest.Diverging] != 1 || len(a.Manifest.Incomplete) != 1 {
		t.Fatalf("exit %d: %+v", a.ExitCode(), a)
	}
}

func TestAManifestThatCannotBeWrittenSaysWhy(t *testing.T) {
	c := newCLI(t, publicENA)
	out := filepath.Join(c.dir, "study.json")
	if code, _, errs := c.manifest("--out", out); code != verifier.ExitUsage || !strings.Contains(errs, "no study database at "+filepath.Join(c.dir, "study.db")) {
		t.Fatalf("exit %d: %s", code, errs)
	}
	c.fetched()
	notes := c.put("notes.txt", []byte("the notes of a person\n"))
	for name, k := range map[string]struct {
		args []string
		code int
		says string
	}{
		"no --out":                  {nil, verifier.ExitUsage, "give --out, the manifest to write"},
		"a path":                    {[]string{"--out", out, "a.fastq"}, verifier.ExitUsage, "takes no path (a.fastq)"},
		"a flag that is not there":  {[]string{"--out", out, "--jobs", "2"}, verifier.ExitUsage, "-jobs"},
		"a configuration not there": {[]string{"--out", out, "--config", c.conf + ".gone"}, verifier.ExitUsage, "colligo.toml.gone"},
		"a file of someone":         {[]string{"--out", notes}, verifier.ExitUsage, "notes.txt is there and was not replaced"},
		"a root without the files":  {[]string{"--out", out, "--root", filepath.Join(c.dir, "lab")}, verifier.ExitUsage, "SRR0000001_1.fastq.gz is outside " + filepath.Join(c.dir, "lab")},
		"a folder not there":        {[]string{"--out", filepath.Join(c.dir, "gone", "study.json")}, verifier.ExitFatal, "study.json was not written"},
	} {
		code, said, errs := c.manifest(k.args...)
		if code != k.code || said != "" || !strings.Contains(errs, k.says) {
			t.Errorf("%s: exit %d, %q, %q", name, code, said, errs)
		}
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Error("a refused manifest was written")
	}
	for _, args := range [][]string{nil, {"import"}, {"--out", out}} {
		var stdout, stderr bytes.Buffer
		if code := Manifest(args, &stdout, &stderr); code != verifier.ExitUsage || stdout.Len() > 0 || !strings.Contains(stderr.String(), "it takes export") {
			t.Errorf("%q: exit %d, %s", args, code, stderr.String())
		}
	}
	for _, args := range [][]string{{"-h"}, {"--help"}, {"export", "-h"}} {
		var stdout, stderr bytes.Buffer
		if code := Manifest(args, &stdout, &stderr); code != verifier.ExitOK || !strings.HasPrefix(stderr.String(), "usage: colligo manifest export") || !strings.Contains(stderr.String(), "-journal-mode") {
			t.Errorf("%q: exit %d, %s", args, code, stderr.String())
		}
	}
	c.edit(`DELETE FROM file_groups`)
	if code, said, errs := c.manifest("--out", out); code != verifier.ExitFatal || said != "" || !strings.Contains(errs, "do not lead to its root\nno manifest was written\n") {
		t.Fatalf("exit %d, %q, %q", code, said, errs)
	}
	c.edit(`UPDATE study_meta SET value = CAST('restricted' AS BLOB) WHERE key = 'classification'`)
	if code, _, errs := c.manifest("--out", out); code == verifier.ExitOK || !strings.Contains(errs, "restricted") {
		t.Fatalf("exit %d: the manifest of a restricted study would carry its names: %s", code, errs)
	}
}
