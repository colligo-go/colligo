package custody

import (
	"os"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/internal/verifier"
	"github.com/colligo-go/colligo/model"
)

const (
	mateOne = "ena/PRJEB0001/SRR0000001_1.fastq.gz"
	mateTwo = "ena/PRJEB0001/SRR0000001_2.fastq.gz"
)

func (s *study) readOn(days map[string]string) {
	s.t.Helper()
	for rel, day := range days {
		s.exec(`UPDATE files SET last_verified_at = ? WHERE path = ?`, day+"T00:00:00.000Z", rel)
	}
}

func (s *study) size(rel string) int64 {
	s.t.Helper()
	info, err := os.Stat(s.path(rel))
	if err != nil {
		s.t.Fatal(err)
	}
	return info.Size()
}

func read(r Result) []string {
	var out []string
	for _, f := range r.Files {
		if f.Outcome == Verified {
			out = append(out, f.Path.String())
		}
	}
	return out
}

func TestEachScrubGoesOnFromTheFileLeftUnreadTheLongest(t *testing.T) {
	s := fetched(t)
	s.readOn(map[string]string{mateOne: "2026-03-01", big: "2026-01-01", mateTwo: "2026-02-01"})
	for i, want := range []struct{ file, oldest string }{
		{big, "2026-02-01T00:00:00.000Z"},
		{mateTwo, "2026-03-01T00:00:00.000Z"},
		{mateOne, ""},
	} {
		res := s.verify(Options{Mode: Scrub, Ceiling: 1})
		got := read(res)
		if len(got) != 1 || got[0] != want.file || res.ExitCode(false) != verifier.ExitOK || res.Counts()[Unchanged] != 2 {
			t.Fatalf("scrub %d read %q, want %s alone, even when it is larger than the ceiling (%v)", i, got, want.file, res.Counts())
		}
		if want.oldest == "" {
			want.oldest = s.lastVerified()[big]
		}
		if res.Oldest != want.oldest {
			t.Fatalf("scrub %d: the oldest read left is %s, want %s", i, res.Oldest, want.oldest)
		}
	}
}

func TestAScrubStopsAtTheFirstFileThatDoesNotFit(t *testing.T) {
	s := fetched(t)
	days := map[string]string{mateOne: "2026-01-01", big: "2026-02-01", mateTwo: "2026-03-01"}
	s.readOn(days)
	if got := read(s.verify(Options{Mode: Scrub, Ceiling: s.size(mateOne) + s.size(big) - 1})); len(got) != 1 || got[0] != mateOne {
		t.Fatalf("read %q: a small file read in place of the large one would leave the large one unread for ever", got)
	}
	s.readOn(days)
	if got := read(s.verify(Options{Mode: Scrub, Ceiling: s.size(mateOne) + s.size(big)})); len(got) != 2 || got[0] != mateOne || got[1] != big {
		t.Fatalf("read %q, and the first two fit", got)
	}
}

func TestAScrubReadsAFileWhoseStatChangedBeforeTheOthers(t *testing.T) {
	s := fetched(t)
	s.readOn(map[string]string{mateOne: "2026-01-01", big: "2026-02-01", mateTwo: "2026-03-01"})
	s.touch(mateTwo)
	if got := read(s.verify(Options{Mode: Scrub, Ceiling: 1})); len(got) != 1 || got[0] != mateTwo {
		t.Fatalf("read %q", got)
	}
	s.readOn(map[string]string{mateTwo: "2026-03-01"})
	s.touch(mateTwo)
	s.touch(big)
	res := s.verify(Options{Mode: Scrub, Ceiling: 1})
	files := byPath(res)
	if files[big].Outcome != Verified || files[mateTwo].Outcome != Changed || files[mateTwo].Severity != model.Blocking || !strings.Contains(files[mateTwo].Reason, "this scrub had no room for it") {
		t.Fatalf("%+v", files)
	}
	if files[mateOne].Outcome != Unchanged || files[mateOne].Reason == "" || res.ExitCode(false) != verifier.ExitIncomplete || res.Oldest != "2026-01-01T00:00:00.000Z" {
		t.Fatalf("exit %d, oldest %s, %+v", res.ExitCode(false), res.Oldest, files[mateOne])
	}
}

