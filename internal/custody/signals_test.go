package custody

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/internal/lockfile"
	"github.com/colligo-go/colligo/internal/manifest"
	"github.com/colligo-go/colligo/internal/store"
	"github.com/colligo-go/colligo/internal/verifier"
	"github.com/colligo-go/colligo/secret"
)

func (s *study) signal(rel, kind, source, detail string) {
	s.t.Helper()
	s.exec(store.InputSignalsDDL)
	s.exec(`INSERT INTO input_signals (run_id, input_root, signal, source, detail, created_at)
		SELECT (SELECT max(id) FROM tool_runs), blake3_root, ?, ?, ?, '2026-12-25T10:00:00.000Z' FROM files WHERE path = ?`, kind, source, detail, rel)
}

func TestASuspectFileKeepsItsCustodyAndItsStudyComplete(t *testing.T) {
	s := fetched(t)
	s.signal(mateOne, store.SignalSuspect, "outlier:mapped", `{"z":7}`)
	r := s.status(StatusOptions{})
	want := []store.Signal{{Kind: store.SignalSuspect, Source: "outlier:mapped", Detail: `{"z":7}`, At: "2026-12-25T10:00:00.000Z"}}
	if f := custodyByPath(r)[mateOne]; f.Custody != CustodyVerified || !f.Current || !reflect.DeepEqual(f.Signals, want) {
		t.Fatalf("%+v", f)
	}
	if f := custodyByPath(r)[mateTwo]; len(f.Signals) != 0 {
		t.Fatalf("the signal of one content is on another: %+v", f)
	}
	if !r.Complete() || r.ExitCode(true) != verifier.ExitOK {
		t.Fatalf("exit %d: %s", r.ExitCode(true), r.Incomplete())
	}
}

func TestAFileOfAnotherIndividualIsInvalidUntilWhoSaidItTakesItBack(t *testing.T) {
	s := fetched(t)
	s.signal(big, store.SignalIdentityConfirmed, "ngscheckmate", `{}`)
	r := s.status(StatusOptions{})
	if f := custodyByPath(r)[big]; f.Custody != CustodyVerified || len(f.Signals) != 1 || !r.Complete() {
		t.Fatalf("an identity that was confirmed: %+v", f)
	}
	s.signal(big, store.SignalIdentityMismatch, "somalier", `{"relatedness":0.02}`)
	s.signal(big, store.SignalIdentityConfirmed, "ngscheckmate", `{}`)
	r = s.status(StatusOptions{})
	f := custodyByPath(r)[big]
	if f.Custody != CustodyInvalid || f.Current || !strings.Contains(f.Reason, "somalier") || !strings.Contains(f.Reason, `{"relatedness":0.02}`) {
		t.Fatalf("one tool answered for another: %+v", f)
	}
	if r.Incomplete() != "a file failed a check" || r.ExitCode(true) != verifier.ExitIncomplete || r.ExitCode(false) != verifier.ExitOK {
		t.Fatalf("exit %d and %d: %s", r.ExitCode(true), r.ExitCode(false), r.Incomplete())
	}
	var status string
	if err := s.query(`SELECT status FROM files WHERE path = ?`, big).Scan(&status); err != nil || status != "done" {
		t.Fatalf("a signal wrote the status of the file: %q (%v)", status, err)
	}

	s.signal(big, store.SignalIdentityConfirmed, "somalier", `{"relatedness":0.99}`)
	r = s.status(StatusOptions{})
	if f := custodyByPath(r)[big]; f.Custody != CustodyVerified || !f.Current || !r.Complete() || r.ExitCode(true) != verifier.ExitOK {
		t.Fatalf("a mismatch that was taken back: %+v, %s", f, r.Incomplete())
	}
}

func TestNoLockPinsAFileOfAnotherIndividual(t *testing.T) {
	s := fetched(t)
	s.signal(big, store.SignalIdentityMismatch, "somalier", `{}`)
	var held []Holding
	for _, h := range s.holdings() {
		held = append(held, h)
	}
	place := lockfile.Place{Lock: secret.NewName(filepath.Join(t.TempDir(), "colligo.lock")), Root: secret.NewName(s.root)}
	p, err := Pin(held, place, false)
	if err != nil || p.Changes != nil || len(p.Left) != 1 || p.Left[0].Path.String() != big || p.ExitCode(false) != verifier.ExitIncomplete {
		t.Fatalf("exit %d, %v: %+v", p.ExitCode(false), err, p)
	}
}

func TestASignalIsAboutTheContentThatWasRead(t *testing.T) {
	s := fetched(t)
	s.signal(big, store.SignalIdentityMismatch, "somalier", `{}`)
	s.touch(big)
	if f := custodyByPath(s.status(StatusOptions{}))[big]; f.Custody != CustodyStale || !strings.Contains(f.Reason, "its stat changed") || len(f.Signals) != 1 {
		t.Fatalf("a file that may hold another content by now: %+v", f)
	}
}

func TestAManifestCarriesTheSignalsOnAFileWithoutTheirDetail(t *testing.T) {
	s := fetched(t)
	s.signal(mateOne, store.SignalSuspect, "outlier:mapped", `{"record_key":[["sample","mine"]]}`)
	s.signal(mateOne, store.SignalIdentityConfirmed, "somalier", `{}`)
	m, err := s.export(filepath.Join(t.TempDir(), "m.json"), s.root)
	if err != nil {
		t.Fatal(err)
	}
	want := []manifest.Signal{{Signal: store.SignalSuspect, Source: "outlier:mapped"}, {Signal: store.SignalIdentityConfirmed, Source: "somalier"}}
	for _, f := range m.Files {
		if f.Name.String() == mateOne && !reflect.DeepEqual(f.Signals, want) || f.Name.String() != mateOne && f.Signals != nil {
			t.Errorf("%s: %+v", f.Name, f.Signals)
		}
	}
}
