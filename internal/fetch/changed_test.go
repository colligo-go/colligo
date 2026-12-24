package fetch

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/internal/verifier"
	"github.com/colligo-go/colligo/secret"
)

const mateOne = "ena/PRJEB0001/SRR0000001_1.fastq.gz"

func (s *study) complete() {
	s.t.Helper()
	if res, err := s.run(s.enaRequest("PRJEB0001")); err != nil || !res.Complete {
		s.t.Fatalf("complete %v (%v)", res.Complete, err)
	}
}

func (s *study) damage(rel string) {
	s.t.Helper()
	path := filepath.Join(s.root, filepath.FromSlash(rel))
	data, err := os.ReadFile(path)
	if err != nil {
		s.t.Fatal(err)
	}
	data[40] ^= 0xff
	if err := os.WriteFile(path, data, 0o644); err != nil {
		s.t.Fatal(err)
	}
}

func (s *study) interruptAfterTheFirstFile() {
	s.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, run := s.open()
	_, err := Fetch(ctx, run, s.net, s.enaRequest("PRJEB0001"), Options{Root: secret.NewName(s.root), Jobs: 1, Logger: interruptsAt{"file finished", cancel}})
	if !errors.Is(err, context.Canceled) {
		s.t.Fatalf("the interrupted fetch: %v", err)
	}
}

func (s *study) staleness(rel string) string {
	s.t.Helper()
	var out string
	if err := s.query(`SELECT f.status || ', groups diverged ' || (SELECT count(*) FROM file_groups WHERE file_id = f.id AND state = 'diverged')
		|| ', events ' || (SELECT count(*) FROM file_events WHERE file_id = f.id AND to_status = 'stale')
		|| ', open ' || (SELECT count(*) FROM discrepancies WHERE file_id = f.id AND resolved = 0 AND field = 'groups_diverged' AND severity = 'fatal')
		FROM files f WHERE f.path = ?`, rel).Scan(&out); err != nil {
		s.t.Fatal(err)
	}
	return out
}

func TestADoneFileThatChangedOnDiskIsStaleUntilItIsDownloadedAgain(t *testing.T) {
	s := newStudy(t)
	s.pairedAndSingle()
	s.complete()
	s.damage(mateOne)
	for _, which := range []string{"that reads it", "after that"} {
		res, err := s.run(s.enaRequest("PRJEB0001"))
		if err != nil || res.ExitCode(true) != verifier.ExitFatal {
			t.Fatalf("exit %d (%v)", res.ExitCode(true), err)
		}
		if got, want := s.staleness(mateOne), "stale, groups diverged 1, events 1, open 1"; got != want {
			t.Errorf("the fetch %s: %s, want %s", which, got, want)
		}
	}
	if err := os.Remove(filepath.Join(s.root, filepath.FromSlash(mateOne))); err != nil {
		t.Fatal(err)
	}
	s.complete()
	if got, want := s.staleness(mateOne), "done, groups diverged 0, events 1, open 0"; got != want {
		t.Errorf("downloaded again: %s, want %s", got, want)
	}
}

func TestAnInterruptedFetchKeepsTheChangeItSaw(t *testing.T) {
	s := newStudy(t)
	s.pairedAndSingle()
	s.complete()
	s.damage(mateOne)
	s.interruptAfterTheFirstFile()
	if got, want := s.staleness(mateOne), "stale, groups diverged 1, events 1, open 1"; got != want {
		t.Errorf("%s, want %s", got, want)
	}
}

func TestAChangeIsForgottenAsSoonAsTheFileIsDownloadedAgain(t *testing.T) {
	s := newStudy(t)
	s.pairedAndSingle()
	s.complete()
	s.damage(mateOne)
	if _, err := s.run(s.enaRequest("PRJEB0001")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(s.root, filepath.FromSlash(mateOne))); err != nil {
		t.Fatal(err)
	}
	s.interruptAfterTheFirstFile()
	if got, want := s.staleness(mateOne), "done, groups diverged 0, events 1, open 0"; got != want {
		t.Errorf("%s, want %s", got, want)
	}
}

func TestADoneFileWithTheContentVerifiedThatFailsACheckKeepsItsStatus(t *testing.T) {
	s := newStudy(t)
	s.pairedAndSingle()
	s.complete()
	var declared string
	if err := s.query(`SELECT md5_expected FROM files WHERE path = ?`, mateOne).Scan(&declared); err != nil {
		t.Fatal(err)
	}
	other := strings.Repeat("0", 32)
	s.exec(`UPDATE files SET md5_expected = ? WHERE path = ?`, other, mateOne)
	res, err := s.run(s.enaRequest("PRJEB0001"))
	if err != nil || res.ExitCode(true) != verifier.ExitFatal {
		t.Fatalf("exit %d (%v)", res.ExitCode(true), err)
	}
	if got := s.staleness(mateOne); got != "done, groups diverged 0, events 0, open 0" {
		t.Errorf("%s: the content is the one verified", got)
	}
	if got, want := s.openChecks(t), []string{"SRR0000001_1.fastq.gz checksum_mismatch " + other + " " + declared + " fatal"}; !slices.Equal(got, want) {
		t.Errorf("open %q, want %q", got, want)
	}
	s.exec(`UPDATE files SET md5_expected = ? WHERE path = ?`, declared, mateOne)
	s.complete()
	if got := s.openChecks(t); len(got) != 0 {
		t.Errorf("open %q after a fetch that the file passed", got)
	}
}
