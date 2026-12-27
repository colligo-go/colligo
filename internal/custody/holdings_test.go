package custody

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/internal/facts"
	"github.com/colligo-go/colligo/internal/lockfile"
	"github.com/colligo-go/colligo/internal/manifest"
	"github.com/colligo-go/colligo/internal/verifier"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
)

func (s *study) holdings() map[string]Holding {
	s.t.Helper()
	st, run := s.open("lock")
	held, _, err := Holdings(context.Background(), st, StatusOptions{Window: window})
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
	if _, _, err := Holdings(context.Background(), st, StatusOptions{}); err == nil || !strings.Contains(err.Error(), big+": the study kept no digest") {
		t.Fatalf("holdings without a digest: %v", err)
	}
}

func (s *study) export(out, root string) (manifest.Manifest, error) {
	s.t.Helper()
	st, run := s.open("manifest")
	defer st.Close()
	held, report, err := Holdings(context.Background(), st, StatusOptions{Window: window})
	if err != nil {
		s.t.Fatal(err)
	}
	m, err := Export(context.Background(), st, held, report, "demo", secret.NewName(out), secret.NewName(root))
	return m, errors.Join(err, run.End(0))
}

func (s *study) attest(out string) manifest.Attestation {
	s.t.Helper()
	a, err := manifest.Attest(context.Background(), secret.NewName(out), secret.NewName(s.root), manifest.AttestOptions{Jobs: 2})
	if err != nil {
		s.t.Fatal(err)
	}
	return a
}

func TestAnExportOverAFileOfSomeoneLeavesNothingBesideIt(t *testing.T) {
	s := fetched(t)
	out := filepath.Join(t.TempDir(), "notes.txt")
	if err := os.WriteFile(out, []byte("the notes of a person\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := s.export(out, s.root); err == nil || !strings.Contains(err.Error(), "notes.txt is there and was not replaced") {
		t.Fatalf("an export over a file of someone: %v", err)
	}
	if _, err := os.Stat(out + manifest.OutboardSuffix); !os.IsNotExist(err) {
		t.Fatalf("the refused export left an outboard beside the file (%v)", err)
	}
}

func TestAStudyAttestsAgainstItsOwnManifestAndACorruptedGroupIsNamed(t *testing.T) {
	s := fetched(t)
	s.exec(`INSERT INTO reference_assets (id, experiment_id, asset_kind, assembly, release, release_confidence, file_id)
		SELECT f.id, 'PRJEB0001', 'gtf', 'GRCh38', 'GENCODE 44', 'inferred', f.id FROM files f WHERE f.path = ?`, mateOne)
	out := filepath.Join(t.TempDir(), "m.json")
	m, err := s.export(out, s.root)
	if err != nil {
		t.Fatal(err)
	}
	if a := s.attest(out); a.ExitCode() != verifier.ExitOK || len(a.Files) != 3 || a.Manifest.StudyID != "demo" {
		t.Fatalf("exit %d: %+v", a.ExitCode(), a.Files)
	}
	read, err := verifier.CheckFile(context.Background(), secret.NewName(s.path(big)), verifier.Options{})
	if err != nil {
		t.Fatal(err)
	}
	line := verifier.LockEntry(secret.NewName(big), read.Result, nil)
	file := m.Files[slices.IndexFunc(m.Files, func(f manifest.File) bool { return f.Name.String() == big })]
	if *file.Size != read.Size || file.BLAKE3Root != read.BLAKE3 || file.MD5 != read.MD5 || file.SHA256 != read.SHA256 || file.Format != line.Format || *file.Reads != *line.Reads || *file.Bases != *line.Bases || file.GroupSize != facts.GroupSize || file.Outboard == "" {
		t.Fatalf("%+v\nis not what a read finds: %+v", file, line)
	}
	if file.Source != "ena" || file.Experiment != "PRJEB0001" || file.Sample != "SRR0000003" || !strings.HasSuffix(file.URL.String(), "SRR0000003.fastq.gz") || file.CustodyState != "verified" || file.LastVerifiedAt == "" || file.ID == "" {
		t.Fatalf("%+v", file)
	}
	if len(m.References) != 1 || m.References[0] != (manifest.Reference{ID: m.Files[0].ID, Kind: "gtf", Assembly: "GRCh38", Release: "GENCODE 44", ReleaseConfidence: "inferred"}) {
		t.Fatalf("references %+v", m.References)
	}
	s.flipKeepingStat(big, facts.GroupSize+17)
	a := s.attest(out)
	i := slices.IndexFunc(a.Files, func(f manifest.Attested) bool { return f.State != manifest.Conforming })
	if a.ExitCode() != verifier.ExitIncomplete || a.Counts()[manifest.Conforming] != 2 || a.Files[i].File.Name.String() != big || !slices.Equal(a.Files[i].Groups, []int{1}) || a.Files[i].Reason != "group 1 of 3 differs" {
		t.Fatalf("exit %d: %+v", a.ExitCode(), a.Files)
	}
}

func TestAManifestSaysWhatTheLastReadFoundAndHowFarItIsTrusted(t *testing.T) {
	s := fetched(t)
	s.touch(mateOne)
	s.exec(`UPDATE files SET status = 'pending', blake3_root = NULL, last_verified_at = NULL WHERE path = ?`, mateTwo)
	s.flipKeepingStat(big, 3)
	s.verify(Options{Mode: Deep})
	s.touch(mateOne)
	m, err := s.export(filepath.Join(t.TempDir(), "m.json"), s.root)
	if err != nil {
		t.Fatal(err)
	}
	states, fractions := map[string]string{}, map[string]float64{}
	for _, f := range m.Files {
		states[f.Name.String()], fractions[f.Name.String()] = f.CustodyState, f.VerifiedFraction
		if known := f.Name.String() != mateTwo; (f.BLAKE3Root != "") != known || (f.Size != nil) != known || (f.MD5 != "") != known {
			t.Errorf("%s: %+v", f.Name, f)
		}
	}
	if want := map[string]string{mateOne: "stale", mateTwo: "unverified", big: "invalid"}; !maps.Equal(states, want) {
		t.Fatalf("custody %v, want %v", states, want)
	}
	if want := map[string]float64{mateOne: 1, mateTwo: 1, big: 2. / 3}; !maps.Equal(fractions, want) {
		t.Fatalf("verified %v, want %v", fractions, want)
	}
}

func TestAManifestSaysWhyTheStudyWasNotComplete(t *testing.T) {
	s := fetched(t)
	s.adopt("ega", "EGAD1", "S1", "mine.fastq.gz", model.StatusAdopted)
	const uncounted = "no source has declared how many files the experiment has"
	for _, c := range []struct {
		change string
		want   []manifest.Shortfall
		lacks  bool
	}{
		{`SELECT 1`, []manifest.Shortfall{{Experiment: "EGAD1", Reason: uncounted}}, false},
		{`UPDATE files SET status = 'failed' WHERE origin = 'adopted'`, []manifest.Shortfall{{Experiment: "EGAD1", Reason: "not every adopted file is under custody"}}, true},
		{`UPDATE files SET status = CASE origin WHEN 'adopted' THEN 'adopted' ELSE 'failed' END`, []manifest.Shortfall{{Experiment: "EGAD1", Reason: uncounted}, {Experiment: "PRJEB0001", Reason: "not every declared file is downloaded"}}, true},
	} {
		s.exec(c.change)
		if r := s.status(StatusOptions{}); r.Lacking() != c.lacks || !reflect.DeepEqual(r.Shortfalls(), c.want) {
			t.Errorf("%s: lacking %v, %+v", c.change, r.Lacking(), r.Shortfalls())
		}
		out := filepath.Join(t.TempDir(), "m.json")
		if _, err := s.export(out, s.root); err != nil {
			t.Fatal(err)
		}
		if got := s.attest(out).Manifest.Incomplete; !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: the manifest says %+v", c.change, got)
		}
	}
	whole := fetched(t)
	if m, err := whole.export(filepath.Join(t.TempDir(), "m.json"), whole.root); err != nil || m.Incomplete == nil || len(m.Incomplete) != 0 || whole.status(StatusOptions{}).Lacking() {
		t.Errorf("a complete study: %+v (%v)", m.Incomplete, err)
	}
}

