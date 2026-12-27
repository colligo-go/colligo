package heavy

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/colligo-go/colligo/internal/doctor"
	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/internal/verifier"
	"github.com/colligo-go/colligo/source/ena"
	"github.com/colligo-go/colligo/transport"
)

func (c *cli) doctor(args ...string) (int, string, string) {
	c.t.Helper()
	var stdout, stderr bytes.Buffer
	code := doctorFrom(nil, append([]string{"--config", c.conf}, args...), &stdout, &stderr, c.net)
	return code, stdout.String(), stderr.String()
}

func (c *cli) examined(wantCode int, args ...string) map[string]doctor.Check {
	c.t.Helper()
	code, stdout, stderr := c.doctor(append([]string{"--json"}, args...)...)
	var doc doctorDoc
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		c.t.Fatalf("exit %d, %v\n%s%s", code, err, stdout, stderr)
	}
	if code != wantCode || doc.ExitCode != wantCode || doc.SchemaVersion != 1 {
		c.t.Errorf("exit %d and %d in the document, want %d\n%s%s", code, doc.ExitCode, wantCode, stdout, stderr)
	}
	out := map[string]doctor.Check{}
	for _, check := range doc.Checks {
		out[check.ID] = check
	}
	return out
}

func (c *cli) nobodyAnswers() { c.everyHost(outOfReach) }

func (c *cli) everyHost(says answers) {
	c.t.Helper()
	net, err := transport.New(ena.New().Hosts(), transport.WithDefaultRate(1000), transport.WithMaxAttempts(1), transport.WithHTTPClient(&http.Client{Transport: says}))
	if err != nil {
		c.t.Fatal(err)
	}
	c.net = net
}

func TestDoctorPassesAStudyThatIsWellAndRecordsNothing(t *testing.T) {
	t.Setenv("COLLIGO_SYNC_DIRS", "")
	c := newCLI(t, publicENA)
	for id, check := range c.examined(verifier.ExitOK) {
		if slices.Contains([]string{"database", "clock", "canary", "earlier_run"}, id) != (check.State == doctor.NotChecked) {
			t.Errorf("before the first fetch, %+v", check)
		}
	}
	c.fetched()
	before, err := os.ReadDir(c.dir)
	if err != nil {
		t.Fatal(err)
	}
	for id, check := range c.examined(verifier.ExitOK) {
		if check.State != doctor.OK {
			t.Errorf("%s: %+v", id, check)
		}
	}
	code, stdout, stderr := c.doctor()
	if code != verifier.ExitOK || stderr != "" {
		t.Errorf("exit %d\n%s%s", code, stdout, stderr)
	}
	contains(t, stdout, "colligo doctor: colligo ", "journal_mode wal", "and nothing is left to download", "✓ NOTHING WRONG  10 passed  exit 0\n")
	c.redacted()
	if after, err := os.ReadDir(c.dir); err != nil || len(after) != len(before) {
		t.Errorf("%d files are in the folder of the study, and %d were (%v)", len(after), len(before), err)
	}
	if step, _, _ := c.lastRun(); step != "fetch" {
		t.Errorf("the last run of the study is a %s", step)
	}
}

