package heavy

import (
	"bytes"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/colligo-go/colligo/internal/enafake"
	"github.com/colligo-go/colligo/internal/verifier"
	"github.com/colligo-go/colligo/source/ena"
	"github.com/colligo-go/colligo/transport"
)

const (
	nothingChanged  = "✓ NOTHING CHANGED  every source asked still declares what the study holds"
	partIsGone      = "✗ CHANGED  a source withdrew, or no longer lists, part of what the study holds; to go on without it, name it in left_out, as colligo fetch -h shows"
	declaresAnother = "✗ CHANGED  a source declares other files, or another content, than it did; colligo fetch downloads what is new"
	notHeld         = "✗ INCOMPLETE  a source declares what the study does not hold: see above"
	nothingAsked    = "✗ NOTHING ASKED  no experiment of the study came from colligo fetch"
	setChanged      = "  ✗ PRJEB0001: the source set changed since the last fetch or recheck: "
)

func (c *cli) recheck(args ...string) (int, string, string) {
	c.t.Helper()
	var stdout, stderr bytes.Buffer
	code := Recheck(append([]string{"--upstream", "--config", c.conf}, args...), &stdout, &stderr, c.net)
	return code, c.relative(stdout.String()), stderr.String()
}

type answers func(*http.Request) (*http.Response, error)

func (a answers) RoundTrip(req *http.Request) (*http.Response, error) { return a(req) }

func (c *cli) whenAskedFor(accession string, answer answers) {
	c.t.Helper()
	next := c.ena.HTTPClient().Transport
	net, err := transport.New(ena.New().Hosts(),
		transport.WithHTTPClient(&http.Client{Transport: answers(func(req *http.Request) (*http.Response, error) {
			if req.URL.Query().Get("accession") == accession {
				return answer(req)
			}
			return next.RoundTrip(req)
		})}),
		transport.WithDefaultRate(1000),
		transport.WithRate("ebi.ac.uk", 1000),
		transport.WithMaxAttempts(1))
	if err != nil {
		c.t.Fatal(err)
	}
	c.net = net
}

func outOfReach(req *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: http.StatusServiceUnavailable, Header: http.Header{}, Body: http.NoBody, Request: req}, nil
}

func interruptedOnce() answers {
	interrupt := sync.OnceValue(func() error {
		self, err := os.FindProcess(os.Getpid())
		if err != nil {
			return err
		}
		return self.Signal(os.Interrupt)
	})
	return func(req *http.Request) (*http.Response, error) {
		if err := interrupt(); err != nil {
			return nil, err
		}
		<-req.Context().Done()
		return nil, req.Context().Err()
	}
}

func (c *cli) twoExperiments() {
	c.t.Helper()
	c.single("SRR0000003", "SRR0000003")
	if code, stdout, stderr := c.fetch("--config", c.conf, "ena:PRJEB0001", "ena:SRR0000003"); code != verifier.ExitOK {
		c.t.Fatalf("fetch exit %d\n%s%s", code, stdout, stderr)
	}
}

