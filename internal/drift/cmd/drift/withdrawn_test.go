package main

import (
	"bytes"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/colligo-go/colligo/internal/enafake"
	"github.com/colligo-go/colligo/source/ena"
	"github.com/colligo-go/colligo/transport"
)

func list(w http.ResponseWriter, req *http.Request) {
	enafake.ServeAsNCBI(w, req, time.Date(2026, 12, 24, 10, 16, 56, 0, time.UTC), enafake.RunMembers(map[string]string{
		"DRR000235": "suppressed", "DRR016182": "suppressed", "ERR5693995": "suppressed", "SRR3544617": "suppressed",
	}, []string{"SRR1"}))
}

func archivesOfTheDay(t *testing.T) *enafake.Server {
	server := enafake.New(t)
	server.AddRun("PRJEB1", "ERR5693995", "SINGLE")
	server.AnswerAtDDBJ("DRR016182", http.StatusOK)
	server.ServeRunMembers(list)
	return server
}

func askForKnownRuns(t *testing.T, server *enafake.Server) (int, string, string) {
	t.Helper()
	client, err := transport.New(ena.New().Hosts(), transport.WithHTTPClient(server.HTTPClient()), transport.WithRate("ebi.ac.uk", 100000),
		transport.WithRate("ncbi.nlm.nih.gov", 100000), transport.WithDefaultRate(100000), transport.WithMaxAttempts(1))
	if err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	code := knownRuns.ask(client, &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestTheKnownRunsAreWhatTheArchivesSaidOfThem(t *testing.T) {
	code, out, errOut := askForKnownRuns(t, archivesOfTheDay(t))
	if code != exitClean || errOut != "" || strings.Count(out, "ok     ") != len(knownRuns.said) {
		t.Errorf("code %d\n%s%s", code, out, errOut)
	}
}

func TestAnArchiveThatAnswersInAnotherWayIsDrift(t *testing.T) {
	another := func(change func([]byte) []byte) func(*enafake.Server) {
		return func(s *enafake.Server) {
			s.ServeRunMembers(func(w http.ResponseWriter, req *http.Request) {
				enafake.ServeAsNCBI(w, req, time.Now(), change(enafake.RunMembers(map[string]string{"DRR000235": "suppressed", "SRR3544617": "suppressed"}, nil)))
			})
		}
	}
	for name, c := range map[string]struct {
		change  func(*enafake.Server)
		drifted int
		want    string
	}{
		"a run is public again": {another(func(b []byte) []byte { return bytes.Replace(b, []byte("SRR3544617\t-"), []byte("SRR3544618\t-"), 1) }), 1,
			"DRIFT  SRR3544617, out of the public at the NCBI\n         word of the archives: was suppressed, is now none\n"},
		"the page of the DDBJ is somewhere else": {func(s *enafake.Server) { s.AnswerAtDDBJ("DRR016182", http.StatusNotFound) }, 1,
			"DRIFT  DRR016182, out of the public at the NCBI, public at the DDBJ\n         word of the archives: was none, is now suppressed\n"},
		"the ENA does not list a public run": {func(s *enafake.Server) { s.Withdraw("ERR5693995", "suppressed") }, 1,
			"DRIFT  ERR5693995, out of the public at the NCBI, public at the ENA\n         word of the archives: was none, is now suppressed\n"},
		"the list lost a column": {another(func(b []byte) []byte { return bytes.Replace(b, []byte("Status"), []byte("State"), 1) }), 4,
			"DRIFT  SRR3544617, out of the public at the NCBI\n         adapter: result was ok, is now error:missing_column\nDRIFT  DRR000235"},
		"the list is in another order": {another(func(b []byte) []byte { return bytes.Replace(b, []byte("DRR000235"), []byte("SRR9999999"), 1) }), 4,
			"DRIFT  SRR3544617, out of the public at the NCBI\n         adapter: result was ok, is now error:not_tabular\nDRIFT  DRR000235"},
		"the list is gone": {func(s *enafake.Server) { s.ServeRunMembers(http.NotFound) }, 4,
			"adapter: result was ok, is now error:unavailable (http not found)\nDRIFT  DRR000235"},
		"the list is served whole": {func(s *enafake.Server) {
			s.ServeRunMembers(func(w http.ResponseWriter, req *http.Request) {
				req.Header.Del("Range")
				list(w, req)
			})
		}, 4, "adapter: result was ok, is now error:unavailable (range ignored)\nDRIFT  DRR000235"},
		"the list moved": {func(s *enafake.Server) {
			s.ServeRunMembers(func(w http.ResponseWriter, req *http.Request) {
				http.Redirect(w, req, "https://example.org/SRA_Run_Members.tab", http.StatusFound)
			})
		}, 4, "adapter: result was ok, is now error:unavailable (led to another host)\nDRIFT  DRR000235"},
	} {
		t.Run(name, func(t *testing.T) {
			server := archivesOfTheDay(t)
			c.change(server)
			code, out, errOut := askForKnownRuns(t, server)
			total := fmt.Sprintf("\n%d of 5 known runs are no longer what the archives said of them.\n", c.drifted)
			if code != exitDrift || errOut != "" || !strings.Contains(out, c.want) || !strings.HasSuffix(out, total) {
				t.Errorf("code %d, want %q and %q\n%s%s", code, c.want, total, out, errOut)
			}
		})
	}
}

func TestAnArchiveOutOfReachIsNotDrift(t *testing.T) {
	server := archivesOfTheDay(t)
	server.AnswerAtDDBJ("DRR016182", http.StatusServiceUnavailable)
	code, out, errOut := askForKnownRuns(t, server)
	if code != exitFailure || strings.Contains(out, "DRIFT") || !strings.Contains(errOut, "drift: DRR016182: an archive did not answer properly, this is not drift: ") {
		t.Errorf("code %d\n%s%s", code, out, errOut)
	}
}

func TestAnArchiveOutOfReachDoesNotHideTheDriftOfAnother(t *testing.T) {
	for _, c := range []struct {
		codes []int
		want  int
	}{
		{[]int{exitClean, exitClean, exitClean}, exitClean},
		{[]int{exitClean, exitClean, exitFailure}, exitFailure},
		{[]int{exitDrift, exitClean, exitFailure}, exitDrift},
	} {
		if got := verdict(c.codes...); got != c.want {
			t.Errorf("%v gave %d, want %d", c.codes, got, c.want)
		}
	}
}
