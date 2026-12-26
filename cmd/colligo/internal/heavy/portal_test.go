package heavy

import (
	"bytes"
	"context"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/colligo-go/colligo/cmd/colligo/internal/doors"
	"github.com/colligo-go/colligo/internal/config"
	"github.com/colligo-go/colligo/internal/enafake"
	"github.com/colligo-go/colligo/internal/encodefake"
	"github.com/colligo-go/colligo/internal/verifier"
	"github.com/colligo-go/colligo/logf"
	"github.com/colligo-go/colligo/secret"
	"github.com/colligo-go/colligo/source"
	"github.com/colligo-go/colligo/source/encode"
	"github.com/colligo-go/colligo/transport"
)

const (
	publicENCODE = "[study]\nname = \"demo\"\ndb = \"study.db\"\n\n[sources.encode]\nclassification = \"public\"\n"
	asDownloaded = "colligo fetch encode:ENCSR000AAA (ENCSR000AAA): 3 of 3 files done\n"
	stillThere   = "colligo recheck encode:ENCSR000AAA (ENCSR000AAA): 3 of 3 files as the source declares them now\n"
	leaveOne     = "a run above and the one that the source put in its place hold the same reads; name one of the two in left_out, as colligo fetch -h shows"
)

func portalFile(t *testing.T, number string, reads int, base byte) encodefake.File {
	return encodefake.File{Experiment: "ENCSR000AAA", Accession: number, Library: "ENCLB" + number[5:], Data: enafake.Gzip(t, enafake.FASTQ(number, reads, 50, base))}
}

func newPortalCLI(t *testing.T, toml string, opts ...transport.Option) (*cli, *encodefake.Server) {
	t.Helper()
	c, portal := newCLI(t, toml), encodefake.New(t)
	first, second := portalFile(t, "ENCFF001AAA", 40, 'A'), portalFile(t, "ENCFF002AAA", 40, 'C')
	second.Data = enafake.Gzip(t, enafake.FASTQ("ENCFF001AAA", 40, 50, 'C'))
	first.End, first.Mate, second.End, second.Mate = "1", second.Accession, "2", first.Accession
	portal.Put(first, second, portalFile(t, "ENCFF003AAA", 30, 'G'))
	net, err := transport.New(encode.New().Hosts(), append(opts,
		transport.WithHTTPClient(portal.HTTPClient()),
		transport.WithDefaultRate(1000),
		transport.WithMaxAttempts(1),
		transport.WithJitter(func(time.Duration) time.Duration { return 0 }),
	)...)
	if err != nil {
		t.Fatal(err)
	}
	c.net = net
	return c, portal
}

func (c *cli) prints(run func(...string) (int, string, string), wantCode int, want string, args ...string) {
	c.t.Helper()
	if code, stdout, stderr := run(args...); code != wantCode || stdout != want {
		c.t.Errorf("exit %d, want %d\n%s\nwant\n%s\n%s", code, wantCode, stdout, want, stderr)
	}
}

func TestAStudySaysThatThePortalRevokedAFileItHas(t *testing.T) {
	c, portal := newPortalCLI(t, publicENCODE)
	c.prints(c.fetch, verifier.ExitOK, asDownloaded+"every file is done and verified\n", "--config", c.conf, "ENCSR000AAA")
	c.prints(c.recheck, verifier.ExitOK, stillThere+nothingChanged+"  exit 0\n")

	portal.Change("ENCFF002AAA", func(f *encodefake.File) { f.Status = "revoked" })
	const revoked = "  ✗ ENCFF001AAA  source_status: The source marks run ENCFF001AAA as revoked, not public.\n"
	c.prints(c.recheck, verifier.ExitIncomplete, stillThere+revoked+partIsGone+"  exit 3\n")
	c.prints(c.fetch, verifier.ExitIncomplete, asDownloaded+revoked+"the study is incomplete: every file is downloaded and intact, but a check above failed, and running colligo fetch again will not change that\n", "--config", c.conf, "encode:ENCSR000AAA")
	_, stdout, _ := c.status("--config", c.conf)
	contains(t, stdout, "encode:ENCSR000AAA  incomplete", "  blocking  source_status  encode/ENCSR000AAA/ENCFF001AAA_2.fastq.gz: ", "INCOMPLETE  ")

	c.leavesOut("ENCFF001AAA: revoked by ENCODE")
	c.prints(c.recheck, verifier.ExitOK, "colligo recheck encode:ENCSR000AAA (ENCSR000AAA): 1 of 1 files as the source declares them now, without ENCFF001AAA\n"+
		"  – ENCFF001AAA  left out by the configuration: revoked by ENCODE\n"+nothingChanged+"; the configuration leaves out 1 run  exit 0\n")
}