func TestARecheckSaysWhatTheSourceChangedAndStatusSaysItAfter(t *testing.T) {
	for name, tc := range map[string]struct {
		change  func(*cli)
		says    string
		verdict string
		status  []string
	}{
		"nothing": {func(*cli) {}, "3 of 3 files as the source declares them now\n", nothingChanged,
			[]string{"open discrepancies: 0 fatal, 0 blocking, 0 advisory\n", "✓ COMPLETE AND VERIFIED"}},
		"a run withdrawn": {func(c *cli) { c.ena.Withdraw("SRR0000002", "suppressed") },
			"2 of 2 files as the source declares them now\n  ✗ SRR0000002  the source no longer lists it: the archive withdrew it (suppressed); colligo status lists it\n" + setChanged + "no longer declared ena/PRJEB0001/SRR0000002.fastq.gz\n", partIsGone,
			[]string{"; 1 run the source no longer lists: SRR0000002\n", "  blocking  source_status  ena/PRJEB0001/SRR0000002.fastq.gz: suppressed\n", "INCOMPLETE  the source no longer lists part of the study "}},
		"a run suppressed and listed": {func(c *cli) { c.ena.Declare("SRR0000002", "status", "suppressed") },
			"3 of 3 files as the source declares them now\n  ✗ SRR0000002  source_status: The source marks run SRR0000002 as suppressed, not public.\n", partIsGone,
			[]string{"  ✗ ena/PRJEB0001/SRR0000002.fastq.gz  invalid: the last recheck found source_status (blocking)\n", "INCOMPLETE  the source has withdrawn part of the study  exit 0 (3 with --require-complete)\n"}},
		"a file less": {func(c *cli) {
			c.ena.Publish("SRR0000001", enafake.File{Base: "SRR0000001_1.fastq.gz", Data: enafake.Gzip(c.t, enafake.FASTQ("SRR0000001", 20, 50, 'A'))})
		}, "2 of 2 files as the source declares them now\n  ✗ ena/PRJEB0001/SRR0000001_2.fastq.gz  the source lists its run and no longer declares this file; colligo status lists it\n" + setChanged + "no longer declared ena/PRJEB0001/SRR0000001_2.fastq.gz\n", partIsGone,
			[]string{"INCOMPLETE  the study holds a file that the source does not declare "}},
		"a run more": {func(c *cli) { c.single("PRJEB0001", "SRR0000003") },
			"3 of 4 files as the source declares them now\n" + setChanged + "added SRR0000003/SRR0000003.fastq.gz\n  ✗ ena/PRJEB0001/SRR0000003.fastq.gz  not downloaded (pending): colligo fetch downloads it\n", declaresAnother,
			[]string{"ena:PRJEB0001  incomplete: 4 files (4 declared by the source) → 3 downloaded → 3 verified\n", "INCOMPLETE  not every declared file is downloaded "}},
		"a run without files": {func(c *cli) { c.ena.AddRun("PRJEB0001", "ERR0000009", "SINGLE") },
			"3 of 3 files as the source declares them now\n  ✗ ERR0000009  the source lists no FASTQ file to download; colligo status lists it\n", notHeld,
			[]string{"; 1 sample without any file the source lists to download: ERR0000009\n"}},
	} {
		t.Run(name, func(t *testing.T) {
			c := newCLI(t, publicENA)
			c.single("PRJEB0001", "SRR0000002")
			c.fetched()
			downloads := len(c.ena.Requests())
			tc.change(c)
			want := verifier.ExitIncomplete
			if tc.verdict == nothingChanged {
				want = verifier.ExitOK
			}
			code, stdout, stderr := c.recheck()
			if code != want || stderr != "" || stdout != "colligo recheck ena:PRJEB0001 (PRJEB0001): "+tc.says+tc.verdict+fmt.Sprintf("  exit %d\n", want) {
				t.Errorf("exit %d\n%s%s", code, stdout, stderr)
			}
			if step, shape, exit := c.lastRun(); step != "recheck" || shape != "recheck --config <value> --upstream" || exit != want {
				t.Errorf("recorded %s, %q, exit %d", step, shape, exit)
			}
			if asked := c.ena.Requests()[downloads:]; len(asked) != 0 {
				t.Errorf("it downloaded %v", asked)
			}
			_, state, _ := c.status("--config", c.conf)
			contains(t, state, tc.status...)
		})
	}
}

func TestAFileTheSourceSwappedIsSaidByRecheckAndByStatusUntilAFetch(t *testing.T) {
	c := newCLI(t, publicENA)
	c.single("PRJEB0001", "SRR0000002")
	c.fetched()
	const swapped = "ena/PRJEB0001/SRR0000002.fastq.gz"
	c.ena.Swap("SRR0000002", "SRR0000002.fastq.gz", enafake.Gzip(t, enafake.FASTQ("SRR0000002", 30, 70, 'T')))
	for range 2 {
		code, stdout, _ := c.recheck()
		if code != verifier.ExitIncomplete || !strings.HasSuffix(stdout, "The one downloaded stays as it is, and colligo fetch downloads the new one beside it\n"+declaresAnother+"  exit 3\n") {
			t.Fatalf("exit %d\n%s", code, stdout)
		}
		contains(t, stdout, "(PRJEB0001): 2 of 3 files as the source declares them now\n  ✗ "+swapped+"  the source now declares size ")
	}
	code, stdout, _ := c.status("--config", c.conf)
	if code != verifier.ExitOK {
		t.Errorf("status: exit %d", code)
	}
	contains(t, stdout,
		"ena:PRJEB0001  incomplete: 3 files (3 declared by the source) → 3 downloaded → 3 verified; 1 file the source has swapped: "+swapped+"\n",
		"custody: 3 verified, 0 adopted, 0 stale, 0 unverified, 0 invalid\n",
		"open discrepancies: 0 fatal, 2 blocking, 0 advisory\n",
		"  blocking  swapped_md5  "+swapped+": ",
		"INCOMPLETE  the source has swapped a file of the study, and colligo fetch downloads the new one beside it ")
	_, stdout, _ = c.status("--config", c.conf, "--json")
	if files, complete := fieldOf(t, stdout, "experiments", "files_swapped"), fieldOf(t, stdout, "complete"); files != `["`+swapped+`"]` || complete != "false" {
		t.Errorf("files swapped %s, complete %s", files, complete)
	}
	c.fetch("--config", c.conf, "ena:PRJEB0001")
	if code, stdout, _ := c.recheck(); code != verifier.ExitOK || !strings.HasSuffix(stdout, nothingChanged+"  exit 0\n") {
		t.Errorf("after the fetch: exit %d\n%s", code, stdout)
	}
	_, stdout, _ = c.status("--config", c.conf, "--json")
	if files := fieldOf(t, stdout, "experiments", "files_swapped"); files != "[]" {
		t.Errorf("after the fetch: files swapped %s", files)
	}
}