func TestAManifestIsNotMadeOfGroupsThatDoNotLeadToTheRoot(t *testing.T) {
	const ofBig = ` WHERE idx = 2 AND file_id = (SELECT id FROM files WHERE path = ?)`
	for name, c := range map[string]struct{ statement, says string }{
		"a group is gone":          {`DELETE FROM file_groups` + ofBig, "the 2 groups the study kept do not lead to its root"},
		"a group is another one":   {`UPDATE file_groups SET cv = '` + strings.Repeat("0", 64) + `'` + ofBig, "the 3 groups the study kept do not lead to its root"},
		"a group is no digest":     {`UPDATE file_groups SET cv = 'ab'` + ofBig, "no chaining value for group 2"},
		"a group follows no other": {`UPDATE file_groups SET idx = 9` + ofBig, "does not follow the groups before it"},
	} {
		s := fetched(t)
		s.exec(c.statement, big)
		out := filepath.Join(t.TempDir(), "m.json")
		if _, err := s.export(out, s.root); err == nil || !strings.Contains(err.Error(), big) || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v", name, err)
		}
		if _, err := os.Stat(out); !os.IsNotExist(err) {
			t.Errorf("%s: a manifest was written", name)
		}
	}
}

func TestAManifestNamesFilesRelativeToOneFolder(t *testing.T) {
	s := fetched(t)
	out := filepath.Join(t.TempDir(), "m.json")
	m, err := s.export(out, filepath.Dir(s.root))
	if err != nil || m.Files[0].Name.String() != filepath.ToSlash(filepath.Join(filepath.Base(s.root), mateOne)) {
		t.Fatalf("%v (%v)", m.Files, err)
	}
	var misplaced *lockfile.PlaceError
	if _, err := s.export(out, filepath.Join(s.root, "ena", "other")); !errors.As(err, &misplaced) || !strings.Contains(err.Error(), "give --root a folder that holds them all") {
		t.Fatalf("a file outside the root: %v", err)
	}
}