func TestAFileThatIsGoneTakesNoRoomOfAScrub(t *testing.T) {
	s := fetched(t)
	s.readOn(map[string]string{mateOne: "2026-01-01", big: "2026-03-01", mateTwo: "2026-02-01"})
	if err := os.Remove(s.path(mateOne)); err != nil {
		t.Fatal(err)
	}
	res := s.verify(Options{Mode: Scrub, Ceiling: 1})
	if got := read(res); len(got) != 1 || got[0] != mateTwo || byPath(res)[mateOne].Outcome != Unreadable || res.ExitCode(false) != verifier.ExitFatal {
		t.Fatalf("read %q, %+v", got, byPath(res)[mateOne])
	}
}

func TestAFileThatCannotBeOpenedTakesNoRoomOfAScrub(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root opens every file")
	}
	s := fetched(t)
	s.readOn(map[string]string{mateOne: "2026-01-01", big: "2026-03-01", mateTwo: "2026-02-01"})
	if err := os.Chmod(s.path(mateOne), 0); err != nil {
		t.Fatal(err)
	}
	res := s.verify(Options{Mode: Scrub, Ceiling: 1})
	if got := read(res); len(got) != 1 || got[0] != mateTwo || byPath(res)[mateOne].Outcome != Unreadable || res.ExitCode(false) != verifier.ExitFatal {
		t.Fatalf("read %q, %+v", got, byPath(res)[mateOne])
	}
}

func TestADamagedFileTakesNoRoomOfAScrub(t *testing.T) {
	s := fetched(t)
	s.flipKeepingStat(mateOne, 30)
	s.touch(mateOne)
	s.verify(Options{})
	s.readOn(map[string]string{mateOne: "2026-01-01", big: "2026-03-01", mateTwo: "2026-02-01"})
	res := s.verify(Options{Mode: Scrub, Ceiling: 1})
	if got := read(res); len(got) != 1 || got[0] != mateTwo || byPath(res)[mateOne].Outcome != Stale {
		t.Fatalf("read %q, %+v", got, byPath(res)[mateOne])
	}
}

func TestAScrubReadsAFileKnownToFailAfterTheOthers(t *testing.T) {
	s := fetched(t)
	s.exec(`UPDATE files SET md5_expected = ? WHERE path = ?`, strings.Repeat("0", 32), mateOne)
	s.readOn(map[string]string{mateOne: "2026-01-01", big: "2026-02-01", mateTwo: "2026-03-01"})
	for i, want := range []struct{ file, oldest string }{
		{mateOne, "2026-02-01T00:00:00.000Z"},
		{big, "2026-03-01T00:00:00.000Z"},
		{mateTwo, ""},
	} {
		res := s.verify(Options{Mode: Scrub, Ceiling: 1})
		files := byPath(res)
		if files[want.file].Read == 0 || files[mateOne].Outcome != Invalid || res.ExitCode(false) != verifier.ExitFatal {
			t.Fatalf("scrub %d did not read %s, or forgot the file that fails: %+v", i, want.file, files)
		}
		if want.oldest == "" {
			want.oldest = s.lastVerified()[big]
		}
		if res.Oldest != want.oldest {
			t.Fatalf("scrub %d: the oldest read left is %s, want %s", i, res.Oldest, want.oldest)
		}
	}
}

func TestAReadDatedAfterNowIsNotTrustedAndIsTheFirstOfAScrub(t *testing.T) {
	s := fetched(t)
	s.readOn(map[string]string{mateOne: "2026-01-01", big: "2126-01-01", mateTwo: "2026-02-01"})
	c := custodyByPath(s.status(StatusOptions{}))[big]
	if c.Custody != CustodyStale || !strings.Contains(c.Reason, "dated 2126-01-01T00:00:00.000Z, after the clock of this machine") {
		t.Fatalf("a window that ends in a hundred years: %+v", c)
	}
	res := s.verify(Options{Mode: Scrub, Ceiling: 1})
	if got := read(res); len(got) != 1 || got[0] != big || res.Counts()[Unchanged] != 2 {
		t.Fatalf("read %q (%v)", got, res.Counts())
	}
	if at := s.lastVerified()[big]; strings.HasPrefix(at, "2126") {
		t.Fatalf("still dated %s", at)
	}
}
