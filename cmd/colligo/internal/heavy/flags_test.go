package heavy

import (
	"database/sql"
	"flag"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/internal/config"
	"github.com/colligo-go/colligo/internal/store"
	"github.com/colligo-go/colligo/internal/verifier"
)

const unnamedENA = "[sources.ena]\nclassification = \"public\"\n"

func TestTheDBFlagMovesTheStudyAndNamesItAfterTheDatabase(t *testing.T) {
	c := newCLI(t, unnamedENA)
	db := filepath.Join(c.dir, "elsewhere", "liver.db")
	if code, stdout, stderr := c.fetch("--config", c.conf, "--db", db, "--jobs", "1", "ena:PRJEB0001"); code != verifier.ExitOK {
		t.Fatalf("fetch exit %d\n%s\n%s", code, stdout, stderr)
	}
	if _, err := os.Stat(filepath.Join(c.dir, "study.db")); !os.IsNotExist(err) {
		t.Fatalf("a study.db next to the configuration (%v): --db overrides it", err)
	}
	if _, err := os.Stat(filepath.Join(c.dir, "elsewhere", "ena", "PRJEB0001", "SRR0000001_1.fastq.gz")); err != nil {
		t.Fatalf("the files go next to the database: %v", err)
	}
	conn, err := sql.Open("sqlite", "file:"+db)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	var study []byte
	if err := conn.QueryRow(`SELECT value FROM study_meta WHERE key = 'study_id'`).Scan(&study); err != nil || string(study) != "liver" {
		t.Fatalf("study %q (%v): a study the configuration does not name takes the name of its database", study, err)
	}
	code, stdout, _ := c.verify("--config", c.conf, "--db", db, "--jobs", "1", "--deep")
	if code != verifier.ExitOK || !strings.Contains(stdout, "2 verified") {
		t.Fatalf("verify exit %d\n%s", code, stdout)
	}
}

func TestNoPathOfAStudyActsOnTheTerminal(t *testing.T) {
	const act = "\x1b[2K\r\u202e"
	c := newCLI(t, unnamedENA)
	db := filepath.Join(c.dir, act, "study.db")
	c.ena.Fail("SRR0000001", "SRR0000001_2.fastq.gz", 404)
	for _, step := range []struct {
		run  func(...string) (int, string, string)
		args []string
	}{
		{c.status, []string{"--config", c.conf, "--db", db}},
		{c.verify, []string{"--config", c.conf, "--db", db}},
		{c.fetch, []string{"--config", c.conf, "--db", db, "ena:PRJEB0001"}},
		{c.verify, []string{"--config", c.conf, "--db", db, "--deep"}},
		{c.status, []string{"--config", c.conf, "--db", db}},
		{c.fetch, []string{"--" + act}},
		{c.verify, []string{"--" + act}},
		{c.status, []string{"--" + act}},
		{c.lock, []string{"--db", db}},
		{c.manifest, []string{"--db", db, "--out", filepath.Join(c.dir, act, "m.json")}},
		{c.lock, []string{"--" + act}},
		{c.manifest, []string{"--" + act}},
		{c.verify, []string{act}},
		{c.status, []string{act}},
		{c.lock, []string{act}},
		{c.manifest, []string{"--out", "m.json", act}},
	} {
		_, stdout, stderr := step.run(step.args...)
		if stdout+stderr == "" {
			t.Errorf("%q says nothing", step.args)
		}
		for _, line := range strings.Split(stdout+stderr, "\n") {
			if strings.ContainsFunc(line, func(r rune) bool { return !strconv.IsPrint(r) }) {
				t.Errorf("%q writes %q", step.args, line)
			}
		}
	}
}

func TestJobsBelowOneIsAUsageError(t *testing.T) {
	c := newCLI(t, publicENA)
	for name, run := range map[string]func(...string) (int, string, string){"fetch": c.fetch, "verify": c.verify} {
		args := []string{"--config", c.conf, "--jobs", "0"}
		if name == "fetch" {
			args = append(args, "ena:PRJEB0001")
		}
		if code, _, stderr := run(args...); code != verifier.ExitUsage || !strings.Contains(stderr, "--jobs takes a number of files above 0") {
			t.Fatalf("%s: exit %d, %q", name, code, stderr)
		}
	}
	if len(c.ena.Requests()) != 0 {
		t.Fatalf("%d requests: a usage error asks nothing of the source", len(c.ena.Requests()))
	}
}