func TestDoctorSaysWhatIsWrongInAStudy(t *testing.T) {
	for what, c := range map[string]struct {
		plant func(*cli)
		args  []string
		code  int
		check string
		state doctor.State
		says  string
	}{
		"a clock behind the study": {
			func(c *cli) { c.edit(`UPDATE tool_runs SET ended_at = '2999-01-01T00:00:00.000Z'`) },
			nil, verifier.ExitIncomplete, "clock", doctor.Blocking, "behind the last event of the study: correct it",
		},
		"a folder that is copied to a cloud": {
			func(c *cli) { c.t.Setenv("COLLIGO_SYNC_DIRS", c.dir) },
			nil, verifier.ExitOK, "synced_folder", doctor.Advisory, "takes every partial download; move it out",
		},
		"a database of a newer colligo": {
			func(c *cli) {
				c.edit(`INSERT INTO schema_migrations (version, applied_at) VALUES (999, '2026-12-06T12:00:00.000Z')`)
			},
			nil, verifier.ExitFatal, "database", doctor.Fatal, "its schema is at version 999, newer than the",
		},
		"a file that is no database": {
			func(c *cli) {
				if err := os.WriteFile(filepath.Join(c.dir, "study.db"), bytes.Repeat([]byte("not a database\n"), 512), 0o600); err != nil {
					c.t.Fatal(err)
				}
			},
			nil, verifier.ExitFatal, "database", doctor.Fatal, "it does not open: File opened that is not a database file (SQLITE_NOTADB)",
		},
		"a disk or a memory that lies": {
			func(c *cli) {
				if err := os.WriteFile(filepath.Join(c.dir, fsaccess.CanaryFileName), []byte("another"), 0o600); err != nil {
					c.t.Fatal(err)
				}
			},
			nil, verifier.ExitFatal, "canary", doctor.Fatal, "and not the data",
		},
		"a fetch that did not end": {
			func(c *cli) {
				c.edit(`UPDATE files SET status = 'downloading' WHERE path LIKE '%_2.fastq.gz'`)
				c.edit(`UPDATE tool_runs SET ended_at = NULL, exit_code = NULL WHERE step = 'fetch'`)
			},
			nil, verifier.ExitOK, "earlier_run", doctor.Advisory, "the last fetch did not end, and leaves files 1 not done; colligo status says how to go on",
		},
		"a source that does not answer": {
			(*cli).nobodyAnswers,
			nil, verifier.ExitIncomplete, "source_ena", doctor.Blocking, "no good answer from ebi.ac.uk (status_503), www.ebi.ac.uk (status_503)",
		},
		"a database that nobody can look at": {
			func(c *cli) {
				if err := os.WriteFile(c.conf, []byte(strings.Replace(publicENA, "study.db", "study.db/study.db", 1)), 0o600); err != nil {
					c.t.Fatal(err)
				}
			},
			nil, verifier.ExitFatal, "database", doctor.Fatal, "it does not open: not a directory",
		},
		"a source that nobody asks": {
			(*cli).nobodyAnswers,
			[]string{"--offline"}, verifier.ExitOK, "source_ena", doctor.NotChecked, "not asked, as --offline says; at most 4 requests a second and 4 connections to ebi.ac.uk",
		},
		"a key for a source that takes none": {
			func(c *cli) {
				if err := os.WriteFile(c.conf, []byte(publicENA+"credential_env = \"COLLIGO_TEST_KEY\"\n"), 0o600); err != nil {
					c.t.Fatal(err)
				}
				c.t.Setenv("COLLIGO_TEST_KEY", canary)
			},
			nil, verifier.ExitIncomplete, "source_ena", doctor.Blocking, "its key cannot be used, the source takes none: remove credential_file or credential_env",
		},
	} {
		t.Run(what, func(t *testing.T) {
			t.Setenv("COLLIGO_SYNC_DIRS", "")
			cli := newCLI(t, publicENA)
			cli.fetched()
			c.plant(cli)
			checks := cli.examined(c.code, c.args...)
			if got := checks[c.check]; got.State != c.state || !strings.Contains(got.Detail, c.says) {
				t.Errorf("%+v, want %s with %q", got, c.state, c.says)
			}
			_, stdout, _ := cli.doctor(c.args...)
			contains(t, stdout, c.says)
		})
	}
}

type closed struct {
	io.Reader
	times *atomic.Int32
}

func (c closed) Close() error {
	c.times.Add(1)
	return nil
}