func (c *cli) leavesOut(entry string) {
	c.t.Helper()
	if err := os.WriteFile(c.conf, []byte(publicENCODE+"\n[experiments.ENCSR000AAA]\nleft_out = [\""+entry+"\"]\n"), 0o644); err != nil {
		c.t.Fatal(err)
	}
}

func TestAStudySaysWhatThePortalArchivedAndWhatItDoesNotTake(t *testing.T) {
	c, portal := newPortalCLI(t, publicENCODE)
	c.fetch("--config", c.conf, "ENCSR000AAA")
	portal.Change("ENCFF003AAA", func(f *encodefake.File) { f.Status, f.Successor = "archived", "ENCFF777REF" })
	bad, old := portalFile(t, "ENCFF004AAA", 20, 'T'), portalFile(t, "ENCFF005AAA", 21, 'T')
	bad.Status, old.Status = "revoked", "archived"
	portal.Put(bad, old)
	const said = "  · ENCFF003AAA  the source marks its files as archived, superseded by ENCFF777REF; nothing is wrong with them, and they stay in the study\n" +
		"  · the source lists runs that a study does not take: 1 archived (ENCFF005AAA), 1 revoked (ENCFF004AAA)\n"
	c.prints(c.fetch, verifier.ExitOK, asDownloaded+said+"every file is done and verified\n", "--config", c.conf, "ENCSR000AAA")
	c.prints(c.recheck, verifier.ExitOK, stillThere+said+nothingChanged+"  exit 0\n")
	c.prints(c.fetch, verifier.ExitOK, asDownloaded+"every file is done and verified\n", "--config", c.conf, "--quiet", "ENCSR000AAA")
	for name, run := range map[string]func(...string) (int, string, string){"fetch": c.fetch, "recheck": c.recheck} {
		args := []string{"--config", c.conf, "--json", "ENCSR000AAA"}
		_, stdout, _ := run(args...)
		if archived, aside := fieldOf(t, stdout, "experiments", "runs_archived"), fieldOf(t, stdout, "experiments", "runs_set_aside"); archived != `[{"run":"ENCFF003AAA","reason":"archived,supersededbyENCFF777REF"}]` || aside != `[{"run":"ENCFF004AAA","reason":"revoked"},{"run":"ENCFF005AAA","reason":"archived"}]` {
			t.Errorf("%s: archived %s, set aside %s", name, archived, aside)
		}
	}
	if code, stdout, _ := c.status("--config", c.conf, "--require-complete"); code != verifier.ExitOK {
		t.Errorf("status: exit %d\n%s", code, stdout)
	}
}

func TestAStudyIsAskedWhichOfTwoRunsWithTheSameReadsItKeeps(t *testing.T) {
	c, portal := newPortalCLI(t, publicENCODE)
	other := portalFile(t, "ENCFF008AAA", 5, 'A')
	other.Experiment = "ENCSR000BBB"
	portal.Put(other)
	c.fetch("--config", c.conf, "ENCSR000AAA", "ENCSR000BBB")
	portal.Put(portalFile(t, "ENCFF009AAA", 30, 'T'))
	portal.Change("ENCFF003AAA", func(f *encodefake.File) { f.Status, f.Successor = "archived", "ENCFF009AAA" })
	const (
		twice = "  ✗ ENCFF003AAA  source_run_replaced: The source archived run ENCFF003AAA and lists ENCFF009AAA in its place, with the same reads.\n"
		added = "  ✗ ENCSR000AAA: the source set changed since the last fetch or recheck: added ENCFF009AAA/ENCFF009AAA.fastq.gz; colligo status lists the discrepancies\n"
	)
	for _, changed := range []string{added, ""} {
		c.prints(c.fetch, verifier.ExitIncomplete, "colligo fetch encode:ENCSR000AAA (ENCSR000AAA): 3 of 4 files done, and nothing was downloaded\n"+twice+changed+"the study is incomplete: "+leaveOne+"\n", "--config", c.conf, "--quiet", "ENCSR000AAA")
	}
	if code, stdout, _ := c.recheck(); code != verifier.ExitIncomplete || !strings.Contains(stdout, twice) || !strings.HasSuffix(stdout, "✗ CHANGED  "+leaveOne+"  exit 3\n") {
		t.Errorf("recheck: exit %d\n%s", code, stdout)
	}
	_, stdout, _ := c.status("--config", c.conf)
	contains(t, stdout, "  blocking  source_run_replaced  encode:ENCSR000AAA: ENCFF003AAA: the source archived it and lists ENCFF009AAA in its place, with the same reads\n", "INCOMPLETE  the study has a run and the one that the source put in its place, with the same reads")
	c.prints(c.fetch, verifier.ExitOK, "colligo fetch encode:ENCSR000AAA (ENCSR000AAA): 4 of 4 files done\n"+twice+"the study is incomplete: "+leaveOne+"\n", "--config", c.conf, "--quiet", "--permissive", "ENCSR000AAA")

	c.leavesOut("ENCFF003AAA: the same reads as ENCFF009AAA")
	c.prints(c.fetch, verifier.ExitOK, "colligo fetch encode:ENCSR000AAA (ENCSR000AAA): 3 of 3 files done, without ENCFF003AAA\nevery file is done and verified; the configuration leaves out 1 run\n", "--config", c.conf, "--quiet", "ENCSR000AAA")
	if code, stdout, _ := c.status("--config", c.conf, "--require-complete"); code != verifier.ExitOK {
		t.Errorf("status: exit %d\n%s", code, stdout)
	}
}