func TestTheConnectionsOfAFileComeFromTheConfigurationAndThenTheFlag(t *testing.T) {
	const three = publicENA + "\n[download]\nconnections = 3\n"
	for _, k := range []struct {
		toml  string
		flags []string
		first string
	}{
		{publicENA, nil, "bytes=0-"},
		{publicENA, []string{"--connections", "2"}, "bytes=0-8388607"},
		{three, nil, "bytes=0-8388607"},
		{three, []string{"--connections", "1"}, "bytes=0-"},
	} {
		c := newCLI(t, k.toml)
		args := append([]string{"--config", c.conf}, append(k.flags, "ena:PRJEB0001")...)
		if code, stdout, stderr := c.fetch(args...); code != verifier.ExitOK {
			t.Fatalf("%q: exit %d\n%s\n%s", k.flags, code, stdout, stderr)
		}
		if got := c.ena.Ranges(); len(got) != 2 || got[0] != k.first || got[1] != k.first {
			t.Errorf("%q over %q: ranges %v, want %s for each file", k.flags, k.toml, got, k.first)
		}
	}
	c := newCLI(t, publicENA)
	if code, _, stderr := c.fetch("--config", c.conf, "--connections", "0", "ena:PRJEB0001"); code != verifier.ExitUsage || !strings.Contains(stderr, "--connections takes a number of connections above 0") || len(c.ena.Requests()) != 0 {
		t.Fatalf("exit %d, %q, %d requests", code, stderr, len(c.ena.Requests()))
	}
}

func TestADatabaseThatCannotBeOpenedStopsEveryHeavyCommandBeforeItStarts(t *testing.T) {
	c := newCLI(t, publicENA)
	blocker := filepath.Join(c.dir, "blocker")
	if err := os.WriteFile(blocker, []byte("a file, not a directory"), 0o644); err != nil {
		t.Fatal(err)
	}
	db := filepath.Join(blocker, "study.db")
	cases := map[string]struct {
		run  func(...string) (int, string, string)
		args []string
		want string
	}{
		"fetch":  {c.fetch, []string{"--config", c.conf, "--db", db, "ena:PRJEB0001"}, "nothing was downloaded"},
		"verify": {c.verify, []string{"--config", c.conf, "--db", db}, "the study database at " + db + " cannot be read"},
		"status": {c.status, []string{"--config", c.conf, "--db", db}, "colligo status:"},
	}
	for name, k := range cases {
		code, _, stderr := k.run(k.args...)
		if code != verifier.ExitFatal || !strings.Contains(stderr, k.want) {
			t.Fatalf("%s: exit %d, %q", name, code, stderr)
		}
	}
	if len(c.ena.Requests()) != 0 {
		t.Fatalf("%d requests: a study that cannot be opened downloads nothing", len(c.ena.Requests()))
	}
}

func TestARefusalToOpenTheStudyIsUsageAndAFailureIsFatal(t *testing.T) {
	for err, want := range map[error]int{
		&store.BusyError{}:        verifier.ExitUsage,
		&store.JournalModeError{}: verifier.ExitUsage,
		&store.OpenError{}:        verifier.ExitFatal,
		&store.ContractError{}:    verifier.ExitFatal,
	} {
		if got := codeOf(err); got != want {
			t.Errorf("%T exits %d, want %d", err, got, want)
		}
	}
}

func TestTheJobsOfACommandAreItsOwn(t *testing.T) {
	t.Setenv("COLLIGO_DB_PATH", "")
	t.Setenv("COLLIGO_LOG_LEVEL", "")
	defaults := config.Default()
	for command, want := range map[string][2]int{
		"fetch":  {7, defaults.Verify.Workers},
		"adopt":  {defaults.Download.Workers, 7},
		"verify": {defaults.Download.Workers, 7},
	} {
		s := &fetchSettings{command: command}
		fs := flag.NewFlagSet(command, flag.ContinueOnError)
		fs.IntVar(&s.jobs, "jobs", 0, "")
		if err := fs.Parse([]string{"--jobs", "7"}); err != nil {
			t.Fatal(err)
		}
		cfg, err := settle(s, fs)
		if got := [2]int{cfg.Download.Workers, cfg.Verify.Workers}; err != nil || got != want {
			t.Errorf("%s --jobs 7: %d downloads and %d reads at a time, want %v (%v)", command, got[0], got[1], want, err)
		}
	}
}