func TestAQuietRecheckPrintsOnlyTheExperimentsThatChanged(t *testing.T) {
	c := newCLI(t, publicENA)
	c.twoExperiments()
	if code, stdout, _ := c.recheck("--quiet"); code != verifier.ExitOK || stdout != nothingChanged+"  exit 0\n" {
		t.Errorf("exit %d\n%s", code, stdout)
	}
	if code, stdout, _ := c.recheck("--permissive"); code != verifier.ExitOK || !strings.HasSuffix(stdout, nothingChanged+"  exit 0\n") {
		t.Errorf("--permissive with nothing to permit: exit %d\n%s", code, stdout)
	}
	c.ena.Withdraw("SRR0000003", "suppressed")
	c.recheck()
	for args, exit := range map[string]string{"--permissive=false": "  exit 3\n", "--permissive": "  exit 0 (--permissive)\n"} {
		code, stdout, _ := c.recheck("--quiet", args)
		if stdout != "colligo recheck ena:SRR0000003 (SRR0000003): 0 of 0 files as the source declares them now\n"+
			"  ✗ SRR0000003  the source no longer lists it: the archive withdrew it (suppressed); colligo status lists it\n"+partIsGone+exit || !strings.HasPrefix(exit, fmt.Sprintf("  exit %d", code)) {
			t.Errorf("%s: exit %d\n%s", args, code, stdout)
		}
	}
	code, stdout, _ := c.recheck("--json")
	if first, left, notAsked := fieldOf(t, stdout, "experiments", "complete"), fieldOf(t, stdout, "experiments", "left_out"), fieldOf(t, stdout, "not_asked"); code != verifier.ExitIncomplete || first != "true" || left != "[]" || notAsked != "[]" || fieldOf(t, stdout, "exit_code") != "3" || fieldOf(t, stdout, "schema_version") != "1" {
		t.Errorf("exit %d\n%s", code, stdout)
	}
	contains(t, stdout, `"runs_not_listed": [`, `"source_status": "suppressed"`)
}