func TestDoctorReadsNothingOfAServerThatAnswers(t *testing.T) {
	c := newCLI(t, publicENA)
	for _, contentType := range []string{"text/plain", "text/html"} {
		var bodies, closes atomic.Int32
		c.everyHost(func(req *http.Request) (*http.Response, error) {
			bodies.Add(1)
			return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {contentType}}, Body: closed{strings.NewReader("a page"), &closes}, Request: req}, nil
		})
		if got := c.examined(verifier.ExitOK)["source_ena"]; got.State != doctor.OK || !strings.Contains(got.Detail, " hosts answer; ") {
			t.Errorf("%s: %+v", contentType, got)
		}
		if bodies.Load() == 0 || closes.Load() != bodies.Load() {
			t.Errorf("%s: %d answers and %d closed", contentType, bodies.Load(), closes.Load())
		}
	}
}

func TestDoctorThatIsInterruptedSaysNothingOfTheStudy(t *testing.T) {
	c := newCLI(t, publicENA)
	c.everyHost(interruptedOnce())
	if code, stdout, stderr := c.doctor(); code != verifier.ExitInterrupted || stdout != "" || stderr != "colligo doctor: context canceled\n" {
		t.Errorf("exit %d\n%s%s", code, stdout, stderr)
	}
}

func TestDoctorSaysWhatLeavesARestrictedStudyExposed(t *testing.T) {
	w := newRestricted(t)
	w.do(verifier.ExitOK, w.fetched, "--config", w.conf, "ena:PRJEB0001")
	if got := w.examined(verifier.ExitOK)["permissions"]; got.State != doctor.OK {
		t.Errorf("%+v", got)
	}
	if err := os.Chmod(filepath.Join(w.dir, "study.db"), 0o640); err != nil {
		t.Fatal(err)
	}
	checks := w.examined(verifier.ExitIncomplete)
	if got := checks["permissions"]; got.State != doctor.Blocking || !strings.Contains(got.Detail, "others may use the study database: run chmod go= on it") {
		t.Errorf("%+v", got)
	}
	if got := checks["database"]; got.State != doctor.Blocking {
		t.Errorf("%+v", got)
	}
	if got := w.examined(verifier.ExitOK, "--allow-insecure-permissions")["permissions"]; got.State != doctor.Advisory {
		t.Errorf("%+v", got)
	}
	if err := os.Chmod(filepath.Join(w.dir, "study.db"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("COLLIGO_SYNC_DIRS", w.dir)
	if got := w.examined(verifier.ExitIncomplete)["synced_folder"]; got.State != doctor.Blocking {
		t.Errorf("%+v", got)
	}
	if got := w.examined(verifier.ExitOK, "--allow-synced-path")["synced_folder"]; got.State != doctor.Advisory {
		t.Errorf("%+v", got)
	}
}

func TestTheCommandsThatExamineTakeNoArgument(t *testing.T) {
	c := newCLI(t, publicENA)
	for _, name := range []string{"doctor", "redact-report"} {
		for _, args := range [][]string{{"--config", c.conf, "ena:PRJEB0001"}, {"--nothing"}, {"--config", filepath.Join(c.dir, "absent.toml")}} {
			var stdout, stderr bytes.Buffer
			if code := Run(name, args, &stdout, &stderr); code != verifier.ExitUsage || stdout.Len() != 0 || !strings.HasPrefix(stderr.String(), "colligo "+name+": ") {
				t.Errorf("%s %q: exit %d\n%s%s", name, args, code, stdout.String(), stderr.String())
			}
		}
		var stdout, stderr bytes.Buffer
		if code := Run(name, []string{"-h"}, &stdout, &stderr); code != verifier.ExitOK || !strings.Contains(stderr.String(), "-journal-mode") {
			t.Errorf("%s -h: exit %d\n%s", name, code, stderr.String())
		}
	}
	if left, err := os.ReadDir(c.dir); err != nil || len(left) != 1 {
		t.Errorf("%d files are there (%v), and only the configuration was", len(left), err)
	}
}