func TestAnExperimentWhoseFilesThePortalDoesNotHaveIsNotComplete(t *testing.T) {
	c, portal := newPortalCLI(t, publicENCODE)
	for _, number := range []string{"ENCFF001AAA", "ENCFF002AAA", "ENCFF003AAA"} {
		portal.Change(number, func(f *encodefake.File) { f.NotThere = true })
	}
	c.prints(c.fetch, verifier.ExitIncomplete, "colligo fetch encode:ENCSR000AAA (ENCSR000AAA): the source lists no FASTQ file to download\n"+
		"the study is incomplete: the source lists nothing to download for a run above, and running colligo fetch again will not change that; to go on without it, name it in left_out, as colligo fetch -h shows\n", "--config", c.conf, "ENCSR000AAA")
	if asked := portal.Requests(); len(asked) != 0 {
		t.Errorf("asked for %q", asked)
	}
}

func TestTheSignedAddressOfADownloadIsInNothingThatColligoWrites(t *testing.T) {
	var said bytes.Buffer
	c, portal := newPortalCLI(t, publicENCODE, transport.WithLogger(logf.NewLogger(&said, slog.LevelDebug)))
	keep := func(_ int, stdout, stderr string) { said.WriteString(stdout + stderr) }
	keep(c.fetch("--config", c.conf, "--debug", "--json", "ENCSR000AAA"))
	portal.Change("ENCFF001AAA", func(f *encodefake.File) { f.NotThere = true })
	portal.Put(portalFile(t, "ENCFF009AAA", 11, 'T'))
	keep(c.fetch("--config", c.conf, "--debug", "ENCSR000AAA"))
	keep(c.recheck("--debug"))
	keep(c.status("--config", c.conf, "--json"))
	keep(c.lock("--out", filepath.Join(c.dir, "colligo.lock")))
	if asked := portal.Requests(); len(asked) != 4 || !strings.Contains(said.String(), "https://www.encodeproject.org/files/ENCFF009AAA/") {
		t.Fatalf("asked for %q\n%s", asked, said.String())
	}
	if strings.Contains(said.String(), encodefake.Signature) {
		t.Errorf("the output shows the signature:\n%s", said.String())
	}
	if kept := bodiesKept(t, filepath.Join(c.dir, "study.db")); !bytes.Contains(kept, []byte("ENCFF001AAA")) || bytes.Contains(kept, []byte(encodefake.Signature)) {
		t.Errorf("the answers kept:\n%s", kept)
	}
	if err := filepath.WalkDir(c.dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		if bytes.Contains(data, []byte(encodefake.Signature)) {
			t.Errorf("%s holds the signature", path)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func TestTheRateLimitOfENCODESpacesItsSearches(t *testing.T) {
	c, portal := newPortalCLI(t, publicENCODE+"rate_limit = 1\n")
	cfg, err := config.Load(secret.NewName(c.conf))
	if err != nil {
		t.Fatal(err)
	}
	net, _, err := doors.Network(nil, []source.Source{encode.New()}, nil, append(requestRates(cfg), transport.WithHTTPClient(portal.HTTPClient()))...)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	for range 2 {
		if _, err := encode.New(encode.WithTransport(net)).Fetch(context.Background(), "ENCSR000AAA"); err != nil {
			t.Fatal(err)
		}
	}
	if took := time.Since(start); took < 900*time.Millisecond {
		t.Errorf("two searches in %v with a limit of 1 a second", took)
	}
	if code, stdout, stderr := c.fetch("--config", c.conf, "ENCSR000AAA"); code != verifier.ExitOK {
		t.Errorf("exit %d\n%s%s", code, stdout, stderr)
	}
}
