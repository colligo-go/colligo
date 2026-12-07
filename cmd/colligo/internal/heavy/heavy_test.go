package heavy

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/colligo-go/colligo/internal/enafake"
	"github.com/colligo-go/colligo/secret"
	"github.com/colligo-go/colligo/store"
	"github.com/colligo-go/colligo/transport"
	"github.com/colligo-go/colligo/verifier"

	_ "modernc.org/sqlite"
)

type cli struct {
	t    *testing.T
	dir  string
	ena  *enafake.Server
	net  *transport.Client
	conf string
}

func newCLI(t *testing.T, toml string) *cli {
	t.Helper()
	t.Setenv("COLLIGO_DB_PATH", "")
	t.Setenv("COLLIGO_LOG_LEVEL", "")
	c := &cli{t: t, dir: t.TempDir(), ena: enafake.New(t)}
	net, err := transport.New(
		transport.WithHTTPClient(c.ena.HTTPClient()),
		transport.WithDefaultRate(1000),
		transport.WithRate("ebi.ac.uk", 1000),
		transport.WithMaxAttempts(1),
		transport.WithJitter(func(time.Duration) time.Duration { return 0 }),
	)
	if err != nil {
		t.Fatal(err)
	}
	c.net = net
	c.conf = filepath.Join(c.dir, "colligo.toml")
	if err := os.WriteFile(c.conf, []byte(toml), 0o644); err != nil {
		t.Fatal(err)
	}
	c.ena.AddRun("PRJEB0001", "SRR0000001", "PAIRED",
		enafake.File{Base: "SRR0000001_1.fastq.gz", Data: enafake.Gzip(t, enafake.FASTQ("SRR0000001", 20, 50, 'A'))},
		enafake.File{Base: "SRR0000001_2.fastq.gz", Data: enafake.Gzip(t, enafake.FASTQ("SRR0000001", 20, 50, 'C'))})
	return c
}

const publicENA = "[study]\nname = \"demo\"\ndb = \"study.db\"\n\n[sources.ena]\nclassification = \"public\"\n"

func (c *cli) fetch(args ...string) (int, string, string) {
	c.t.Helper()
	var stdout, stderr bytes.Buffer
	code := Fetch(args, &stdout, &stderr, c.net)
	return code, stdout.String(), stderr.String()
}

func TestFetchDownloadsIntoTheStudyAndRecordsTheRun(t *testing.T) {
	c := newCLI(t, publicENA)
	code, stdout, stderr := c.fetch("--config", c.conf, "--json", "ena:PRJEB0001")
	if code != verifier.ExitOK {
		t.Fatalf("exit %d\n%s\n%s", code, stdout, stderr)
	}
	var doc struct {
		ExitCode    int `json:"exit_code"`
		Experiments []struct {
			Complete bool `json:"complete"`
			Files    []struct {
				Name   string `json:"name"`
				Status string `json:"status"`
			} `json:"files"`
		} `json:"experiments"`
	}
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Experiments) != 1 || !doc.Experiments[0].Complete || len(doc.Experiments[0].Files) != 2 || doc.ExitCode != 0 {
		t.Fatalf("document %+v", doc)
	}
	if _, err := os.Stat(filepath.Join(c.dir, "ena", "PRJEB0001", "SRR0000001_2.fastq.gz")); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", "file:"+filepath.Join(c.dir, "study.db")+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var step, shape, hash string
	var exit sql.NullInt64
	if err := db.QueryRow(`SELECT step, argv_shape, config_hash, exit_code FROM tool_runs ORDER BY id DESC LIMIT 1`).Scan(&step, &shape, &hash, &exit); err != nil {
		t.Fatal(err)
	}
	if step != "fetch" || shape != "fetch --config <value> --json <accession>" || !exit.Valid || exit.Int64 != 0 || len(hash) != 64 {
		t.Fatalf("run %s %q %q %v", step, shape, hash, exit)
	}
}

func TestTheTextOutputSaysHowManyFilesAreDone(t *testing.T) {
	c := newCLI(t, publicENA)
	c.ena.Fail("SRR0000001", "SRR0000001_2.fastq.gz", 404)
	code, stdout, _ := c.fetch("--config", c.conf, "PRJEB0001")
	if code == verifier.ExitOK || !strings.Contains(stdout, "1 of 2 files done") || !strings.Contains(stdout, "SRR0000001_2.fastq.gz") {
		t.Fatalf("exit %d\n%s", code, stdout)
	}
}

