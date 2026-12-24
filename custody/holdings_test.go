package custody

import (
	"context"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/secret"
	"github.com/colligo-go/colligo/verifier"
)

func (s *study) holdings() map[string]Holding {
	s.t.Helper()
	st, run := s.open("lock")
	held, err := Holdings(context.Background(), st, StatusOptions{Window: window})
	if err != nil {
		s.t.Fatal(err)
	}
	if err := run.End(0); err != nil {
		s.t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		s.t.Fatal(err)
	}
	out := map[string]Holding{}
	for _, h := range held {
		out[h.Path.String()] = h
	}
	return out
}

func TestTheLineOfAFileOfTheStudyIsTheOneOfAReadOfIt(t *testing.T) {
	s := fetched(t)
	held := s.holdings()
	if len(held) != 3 {
		t.Fatalf("%d files held", len(held))
	}
	for rel, h := range held {
		name := secret.NewName(s.path(rel))
		read, err := verifier.CheckFile(context.Background(), name, verifier.Options{})
		if err != nil {
			t.Fatal(err)
		}
		want := verifier.LockEntry(name, read.Result, nil)
		if got := h.LockEntry(name); !reflect.DeepEqual(got, want) || got.Format != "fastq/gzip" || got.Reads == nil {
			t.Errorf("the study says %+v\nthe file says %+v", got, want)
		}
		if !h.Current || h.Fatal || h.Custody != CustodyVerified || h.Content.MD5Hex() != read.MD5 || h.Asset != nil {
			t.Errorf("%s: %+v", rel, h.FileCustody)
		}
	}
}

func TestWhatIsKeptOfAFileHoldsUntilSomethingTellsItApart(t *testing.T) {
	const finding = `INSERT INTO discrepancies (run_id, file_id, field, declared, observed, severity, created_at)
		SELECT (SELECT max(id) FROM tool_runs), id, 'count_mismatch', '1', '2', ?, '2026-12-24T00:00:00.000Z' FROM files WHERE path = ?`
	for name, c := range map[string]struct {
		change         func(s *study)
		current, fatal bool
		custody        Custody
	}{
		"nothing":       {func(*study) {}, true, false, CustodyVerified},
		"an old read":   {func(s *study) { s.readOn(map[string]string{mateOne: "2020-01-02"}) }, true, false, CustodyStale},
		"another stat":  {func(s *study) { s.touch(mateOne) }, false, false, CustodyStale},
		"another group": {func(s *study) { s.flipKeepingStat(mateOne, 40); s.verify(Options{Mode: Deep}) }, false, true, CustodyInvalid},
		"a file gone": {func(s *study) {
			if err := os.Remove(s.path(mateOne)); err != nil {
				s.t.Fatal(err)
			}
		}, false, true, CustodyStale},
		"a check that failed": {func(s *study) { s.verify(Options{}); s.exec(finding, "blocking", mateOne) }, false, false, CustodyInvalid},
		"a fatal finding":     {func(s *study) { s.verify(Options{}); s.exec(finding, "fatal", mateOne) }, false, true, CustodyInvalid},
	} {
		t.Run(name, func(t *testing.T) {
			s := fetched(t)
			c.change(s)
			held := s.holdings()
			h := held[mateOne]
			if h.Current != c.current || h.Fatal != c.fatal || h.Custody != c.custody || h.Content.Size == 0 {
				t.Fatalf("current %v fatal %v custody %s, %d bytes kept", h.Current, h.Fatal, h.Custody, h.Content.Size)
			}
			if other := held[big]; !other.Current || other.Fatal {
				t.Fatalf("the finding of a file reached another one: %+v", other.FileCustody)
			}
		})
	}
}

func TestOnlyAConfirmedReleaseEntersALock(t *testing.T) {
	s := fetched(t)
	s.exec(`INSERT INTO reference_assets (id, experiment_id, asset_kind, assembly, release, release_confidence, file_id)
		SELECT f.id, 'PRJEB0001', 'gtf', 'GRCh38', 'GENCODE 44', 'inferred', f.id FROM files f WHERE f.path = ?`, big)
	if h := s.holdings()[big]; h.Asset == nil || h.Asset.Assembly != "GRCh38" || h.LockEntry(h.Path).Release != "" {
		t.Fatalf("asset %+v, release %q", h.Asset, h.LockEntry(h.Path).Release)
	}
	s.exec(`UPDATE reference_assets SET release_confidence = 'confirmed'`)
	if h := s.holdings()[big]; h.LockEntry(h.Path).Release != "gencode-44" {
		t.Fatalf("release %q", h.LockEntry(h.Path).Release)
	}
}

func TestAContentWhoseDigestWasNotKeptIsNamed(t *testing.T) {
	s := fetched(t)
	s.exec(`DELETE FROM facts WHERE root = (SELECT blake3_root FROM files WHERE path = ?)`, big)
	st, run := s.open("lock")
	defer run.End(0)
	if _, err := Holdings(context.Background(), st, StatusOptions{}); err == nil || !strings.Contains(err.Error(), big+": the study kept no digest") {
		t.Fatalf("holdings without a digest: %v", err)
	}
}