func TestARecheckAsksOnlyWhatAFetchRecorded(t *testing.T) {
	c := newCLI(t, publicEGA)
	c.fetched()
	for experiment, source := range map[string]string{"EGAD1": "ega", "PRJEB0002": "ena"} {
		path := c.put("raw/"+experiment+".fastq.gz", enafake.Gzip(t, enafake.FASTQ(experiment, 20, 50, 'A')))
		if code, stdout, stderr := c.adopt("--source", source, "--experiment", experiment, "--sample", "S1", path); code != verifier.ExitOK {
			t.Fatalf("adopt exit %d\n%s%s", code, stdout, stderr)
		}
	}
	const asked = "colligo recheck ena:PRJEB0001 (PRJEB0001): 2 of 2 files as the source declares them now\n"
	const why = "  not asked: only colligo adopt recorded it, and nothing says what its source declared before\n"
	if code, stdout, _ := c.recheck(); code != verifier.ExitOK || stdout != asked+"  · ega:EGAD1"+why+"  · ena:PRJEB0002"+why+nothingChanged+"  exit 0\n" {
		t.Errorf("exit %d\n%s", code, stdout)
	}
	if _, stdout, _ := c.recheck("--quiet"); stdout != nothingChanged+"  exit 0\n" {
		t.Errorf("--quiet\n%s", stdout)
	}
	if _, stdout, _ := c.recheck("--json"); fieldOf(t, stdout, "not_asked") != `["ega:EGAD1","ena:PRJEB0002"]` {
		t.Errorf("not asked: %s", stdout)
	}
	if _, stdout, _ := c.status("--config", c.conf, "--json"); fieldOf(t, stdout, "experiments", "last_asked_at") != "null" {
		t.Errorf("status of an experiment that was only adopted\n%s", stdout)
	}
	if code, stdout, _ := c.recheck("ena:prjeb0001"); code != verifier.ExitOK || stdout != asked+nothingChanged+"  exit 0\n" {
		t.Errorf("named: exit %d\n%s", code, stdout)
	}
	for _, accession := range []string{"ena:PRJEB0002", "ena:PRJEB0009"} {
		code, stdout, stderr := c.recheck("ena:PRJEB0001", accession)
		if code != verifier.ExitUsage || stdout != "" || stderr != "colligo recheck: "+accession+" is no experiment that colligo fetch recorded in this study; colligo status lists the ones it has\nnothing was asked\n" {
			t.Errorf("%s: exit %d\n%s%s", accession, code, stdout, stderr)
		}
		if step, shape, exit := c.lastRun(); step != "recheck" || shape != "recheck --config <value> --upstream <accession> <accession>" || exit != verifier.ExitUsage {
			t.Errorf("%s: recorded %s, %q, exit %d", accession, step, shape, exit)
		}
	}
	if code, _, stderr := c.recheck("ega:EGAD1"); code != verifier.ExitUsage || !strings.HasSuffix(stderr, "\nnothing was asked\n") {
		t.Errorf("a source without an adapter: exit %d\n%s", code, stderr)
	}
}

func TestAStudyThatWasOnlyAdoptedHasNothingToAsk(t *testing.T) {
	c := newCLI(t, publicEGA)
	path := c.put("raw/a.fastq.gz", enafake.Gzip(t, enafake.FASTQ("A", 20, 50, 'A')))
	if code, stdout, stderr := c.adopt("--source", "ega", "--experiment", "EGAD1", "--sample", "S1", path); code != verifier.ExitOK {
		t.Fatalf("adopt exit %d\n%s%s", code, stdout, stderr)
	}
	if code, stdout, _ := c.recheck(); code != verifier.ExitIncomplete || !strings.HasPrefix(stdout, "  · ega:EGAD1  not asked: ") || !strings.HasSuffix(stdout, "\n"+nothingAsked+"  exit 3\n") {
		t.Errorf("exit %d\n%s", code, stdout)
	}
	if code, stdout, _ := c.recheck("--quiet", "--permissive"); code != verifier.ExitOK || stdout != nothingAsked+"  exit 0 (--permissive)\n" {
		t.Errorf("--permissive: exit %d\n%s", code, stdout)
	}
	if _, stdout, _ := c.recheck("--json"); fieldOf(t, stdout, "experiments") != "[]" || fieldOf(t, stdout, "not_asked") != `["ega:EGAD1"]` {
		t.Errorf("%s", stdout)
	}
}

func TestARecheckNeedsAStudyAndToBeToldWhatToAsk(t *testing.T) {
	c := newCLI(t, publicENA)
	noResume := c.put("no-resume.toml", []byte(publicENA+"\n[download]\nresume = false\n"))
	for want, args := range map[string][]string{
		"colligo recheck: give --upstream, which asks the sources again what they declare; colligo verify is what reads the files again\n": {"--config", c.conf},
		"colligo recheck: no study database at ":                          {"--upstream", "--config", c.conf},
		"colligo recheck: flag provided but not defined: -no-such-flag\n": {"--upstream", "--no-such-flag"},
		"resume = false is not supported":                                 {"--upstream", "--config", noResume},
		"missing.toml":                                                    {"--upstream", "--config", filepath.Join(c.dir, "missing.toml")},
	} {
		var stdout, stderr bytes.Buffer
		if code := Recheck(args, &stdout, &stderr, c.net); code != verifier.ExitUsage || stdout.Len() != 0 || !strings.Contains(stderr.String(), want) {
			t.Errorf("%v: exit %d\n%s%s", args, code, stdout.String(), stderr.String())
		}
	}
	if _, err := os.Stat(filepath.Join(c.dir, "study.db")); !os.IsNotExist(err) {
		t.Errorf("a recheck without a study made one (%v)", err)
	}
	if code, stdout, stderr := c.recheck("-h"); code != verifier.ExitOK || stdout != "" || !strings.HasPrefix(stderr, "usage: colligo recheck --upstream [flags] [<source>:<accession>...]\n") {
		t.Errorf("help: exit %d\n%s", code, stderr)
	}
}

