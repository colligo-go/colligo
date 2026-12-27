package heavy

import (
	"bytes"
	"database/sql"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/internal/enafake"
	"github.com/colligo-go/colligo/internal/verifier"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/source"
	"github.com/colligo-go/colligo/source/ena"
	"github.com/colligo-go/colligo/transport"
)

func (c *cli) redacted(args ...string) string {
	c.t.Helper()
	var stdout, stderr bytes.Buffer
	if code := redactFrom(nil, append([]string{"--config", c.conf}, args...), &stdout, &stderr); code != verifier.ExitOK || stderr.Len() != 0 {
		c.t.Fatalf("exit %d\n%s%s", code, stdout.String(), stderr.String())
	}
	return stdout.String()
}

func TestWhatIsPastedInPublicNamesNothingOfTheStudy(t *testing.T) {
	w := newRestricted(t)
	place := filepath.Join(w.dir, canary)
	if err := os.Mkdir(place, 0o700); err != nil {
		t.Fatal(err)
	}
	conf := filepath.Join(place, canary+".toml")
	text := strings.NewReplacer("trial", canary, "study.db", canary+".db", "clinic", "clinic_"+strings.ToLower(canary)).Replace(restrictedStudy) + "credential_file = \"" + canary + ".key\"\n"
	if err := os.WriteFile(conf, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	w.conf = conf
	outside := Adapters{"clinic_" + strings.ToLower(canary): func(net transport.Transport) source.Source { return keyedENA{ena.New(ena.WithTransport(net))} }}
	w.ena.AddRun("PRJEB0009", "SRR0000009", "PAIRED",
		enafake.File{Base: "SRR0000009_" + canary + "_R1.fastq.gz", Data: enafake.Gzip(t, enafake.FASTQ(canary, 20, 50, 'A'))},
		enafake.File{Base: "SRR0000009_" + canary + "_R2.fastq.gz", Data: enafake.Gzip(t, enafake.FASTQ(canary, 30, 50, 'C'))})
	w.do(verifier.ExitIncomplete, w.fetched, "--config", conf, "ena:PRJEB0009")
	w.do(verifier.ExitFatal, w.fetched, "--config", conf, "ena:PRJEB0404")
	db, err := sql.Open("sqlite", "file:"+filepath.Join(place, canary+".db"))
	if err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{
		`INSERT INTO file_events (run_id, file_id, to_status, reason, occurred_at) SELECT 1, min(id), 'failed', 'https://` + canary + `.org/: unexpected status 503 (` + canary + `)', '2999-01-01T00:00:00.000Z' FROM files`,
		`INSERT INTO discrepancies (run_id, field, severity, created_at) VALUES (1, '` + canary + `', 'fatal', '2998-01-01T00:00:00.000Z')`,
	} {
		if _, err := db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	var said bytes.Buffer
	for _, args := range [][]string{{}, {"--json"}, {"--offline"}, {"--journal-mode", "delete"}} {
		doctorFrom(outside, append([]string{"--config", conf}, args...), &said, &said, w.net)
	}
	if code := redactFrom(outside, []string{"--config", conf}, &said, &said); code != verifier.ExitOK {
		t.Errorf("exit %d", code)
	}
	if err := os.WriteFile(filepath.Join(place, canary+".db"), []byte(canary), 0o600); err != nil {
		t.Fatal(err)
	}
	doctorFrom(outside, []string{"--config", conf}, &said, &said, w.net)
	contains(t, said.String(), "source_other_1", "configuration: withheld", "study: restricted", "source other_1: restricted", "failure 1: fetch, file_failed, status_503\n", "failure 2: fetch, other, fatal\n", "failure 3: fetch, run_exit_2\n", "SQLITE_NOTADB", "its key cannot be used, credential_file: ")
	w.holdsNone("what doctor and redact-report write", strings.ToLower(said.String()), map[string]string{
		"the sentinel": strings.ToLower(canary), "an accession": "prjeb000", "a run": "srr000", "the folder": strings.ToLower(filepath.Base(w.dir)), "a file": "fastq",
	})
}

func TestARedactedReportHasTheKindOfEachFailureAndNoMessage(t *testing.T) {
	t.Setenv("COLLIGO_SYNC_DIRS", "")
	c := newCLI(t, publicENA)
	c.brokenAtTheSource()
	code, _, stderr := c.fetch("--config", c.conf, "ena:PRJEB0001", "ena:PRJEB0002")
	if code == verifier.ExitOK {
		t.Fatalf("exit %d\n%s", code, stderr)
	}
	said := c.redacted()
	if strings.Contains(said, "PRJEB") || strings.Contains(said, c.dir) || strings.Contains(said, "demo") {
		t.Errorf("it names something of the study\n%s", said)
	}
	var names []string
	for line := range strings.Lines(said) {
		name, _, _ := strings.Cut(line, ":")
		names = append(names, strings.TrimSpace(name))
	}
	want := []string{"colligo redact-report, format 1", "version", "commit", "go", "system", "study", "configuration", "source ena", "sqlite", "filesystem", "pragma busy_timeout", "pragma foreign_keys", "pragma journal_mode", "pragma synchronous"}
	for _, status := range model.Statuses() {
		want = append(want, "files "+string(status))
	}
	if !slices.Equal(names[:len(want)], want) || !slices.Contains(names, "failure 1") || names[len(names)-1] != "check source_ena" {
		t.Errorf("the lines are %q", names)
	}
	contains(t, said, "study: public\n", "files done: 2\n", "check known_hashes: ok\n", "check source_ena: not_checked\n")
}