func TestASourceWithoutClassificationIsRefusedBeforeAnyRequest(t *testing.T) {
	c := newCLI(t, "[study]\ndb = \"study.db\"\n")
	code, _, stderr := c.fetch("--config", c.conf, "ena:PRJEB0001")
	if code != verifier.ExitUsage || !strings.Contains(stderr, "source ena has no classification") || !strings.Contains(stderr, "[sources.ena]") {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if len(c.ena.Requests()) != 0 {
		t.Fatalf("requests were made: %v", c.ena.Requests())
	}
	if _, err := os.Stat(filepath.Join(c.dir, "study.db")); err == nil {
		t.Fatal("a refused fetch created the database")
	}
}

func TestAConfigurationThatTurnsResumeOffIsRefused(t *testing.T) {
	c := newCLI(t, publicENA+"\n[download]\nresume = false\n")
	code, _, stderr := c.fetch("--config", c.conf, "ena:PRJEB0001")
	if code != verifier.ExitUsage || !strings.Contains(stderr, "resume = false is not supported") {
		t.Fatalf("exit %d: %s", code, stderr)
	}
}

func TestUsageErrorsExitOne(t *testing.T) {
	c := newCLI(t, publicENA)
	for _, args := range [][]string{
		{"--config", c.conf},
		{"--config", c.conf, "ncbi:SRR1"},
		{"--config", c.conf, "ena:"},
		{"--config", c.conf, "--jobs", "0", "ena:SRR1"},
		{"--config", c.conf, "--journal-mode", "memory", "ena:SRR1"},
		{"--no-such-flag"},
		{"--config", filepath.Join(c.dir, "missing.toml"), "ena:SRR1"},
	} {
		if code, _, stderr := c.fetch(args...); code != verifier.ExitUsage || stderr == "" {
			t.Errorf("%v: exit %d, %q", args, code, stderr)
		}
	}
	if code, _, stderr := c.fetch("-h"); code != verifier.ExitOK || !strings.Contains(stderr, "usage: colligo fetch") {
		t.Errorf("help: exit %d", code)
	}
}

func TestARestrictedSourceIsRefusedUntilRestrictedModeExists(t *testing.T) {
	c := newCLI(t, "[study]\ndb = \"study.db\"\n\n[sources.ena]\nclassification = \"restricted\"\n")
	code, _, stderr := c.fetch("--config", c.conf, "ena:PRJEB0001")
	if code != verifier.ExitUsage || !strings.Contains(stderr, "restricted") {
		t.Fatalf("exit %d: %s", code, stderr)
	}
}

func TestAnInterruptedFetchIsReportedWithTheCommandThatResumesIt(t *testing.T) {
	c := newCLI(t, publicENA)
	ctx := context.Background()
	st, err := store.Open(ctx, secret.NewName(filepath.Join(c.dir, "study.db")), store.WithStudy("demo", "public"))
	if err != nil {
		t.Fatal(err)
	}
	run, err := st.BeginRun(ctx, store.RunMeta{Step: "fetch", ArgvShape: "fetch <accession>"})
	if err != nil {
		t.Fatal(err)
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(run.SaveSource(ctx, store.Source{ID: "gencode", Classification: "public"}))
	must(run.SaveExperiment(ctx, store.Experiment{ID: "GENCODE 44", Source: "gencode", Type: "reference", ExpectedFileCount: 1}))
	sample := store.Sample{Experiment: "GENCODE 44", Accession: "GENCODE 44", Role: "reference"}
	must(run.SaveSample(ctx, sample))
	url, err := secret.NewEndpoint("https://ftp.ebi.ac.uk/pub/databases/gencode/Gencode_human/release_44/gencode.v44.annotation.gtf.gz")
	must(err)
	_, err = run.SaveFile(ctx, store.File{Sample: sample.ID(), URL: url, Name: secret.NewName(filepath.Join(c.dir, "gencode", "GENCODE_44", "gencode.v44.annotation.gtf.gz")), Format: "gtf.gz", Size: -1})
	must(err)
	must(run.End(verifier.ExitInterrupted))
	must(st.Close())

	_, _, stderr := c.fetch("--config", c.conf, "ena:PRJEB0001")
	if !strings.Contains(stderr, "was interrupted; 1 file is not done (gencode:44)") || !strings.Contains(stderr, "to resume: colligo fetch --config "+c.conf+" gencode:44") {
		t.Fatalf("stderr:\n%s", stderr)
	}
}

func TestTheResumeCommandQuotesWhatTheShellWouldSplit(t *testing.T) {
	in := &store.Interruption{Step: "fetch", StartedAt: "2026-12-06T10:00:00Z", NotDone: 3, Experiments: []store.ExperimentRef{{Source: "ena", ID: "PRJEB1"}, {Source: "gencode", ID: "GENCODE M33"}}}
	got := interruption(in, &fetchSettings{configFile: "my study/colligo.toml", db: "it's.db"})
	want := `to resume: colligo fetch --config 'my study/colligo.toml' --db 'it'\''s.db' ena:PRJEB1 gencode:M33`
	if !strings.Contains(got, want) || !strings.Contains(got, "was killed before it ended; 3 files are not done") {
		t.Fatalf("got %s", got)
	}
}

func TestTheWorstOutcomeDecidesTheExitCode(t *testing.T) {
	for _, c := range []struct{ a, b, want int }{
		{verifier.ExitOK, verifier.ExitIncomplete, verifier.ExitIncomplete},
		{verifier.ExitIncomplete, verifier.ExitFatal, verifier.ExitFatal},
		{verifier.ExitFatal, verifier.ExitUsage, verifier.ExitFatal},
		{verifier.ExitFatal, verifier.ExitInterrupted, verifier.ExitInterrupted},
		{verifier.ExitUsage, verifier.ExitOK, verifier.ExitUsage},
	} {
		if got := worse(c.a, c.b); got != c.want {
			t.Errorf("worse(%d, %d) = %d, want %d", c.a, c.b, got, c.want)
		}
	}
}

func TestDebugLogsTheRequestsAndQuietKeepsTheVerdict(t *testing.T) {
	c := newCLI(t, publicENA)
	code, stdout, stderr := c.fetch("--config", c.conf, "--debug", "--quiet", "--journal-mode", "delete", "ena:SRR0000001")
	if code != verifier.ExitOK || !strings.Contains(stderr, "msg=\"download state\"") || !strings.Contains(stderr, "journal mode delete, as asked") {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if lines := strings.Split(strings.TrimSpace(stdout), "\n"); len(lines) != 2 || !strings.Contains(lines[0], "2 of 2 files done") || lines[1] != verdict(verifier.ExitOK, false) {
		t.Fatalf("quiet output %q", stdout)
	}
}

func TestAnAccessionTheSourceDoesNotUnderstandIsAUsageError(t *testing.T) {
	c := newCLI(t, publicENA)
	code, stdout, _ := c.fetch("--config", c.conf, "ena:not-an-accession")
	if code != verifier.ExitUsage || !strings.Contains(stdout, verdict(verifier.ExitUsage, false)) {
		t.Fatalf("exit %d: %s", code, stdout)
	}
	code, stdout, _ = c.fetch("--config", c.conf, "ena:PRJEB9999")
	if code != verifier.ExitFatal || !strings.Contains(stdout, "PRJEB9999") {
		t.Fatalf("exit %d: %s", code, stdout)
	}
}

func TestARunWithoutFASTQSaysSoAndPromisesNoResume(t *testing.T) {
	c := newCLI(t, publicENA)
	c.ena.AddRun("ERR0000009", "ERR0000009", "SINGLE")
	code, stdout, _ := c.fetch("--config", c.conf, "ena:ERR0000009")
	if code != verifier.ExitIncomplete {
		t.Fatalf("exit %d, want %d\n%s", code, verifier.ExitIncomplete, stdout)
	}
	for _, want := range []string{"colligo fetch ena:ERR0000009 (ERR0000009): the source lists no FASTQ file to download", "running colligo fetch again will not change that"} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("no %q in\n%s", want, stdout)
		}
	}
	for _, refused := range []string{"0 of 0", "resume"} {
		if strings.Contains(stdout, refused) {
			t.Fatalf("%q in\n%s", refused, stdout)
		}
	}
}

func TestARunWithoutFASTQBesideOneThatCanMoveStillPromisesTheResume(t *testing.T) {
	c := newCLI(t, publicENA)
	c.ena.AddRun("ERR0000009", "ERR0000009", "SINGLE")
	c.ena.AddRun("SRR0000003", "SRR0000003", "SINGLE",
		enafake.File{Base: "SRR0000003.fastq.gz", Data: enafake.Gzip(t, enafake.FASTQ("SRR0000003", 10, 50, 'A'))})
	c.ena.Fail("SRR0000003", "SRR0000003.fastq.gz", http.StatusNotFound)
	code, stdout, _ := c.fetch("--config", c.conf, "ena:ERR0000009", "ena:SRR0000003")
	if code == verifier.ExitOK || !strings.Contains(stdout, "the source lists no FASTQ file to download") || !strings.Contains(stdout, verdict(verifier.ExitIncomplete, false)) {
		t.Fatalf("exit %d: a file that can still move keeps the resume\n%s", code, stdout)
	}
}
