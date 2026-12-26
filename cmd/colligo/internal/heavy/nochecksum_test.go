package heavy

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/internal/enafake"
	"github.com/colligo-go/colligo/internal/facts"
	"github.com/colligo-go/colligo/internal/manifest"
	jsonout "github.com/colligo-go/colligo/internal/render/json"
	"github.com/colligo-go/colligo/internal/render/text"
	"github.com/colligo-go/colligo/internal/render/theme"
	"github.com/colligo-go/colligo/internal/verifier"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
	"github.com/colligo-go/colligo/source"
	"github.com/colligo-go/colligo/source/ena"
	"github.com/colligo-go/colligo/transport"
)

type lab struct {
	source.Source
	publishes func(run string, a *model.Artifact)
}

func (lab) ID() string { return "lab" }

func (l lab) Fetch(ctx context.Context, accession string) (source.Fetched, error) {
	fetched, err := l.Source.Fetch(ctx, accession)
	fetched.Experiment.Source = "lab"
	for i := range fetched.Raw {
		fetched.Raw[i].Source = "lab"
	}
	for _, s := range fetched.Samples {
		for i := range s.Artifacts {
			l.publishes(s.Accession, &s.Artifacts[i])
		}
	}
	return fetched, err
}

func (c *cli) fetchLab(publishes func(run string, a *model.Artifact), args ...string) (int, string) {
	c.t.Helper()
	outside, err := AdaptersOf([]func(transport.Transport) source.Source{func(net transport.Transport) source.Source {
		return lab{ena.New(ena.WithTransport(net)), publishes}
	}})
	if err != nil {
		c.t.Fatal(err)
	}
	var out bytes.Buffer
	code := fetchFrom(outside, append([]string{"--config", c.conf}, args...), &out, &out, c.net)
	return code, out.String()
}

func TestAStudySaysWhichFilesItsSourcePublishesNoChecksumFor(t *testing.T) {
	c := newCLI(t, strings.Replace(publicENA, "sources.ena", "sources.lab", 1))
	c.ena.AddRun("PRJEB0001", "SRR0000002", "SINGLE", enafake.File{Base: "SRR0000002.fastq.gz", Data: enafake.Gzip(t, enafake.FASTQ("SRR0000002", 20, 50, 'G'))})
	paired := func(run string, a *model.Artifact) {
		if run == "SRR0000002" {
			a.MD5 = ""
		}
	}

	const line = "  · the source publishes no checksum for 1 file: its content is the one that came, and nothing published says that it arrived whole\n"
	code, stdout := c.fetchLab(paired, "lab:PRJEB0001")
	if code != verifier.ExitOK || stdout != "colligo fetch lab:PRJEB0001 (PRJEB0001): 3 of 3 files done\n"+line+"every file is done and verified; the source publishes no checksum for 1 of them\n" {
		t.Errorf("fetch: exit %d\n%s", code, stdout)
	}
	_, stdout = c.fetchLab(paired, "--json", "lab:PRJEB0001")
	if n := strings.Count(stdout, `"source_checksum": "none"`); n != 1 {
		t.Errorf("fetch --json marks %d files\n%s", n, stdout)
	}

	_, stdout, _ = c.status("--config", c.conf)
	contains(t, stdout, "custody: 3 verified, 0 adopted, 0 stale, 0 unverified, 0 invalid\n"+line,
		"✓ COMPLETE AND VERIFIED  every file was read and passed within the window; the source publishes no checksum for 1 of them  exit 0\n")
	_, stdout, _ = c.status("--config", c.conf, "--json")
	if n := strings.Count(stdout, `"source_checksum": "none"`); n != 1 {
		t.Errorf("status --json marks %d files\n%s", n, stdout)
	}

	out := filepath.Join(c.dir, "study.json")
	if code, stdout, _ := c.manifest("--out", out); code != verifier.ExitOK || stdout != "colligo manifest export: 3 files of the study demo: 3 verified\n"+line+"✓ WRITTEN  "+out+"; the source publishes no checksum for 1 of them  exit 0\n" {
		t.Errorf("manifest: exit %d\n%s", code, stdout)
	}
	attested := c.attest(out, c.dir)
	marked := 0
	for _, f := range attested.Manifest.Files {
		if f.SourceChecksum == manifest.NoChecksum {
			marked++
		}
	}
	var said bytes.Buffer
	if err := text.Attest(&said, attested, text.Options{Theme: theme.NoColor(), Width: 200}); err != nil || marked != 1 {
		t.Fatalf("%d files marked (%v)", marked, err)
	}
	var document bytes.Buffer
	if err := jsonout.Attest(&document, attested, secret.NewName(out), secret.NewName(c.dir)); err != nil || strings.Count(document.String(), `"source_checksum": "none"`) != 1 {
		t.Errorf("attest --json (%v)\n%s", err, document.String())
	}
	contains(t, said.String(), "what 1 file was when it left its source: the source publishes no checksum for it, so it is the file that the study downloaded, and nothing published says that it arrived whole")
}

