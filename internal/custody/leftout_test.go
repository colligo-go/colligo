package custody

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/colligo-go/colligo/internal/lockfile"
	"github.com/colligo-go/colligo/internal/manifest"
	"github.com/colligo-go/colligo/internal/store"
	"github.com/colligo-go/colligo/internal/verifier"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
)

func (s *study) goesWithout(left ...store.LeftOut) {
	s.t.Helper()
	ctx := context.Background()
	st, run := s.open("fetch")
	files, err := st.Files(ctx)
	if err != nil {
		s.t.Fatal(err)
	}
	var members []store.SetMember
	for _, f := range files {
		out := slices.ContainsFunc(left, func(l store.LeftOut) bool { return l.Run == f.Sample || l.File == f.Path.Base() })
		if out || f.Origin != store.OriginFetched {
			continue
		}
		sample := store.SampleIDFor(f.Experiment, f.Sample)
		members = append(members, store.SetMember{Identity: store.IdentityFor(sample, f.URL), Sample: sample, Label: f.Path})
	}
	if err := run.SaveExperiment(ctx, store.Experiment{ID: "PRJEB0001", Source: "ena", Type: "unknown", ExpectedFileCount: len(members)}); err != nil {
		s.t.Fatal(err)
	}
	if _, err := run.SaveSourceSet(ctx, "PRJEB0001", members, left); err != nil {
		s.t.Fatal(err)
	}
	if err := run.End(0); err != nil {
		s.t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		s.t.Fatal(err)
	}
}

func TestWhatIsLeftOutIsNamedAndCountsNowhere(t *testing.T) {
	run := store.LeftOut{Run: "SRR0000003", Reason: "suppressed"}
	file := store.LeftOut{File: secret.NewName("SRR0000001_2.fastq.gz"), Reason: "no longer declared"}
	never := store.LeftOut{Run: "SRR0000009", Reason: "never held"}
	for name, damage := range map[string]func(*study, string){
		"intact":              func(*study, string) {},
		"gone from its path":  func(s *study, rel string) { os.Remove(s.path(rel)) },
		"never downloaded":    func(s *study, rel string) { s.exec(`UPDATE files SET status = 'failed' WHERE path = ?`, rel) },
		"replaced, and stale": func(s *study, rel string) { s.flipKeepingStat(rel, 100); s.verify(Options{Mode: Deep}) },
	} {
		t.Run(name, func(t *testing.T) {
			s := fetched(t)
			damage(s, big)
			damage(s, mateTwo)
			s.goesWithout(run, file, never)
			r := s.status(StatusOptions{})
			e := r.Experiments[0]
			want := []manifest.LeftOut{{Experiment: "PRJEB0001", Run: run.Run, Reason: run.Reason}, {Experiment: "PRJEB0001", File: file.File, Reason: file.Reason}, {Experiment: "PRJEB0001", Run: never.Run, Reason: never.Reason}}
			if !reflect.DeepEqual(e.LeftOut, want) || !slices.Equal(e.Outside, []secret.Name{secret.NewName(mateTwo), secret.NewName(big)}) {
				t.Errorf("left out %+v, outside custody %v", e.LeftOut, e.Outside)
			}
			if !e.Complete || !r.Complete() || e.ExpectedFileCount != 1 || e.Declared != 1 || e.Downloaded != 1 || e.Verified != 1 || len(e.Empty) != 0 || !reflect.DeepEqual(e.Samples, []SampleSummary{{Accession: "SRR0000001", Declared: 1, Downloaded: 1, Verified: 1}}) {
				t.Errorf("experiment %+v", e)
			}
			if len(r.Files) != 1 || r.ExitCode() != verifier.ExitOK || !reflect.DeepEqual(r.OpenBySeverity(), map[model.Severity]int{model.Fatal: 0, model.Blocking: 0, model.Advisory: 3}) {
				t.Errorf("%d files under custody, exit %d, open %+v", len(r.Files), r.ExitCode(), r.Open)
			}
			if got := s.verify(Options{Mode: Deep}); len(got.Files) != 1 || got.NotDone != 0 || got.ExitCode(false) != verifier.ExitOK {
				t.Errorf("verify read %d files, %d not done, exit %d", len(got.Files), got.NotDone, got.ExitCode(false))
			}
			held := s.holdings()
			if _, ok := held["ena/PRJEB0001/SRR0000001_1.fastq.gz"]; !ok || len(held) != 1 {
				t.Errorf("held %v", held)
			}
			s.goesWithout()
			if r := s.status(StatusOptions{}); len(r.Files) != 3 || len(r.Experiments[0].LeftOut)+len(r.Experiments[0].Outside) != 0 || r.Complete() == (name != "intact" && name != "gone from its path") {
				t.Errorf("back in the study: %d files, complete %v, %+v", len(r.Files), r.Complete(), r.Experiments[0])
			}
		})
	}
}