func TestASourceThatIsNoLongerClassifiedIsNotAsked(t *testing.T) {
	c := newCLI(t, publicENA)
	c.fetched()
	if err := os.WriteFile(c.conf, []byte("[study]\nname = \"demo\"\ndb = \"study.db\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, stdout, stderr := c.recheck(); code != verifier.ExitUsage || stdout != "" || !strings.HasPrefix(stderr, "colligo recheck: source ena has no classification: ") || !strings.HasSuffix(stderr, "\nnothing was asked\n") {
		t.Errorf("exit %d\n%s%s", code, stdout, stderr)
	}
}

func TestARecheckWithAKeyThatTheSourceDoesNotTakeAsksNothing(t *testing.T) {
	c := newCLI(t, publicENA)
	c.fetched()
	c.put("colligo.toml", []byte(publicENA+"credential_env = \"PATH\"\n"))
	if code, stdout, stderr := c.recheck(); code != verifier.ExitUsage || stdout != "" || stderr != "colligo recheck: [sources.ena] the source takes no key: remove credential_file or credential_env\nnothing was asked\n" {
		t.Errorf("exit %d\n%s%s", code, stdout, stderr)
	}
}

func TestASourceThatCannotBeReadDoesNotStopTheOthers(t *testing.T) {
	c := newCLI(t, publicENA)
	c.twoExperiments()
	c.whenAskedFor("PRJEB0001", outOfReach)
	for args, exit := range map[string]string{"--permissive=false": "exit 2\n", "--permissive": "exit 2 (--permissive)\n"} {
		code, stdout, _ := c.recheck(args)
		if code != verifier.ExitFatal || !strings.HasPrefix(stdout, "colligo recheck ena:PRJEB0001: ena PRJEB0001: source ena: ") {
			t.Errorf("%s: exit %d\n%s", args, code, stdout)
		}
		contains(t, stdout, "\ncolligo recheck ena:SRR0000003 (SRR0000003): 1 of 1 files as the source declares them now\n✗ FAILED  an experiment above could not be compared with its source: see why there  "+exit)
	}
	_, stdout, _ := c.status("--config", c.conf)
	contains(t, stdout, "✓ COMPLETE AND VERIFIED")
}

func TestAnInterruptedRecheckKeepsWhatTheSourcesAlreadySaid(t *testing.T) {
	c := newCLI(t, publicENA)
	c.twoExperiments()
	c.whenAskedFor("PRJEB0001", interruptedOnce())
	if code, stdout, _ := c.recheck(); code != verifier.ExitInterrupted || strings.Contains(stdout, "SRR0000003") {
		t.Errorf("exit %d, and it went on to the next experiment\n%s", code, stdout)
	}
	c.ena.Withdraw("SRR0000001", "suppressed")
	c.whenAskedFor("SRR0000003", interruptedOnce())
	code, stdout, _ := c.recheck()
	if code != verifier.ExitInterrupted || !strings.HasSuffix(stdout, "\n! INTERRUPTED  a source was not asked, or did not finish its answer; run colligo recheck --upstream again  exit 4\n") {
		t.Errorf("exit %d\n%s", code, stdout)
	}
	if step, _, exit := c.lastRun(); step != "recheck" || exit != verifier.ExitInterrupted {
		t.Errorf("recorded %s, exit %d", step, exit)
	}
	_, stdout, _ = c.status("--config", c.conf)
	contains(t, stdout, "; 1 run the source no longer lists: SRR0000001\n", "ena:SRR0000003  complete: 1 file ")
}

func TestStatusSaysThatASourceWasAskedTooLongAgoUntilItAnswersAgain(t *testing.T) {
	c := newCLI(t, publicENA)
	c.fetched()
	asked := time.Now().Add(-45 * 24 * time.Hour).UTC().Format("2006-01-02T15:04:05.000Z")
	c.edit(`UPDATE experiments SET fetched_at = ?`, asked)
	inReach := c.net
	c.whenAskedFor("PRJEB0001", outOfReach)
	c.recheck()
	code, stdout, _ := c.status("--config", c.conf)
	if code != verifier.ExitOK {
		t.Errorf("exit %d", code)
	}
	contains(t, stdout, "  SRR0000001  2 → 2 → 2\n  ! the last answer of its source was 45d ago, beyond the window of 30d; colligo recheck --upstream asks it again\ncustody: ", "✓ COMPLETE AND VERIFIED")
	_, stdout, _ = c.status("--config", c.conf, "--json")
	if at, due := fieldOf(t, stdout, "experiments", "last_asked_at"), fieldOf(t, stdout, "experiments", "recheck_due"); at != `"`+asked+`"` || due != `"thelastanswerofitssourcewas45dago,beyondthewindowof30d"` {
		t.Errorf("last asked at %s, due %s", at, due)
	}
	longer := c.put("longer.toml", []byte(publicENA+"\n[upstream]\nrecheck_window = \"60d\"\n"))
	if _, stdout, _ := c.status("--config", longer); strings.Contains(stdout, "the last answer") {
		t.Errorf("within a window of 60 days\n%s", stdout)
	}
	c.net = inReach
	c.recheck()
	_, stdout, _ = c.status("--config", c.conf, "--json")
	if at, due := fieldOf(t, stdout, "experiments", "last_asked_at"), fieldOf(t, stdout, "experiments", "recheck_due"); at == `"`+asked+`"` || due != "" {
		t.Errorf("after the recheck: last asked at %s, due %s", at, due)
	}
}

func TestARecheckGoesWithoutWhatTheConfigurationLeavesOut(t *testing.T) {
	c := newCLI(t, publicENA)
	c.single("PRJEB0001", "SRR0000002")
	c.fetched()
	c.ena.Withdraw("SRR0000002", "suppressed")
	c.goesWithout("PRJEB0001", "SRR0000002: suppressed by the archive")
	const first = "colligo recheck ena:PRJEB0001 (PRJEB0001): 2 of 2 files as the source declares them now, without SRR0000002\n  – SRR0000002  left out by the configuration: suppressed by the archive\n"
	if code, stdout, _ := c.recheck(); code != verifier.ExitOK || stdout != first+nothingChanged+"; the configuration leaves out 1 run  exit 0\n" {
		t.Errorf("exit %d\n%s", code, stdout)
	}
	if code, stdout, _ := c.recheck("--quiet"); code != verifier.ExitOK || stdout != nothingChanged+"; the configuration leaves out 1 run  exit 0\n" {
		t.Errorf("--quiet: exit %d\n%s", code, stdout)
	}
	c.goesWithout("PRJEB0001", "SRR0000001_2.fastq.gz: why")
	if code, stdout, _ := c.recheck(); code != verifier.ExitUsage || stdout != "colligo recheck ena:PRJEB0001: left_out names SRR0000001_2.fastq.gz, and the source declares it: take it off left_out, or leave out its whole run, SRR0000001\n✗ FAILED  an experiment above could not be compared with its source: see why there  exit 1\n" {
		t.Errorf("a file that the source declares: exit %d\n%s", code, stdout)
	}
}

func TestARecheckOfAReleaseTakesEverySpellingOfIt(t *testing.T) {
	c := gencodeCLI(t)
	c.fetch("--config", c.conf, "gencode:44")
	for _, accessions := range [][]string{nil, {"gencode:44"}, {"gencode:v44"}, {"gencode:GENCODE 44"}} {
		if code, stdout, stderr := c.recheck(accessions...); code != verifier.ExitOK || stdout != "colligo recheck gencode:44 (GENCODE 44): 2 of 2 files as the source declares them now\n"+nothingChanged+"  exit 0\n" {
			t.Errorf("%v: exit %d\n%s%s", accessions, code, stdout, stderr)
		}
	}
}

func TestARecheckNamesAFileThatTheStudyNoLongerHolds(t *testing.T) {
	c := newCLI(t, publicENA)
	c.fetched()
	c.flipKeepingStat("ena/PRJEB0001/SRR0000001_1.fastq.gz", 40)
	c.verify("--config", c.conf, "--deep")
	if code, stdout, _ := c.recheck(); code != verifier.ExitIncomplete || stdout != "colligo recheck ena:PRJEB0001 (PRJEB0001): 1 of 2 files as the source declares them now\n  ✗ ena/PRJEB0001/SRR0000001_1.fastq.gz  stale: colligo status says why\n"+notHeld+"  exit 3\n" {
		t.Errorf("exit %d\n%s", code, stdout)
	}
}