func TestAStudySaysHowLittleASumOf16BitsIs(t *testing.T) {
	c := newCLI(t, strings.Replace(publicENA, "sources.ena", "sources.lab", 1))
	sums := map[string]string{}
	for _, name := range []string{"SRR0000002", "SRR0000003"} {
		data := enafake.Gzip(t, enafake.FASTQ(name, 20, 50, 'G'))
		read, err := facts.Compute(context.Background(), bytes.NewReader(data), facts.Options{ComputeBSDSum: true})
		if err != nil {
			t.Fatal(err)
		}
		c.ena.AddRun("PRJEB0002", name, "SINGLE", enafake.File{Base: name + ".fastq.gz", Data: data})
		sums[name] = read.BSDSum()
	}
	summed := func(run string, a *model.Artifact) { a.MD5, a.BSDSum = "", sums[run] }

	const line = "  · the source publishes only a sum of 16 bits for 2 files: each file matches it, as 1 damaged file in 65,536 would\n"
	code, stdout := c.fetchLab(summed, "lab:PRJEB0002")
	if code != verifier.ExitOK || stdout != "colligo fetch lab:PRJEB0002 (PRJEB0002): 2 of 2 files done\n"+line+"every file is done and verified; the source publishes only a sum of 16 bits for 2 of them\n" {
		t.Errorf("fetch: exit %d\n%s", code, stdout)
	}
	_, fetched := c.fetchLab(summed, "--json", "lab:PRJEB0002")
	_, held, _ := c.status("--config", c.conf, "--json")
	for what, document := range map[string]string{"fetch": fetched, "status": held} {
		if strings.Count(document, `"source_checksum": "weak"`) != 2 {
			t.Errorf("%s --json\n%s", what, document)
		}
	}
	_, stdout, _ = c.status("--config", c.conf)
	contains(t, stdout, line, "✓ COMPLETE AND VERIFIED  every file was read and passed within the window; the source publishes only a sum of 16 bits for 2 of them  exit 0\n")

	out := filepath.Join(c.dir, "study.json")
	if code, stdout, _ := c.manifest("--out", out); code != verifier.ExitOK || !strings.Contains(stdout, line) {
		t.Errorf("manifest: exit %d\n%s", code, stdout)
	}
	var said bytes.Buffer
	if err := text.Attest(&said, c.attest(out, c.dir), text.Options{Theme: theme.NoColor(), Width: 300}); err != nil {
		t.Fatal(err)
	}
	contains(t, said.String(), "what 2 files were when they left their source, but for a sum of 16 bits each: the source publishes no other checksum for them, and 1 damaged file in 65,536 would match it too")
}

func TestAFileThatWasComparedWithTheSHA256OfItsSourceHasNoCaveat(t *testing.T) {
	c := newCLI(t, strings.Replace(publicENA, "sources.ena", "sources.lab", 1))
	data := enafake.Gzip(t, enafake.FASTQ("SRR0000002", 20, 50, 'G'))
	c.ena.AddRun("PRJEB0002", "SRR0000002", "SINGLE", enafake.File{Base: "SRR0000002.fastq.gz", Data: data})
	code, fetched := c.fetchLab(func(_ string, a *model.Artifact) {
		a.MD5, a.SHA256 = "", fmt.Sprintf("%x", sha256.Sum256(data))
	}, "lab:PRJEB0002")
	_, held, _ := c.status("--config", c.conf)
	_, document, _ := c.status("--config", c.conf, "--json")
	if code != verifier.ExitOK || !strings.Contains(held, "COMPLETE AND VERIFIED") || strings.Contains(fetched+held+document, "checksum") {
		t.Errorf("exit %d\n%s%s%s", code, fetched, held, document)
	}
}

func TestAStudyWhoseSourcePublishesEveryChecksumSaysNothingOfThem(t *testing.T) {
	c := newCLI(t, publicENA)
	c.fetched()
	_, fetched, _ := c.fetch("--config", c.conf, "ena:PRJEB0001")
	_, held, _ := c.status("--config", c.conf)
	_, document, _ := c.status("--config", c.conf, "--json")
	if all := fetched + held + document; strings.Contains(all, "checksum") {
		t.Errorf("a checksum is named\n%s", all)
	}
}