func TestARunWhoseFileIsLeftOutStillHasNone(t *testing.T) {
	s := fetched(t)
	s.goesWithout(store.LeftOut{File: secret.NewName("SRR0000003.fastq.gz"), Reason: "why"})
	if e := s.status(StatusOptions{}).Experiments[0]; e.Complete || !slices.Equal(e.Empty, []string{"SRR0000003"}) {
		t.Errorf("experiment %+v", e)
	}
}

func TestAnExperimentWithNothingLeftIsCompleteAndAStudyWithNothingIsNot(t *testing.T) {
	s := fetched(t)
	s.goesWithout(store.LeftOut{Run: "SRR0000001", Reason: "why"}, store.LeftOut{Run: "SRR0000003", Reason: "why"})
	r := s.status(StatusOptions{})
	if e := r.Experiments[0]; !e.Complete || e.Declared != 0 || len(e.Empty)+len(e.Samples) != 0 {
		t.Errorf("experiment %+v", e)
	}
	if r.Complete() {
		t.Error("a study without a file is complete")
	}
	s.goesWithout(store.LeftOut{File: secret.NewName("SRR0000003.fastq.gz"), Reason: "why"})
	s.exec(`DELETE FROM file_groups`)
	s.exec(`DELETE FROM file_events`)
	s.exec(`UPDATE discrepancies SET file_id = NULL`)
	s.exec(`DELETE FROM files`)
	s.exec(`DELETE FROM samples`)
	s.exec(`UPDATE experiments SET expected_file_count = 0`)
	if e := s.status(StatusOptions{}).Experiments[0]; e.Complete || len(e.LeftOut) != 1 {
		t.Errorf("no run is left out, and an experiment without a file is complete: %+v", e)
	}
	s.goesWithout()
	if e := s.status(StatusOptions{}).Experiments[0]; e.Complete || e.LeftOut != nil {
		t.Errorf("nothing is left out, and an experiment without a file is complete: %+v", e)
	}
}

func TestAnAdoptedCopyOfARunLeftOutIsUnderCustody(t *testing.T) {
	s := fetched(t)
	s.adopt("ena", "PRJEB0001", "SRR0000003", "mine.fastq.gz", model.StatusAdopted)
	s.goesWithout(store.LeftOut{Run: "SRR0000003", Reason: "suppressed"})
	r := s.status(StatusOptions{})
	if f := custodyByPath(r)["mine.fastq.gz"]; f.Custody != CustodyAdopted || !r.Complete() || r.Experiments[0].Adopted != 1 || len(r.Files) != 3 {
		t.Errorf("custody %s, %+v", f.Custody, r.Experiments[0])
	}
}

func TestAManifestSaysWhatTheStudyGoesWithoutAndWhy(t *testing.T) {
	s := fetched(t)
	out := filepath.Join(t.TempDir(), "m.json")
	if m, err := s.export(out, s.root); err != nil || m.LeftOut == nil || len(m.LeftOut) != 0 {
		t.Fatalf("nothing is left out: %+v (%v)", m.LeftOut, err)
	}
	s.goesWithout(store.LeftOut{Run: "SRR0000003", Reason: "suppressed"}, store.LeftOut{File: secret.NewName("SRR0000001_2.fastq.gz"), Reason: "no longer declared"})
	if _, err := s.export(out, s.root); err != nil {
		t.Fatal(err)
	}
	want := []manifest.LeftOut{{Experiment: "PRJEB0001", Run: "SRR0000003", Reason: "suppressed"}, {Experiment: "PRJEB0001", File: secret.NewName("SRR0000001_2.fastq.gz"), Reason: "no longer declared"}}
	a := s.attest(out)
	if !reflect.DeepEqual(a.Manifest.LeftOut, want) || len(a.Files) != 1 || a.ExitCode() != verifier.ExitOK {
		t.Errorf("%d files, exit %d, left out %+v", len(a.Files), a.ExitCode(), a.Manifest.LeftOut)
	}
}

func TestALockHasNoLineForWhatIsLeftOut(t *testing.T) {
	s := fetched(t)
	place := lockfile.Place{Lock: secret.NewName(filepath.Join(s.root, "colligo.lock")), Root: secret.NewName(s.root)}
	pin := func() Pinned {
		t.Helper()
		var held []Holding
		for _, h := range s.holdings() {
			held = append(held, h)
		}
		out, err := Pin(held, place, false)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	pin()
	if err := os.Remove(s.path(big)); err != nil {
		t.Fatal(err)
	}
	s.goesWithout(store.LeftOut{Run: "SRR0000003", Reason: "why"})
	if out := pin(); out.ExitCode(false) != verifier.ExitOK || out.Files != 2 || out.Changes == nil || out.Changes.Removed != 1 {
		t.Errorf("pinned %+v", out)
	}
}
