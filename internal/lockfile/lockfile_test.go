package lockfile

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/secret"
)

var root = strings.Repeat("ab", 32)

func onDisk(t *testing.T, content string) secret.Name {
	t.Helper()
	path := filepath.Join(t.TempDir(), FileName)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return secret.NewName(path)
}

func TestLockIsSortedStableAndHoldsNoTime(t *testing.T) {
	reads, bases := int64(20), int64(1000)
	entries := []Entry{
		{Name: secret.NewName("b.fastq.gz"), BLAKE3: root, Size: 10, Format: "fastq/gzip", Reads: &reads, Bases: &bases},
		{Name: secret.NewName("a file.gtf"), BLAKE3: root, Size: 5, Format: "gtf", Release: "gencode-44", Coord: "ucsc"},
	}
	var first, second bytes.Buffer
	if err := Write(&first, entries); err != nil {
		t.Fatal(err)
	}
	if err := Write(&second, []Entry{entries[1], entries[0]}); err != nil {
		t.Fatal(err)
	}
	want := "colligo-lock 1\n" +
		"\"a file.gtf\" blake3=" + root + " size=5 format=gtf release=gencode-44 coord=ucsc\n" +
		"b.fastq.gz blake3=" + root + " size=10 format=fastq/gzip reads=20 bases=1000\n"
	if first.String() != want || second.String() != want {
		t.Fatalf("lock:\n%s\nother order:\n%s", first.String(), second.String())
	}
}

func TestLockRefusesWhatItCannotPin(t *testing.T) {
	for reason, entries := range map[string][]Entry{
		"appears twice":  {{Name: secret.NewName("a"), BLAKE3: root}, {Name: secret.NewName("a"), BLAKE3: root}},
		"no BLAKE3 root": {{Name: secret.NewName("a"), BLAKE3: "short"}},
		"negative size":  {{Name: secret.NewName("a"), BLAKE3: root, Size: -1}},
		"one field":      {{Name: secret.NewName("a"), BLAKE3: root, Release: "x y"}},
		"outside":        {{Name: secret.NewName("../a"), BLAKE3: root}},
		"absolute":       {{Name: secret.NewName("/data/a"), BLAKE3: root}},
		"shortest form":  {{Name: secret.NewName("data//a"), BLAKE3: root}},
	} {
		if err := Write(&bytes.Buffer{}, entries); err == nil || !strings.Contains(err.Error(), reason) {
			t.Errorf("%s: %v", reason, err)
		}
	}
}

func TestEveryNameAndFieldComesBackAsItWasWritten(t *testing.T) {
	reads, bases := int64(0), int64(1000)
	var entries []Entry
	for _, name := range []string{"a", "data/b.fastq.gz", "a name", "tab\tand\nline", `quo"te`, `back\slash`, "k=v", "é.gtf", "\xff\xfe.gtf", "\u00a0.gtf", "\u202egtf.exe", "-n", "colligo-lock"} {
		entries = append(entries, Entry{Name: secret.NewName(name), BLAKE3: root, Size: 7})
	}
	entries = append(entries, Entry{Name: secret.NewName("z"), BLAKE3: root, Size: 1 << 40, Format: "fastq/gzip", Reads: &reads, Bases: &bases, Release: "gencode-44", Seqcol: "tmnbiAyj2fke68d_TYjq2g487US8C15r", Coord: "x"})
	var written bytes.Buffer
	if err := Write(&written, entries); err != nil {
		t.Fatal(err)
	}
	for _, start := range []string{`"k=v" blake3=`, "é.gtf blake3="} {
		if !strings.Contains(written.String(), "\n"+start) {
			t.Errorf("a name is not written as colligo 0.3.0 wrote it: no line starts with %s", start)
		}
	}
	got, err := Read(onDisk(t, written.String()))
	if err != nil {
		t.Fatalf("%v\n%s", err, written.String())
	}
	var again bytes.Buffer
	if err := Write(&again, got); err != nil || again.String() != written.String() || len(got) != len(entries) {
		t.Fatalf("%d entries (%v)\n%s", len(got), err, again.String())
	}
	full := got[slices.IndexFunc(got, func(e Entry) bool { return e.Name.String() == "z" })]
	if *full.Reads != 0 || *full.Bases != 1000 || full.Size != 1<<40 || got[0].Reads != nil {
		t.Fatalf("%+v", full)
	}
	for _, line := range strings.Split(written.String(), "\n") {
		for _, r := range line {
			if r < ' ' || r == 0x202e || r == 0xa0 || r == 0xfffd {
				t.Errorf("a name acts on the terminal or shows as another: %q", line)
			}
		}
	}
}

func TestALockConvertedToWindowsLineEndingsIsTheSameLock(t *testing.T) {
	got, err := Read(onDisk(t, "colligo-lock 1\r\na blake3="+root+" size=1 format=gtf\r\n"))
	if err != nil || len(got) != 1 || got[0].Format != "gtf" {
		t.Fatalf("%+v (%v)", got, err)
	}
}

func TestALockThatIsNotUnderstoodIsRefusedWhole(t *testing.T) {
	good := "a blake3=" + root + " size=1"
	for name, c := range map[string]struct {
		content string
		line    int
		reason  string
	}{
		"empty":               {"", 1, "not a colligo.lock"},
		"another file":        {"sample,fastq_1\n", 1, "not a colligo.lock"},
		"a binary file":       {strings.Repeat("\x00", 1<<20), 1, "not a colligo.lock"},
		"a newer version":     {"colligo-lock 2\n" + good + "\n", 1, "version 2"},
		"cut in its last":     {"colligo-lock 1\n" + good + "\n" + good[:20], 3, "cut"},
		"cut header":          {"colligo-lock 1", 1, "cut"},
		"blank line":          {"colligo-lock 1\n\n" + good + "\n", 2, "empty"},
		"a merge conflict":    {"colligo-lock 1\n<<<<<<< HEAD\n" + good + "\n", 2, "merge conflict"},
		"the other side":      {"colligo-lock 1\n" + good + "\n=======\n", 3, "merge conflict"},
		"no root":             {"colligo-lock 1\na size=1\n", 2, "blake3"},
		"no size":             {"colligo-lock 1\na blake3=" + root + "\n", 2, "size"},
		"short root":          {"colligo-lock 1\na blake3=abcd size=1\n", 2, "blake3"},
		"upper-case root":     {"colligo-lock 1\na blake3=" + strings.ToUpper(root) + " size=1\n", 2, "blake3"},
		"negative size":       {"colligo-lock 1\na blake3=" + root + " size=-1\n", 2, "size"},
		"reads in words":      {"colligo-lock 1\n" + good + " reads=many\n", 2, "reads"},
		"negative bases":      {"colligo-lock 1\n" + good + " bases=-4\n", 2, "bases"},
		"an empty value":      {"colligo-lock 1\n" + good + " release=\n", 2, "release"},
		"an unknown field":    {"colligo-lock 1\n" + good + " sha512=abc\n", 2, "sha512"},
		"a field twice":       {"colligo-lock 1\n" + good + " size=2\n", 2, "size"},
		"a word":              {"colligo-lock 1\n" + good + " word\n", 2, "word"},
		"a trailing space":    {"colligo-lock 1\n" + good + " \n", 2, "field"},
		"an unclosed quote":   {"colligo-lock 1\n\"a blake3=" + root + " size=1\n", 2, "quote"},
		"text after a quote":  {"colligo-lock 1\n\"a\"b blake3=" + root + " size=1\n", 2, "quote"},
		"a name twice":        {"colligo-lock 1\n" + good + "\n" + good + "\n", 3, "line 2"},
		"outside its folder":  {"colligo-lock 1\n../" + good + "\n", 2, "outside"},
		"an absolute name":    {"colligo-lock 1\n/" + good + "\n", 2, "absolute"},
		"a name in long form": {"colligo-lock 1\n./" + good + "\n", 2, "shortest form"},
		"no name":             {"colligo-lock 1\n\"\" blake3=" + root + " size=1\n", 2, "name"},
		"a line without end":  {"colligo-lock 1\n" + strings.Repeat("a", 1<<20) + "\n", 2, "longer"},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := Read(onDisk(t, c.content))
			var malformed *FormatError
			if !errors.As(err, &malformed) || malformed.Line != c.line || !strings.Contains(malformed.Reason, c.reason) || got != nil {
				t.Fatalf("%d entries, %v; want line %d to say %q", len(got), err, c.line, c.reason)
			}
		})
	}
	if _, err := Read(secret.NewName(filepath.Join(t.TempDir(), "gone.lock"))); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a lock that is not there: %v", err)
	}
	var malformed *FormatError
	if _, err := Read(secret.NewName(t.TempDir())); err == nil || errors.As(err, &malformed) {
		t.Errorf("a lock whose first line cannot be read: %v", err)
	}
	if got, err := Read(onDisk(t, "colligo-lock 1\n")); err != nil || len(got) != 0 {
		t.Errorf("a lock that pins nothing: %+v (%v)", got, err)
	}
}

func TestReplacingALockSaysWhatChangedAndNeverTakesAnotherFile(t *testing.T) {
	entry := func(name string, size int64) Entry {
		return Entry{Name: secret.NewName(name), BLAKE3: root, Size: size}
	}
	path := filepath.Join(t.TempDir(), FileName)
	name := secret.NewName(path)
	content := func() string {
		t.Helper()
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	for _, step := range []struct {
		entries []Entry
		want    Changes
	}{
		{[]Entry{entry("a", 1), entry("b", 1), entry("c", 1)}, Changes{New: true, Added: 3}},
		{[]Entry{entry("c", 1), entry("b", 1), entry("a", 1)}, Changes{}},
		{[]Entry{entry("a", 1), entry("b", 2), entry("d", 1), entry("e", 1)}, Changes{Added: 2, Removed: 1, Changed: 1}},
	} {
		held, _ := os.Stat(path)
		got, err := Replace(name, step.entries)
		if err != nil || got != step.want {
			t.Fatalf("%+v (%v), want %+v", got, err, step.want)
		}
		now, err := os.Stat(path)
		if err != nil || os.SameFile(held, now) != (got == Changes{}) {
			t.Fatalf("%+v, and the file on the disk is another one: %t (%v)", got, !os.SameFile(held, now), err)
		}
		var want bytes.Buffer
		if err := Write(&want, step.entries); err != nil || content() != want.String() {
			t.Fatalf("the lock holds\n%s(%v)", content(), err)
		}
	}
	if err := os.WriteFile(path, []byte("colligo-lock 1\n<<<<<<< HEAD\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := Replace(name, []Entry{entry("a", 1)}); err != nil || got != (Changes{New: true, Added: 1}) {
		t.Fatalf("a lock with a merge conflict is written again: %+v (%v)", got, err)
	}
	for _, other := range []string{"@SRR1\nACGT\n+\nIIII\n", "colligo-lock 2\na\n", ""} {
		if err := os.WriteFile(path, []byte(other), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := Replace(name, []Entry{entry("a", 1)}); err == nil || content() != other {
			t.Errorf("%q was replaced (%v)", other, err)
		}
	}
	if _, err := Replace(secret.NewName(filepath.Join(t.TempDir(), "gone", FileName)), []Entry{entry("a", 1)}); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a folder that is not there: %v", err)
	}
	if _, err := Replace(secret.NewName(t.TempDir()), []Entry{entry("a", 1)}); err == nil {
		t.Error("a folder was taken for a place where no lock is")
	}
	if _, err := Replace(name, []Entry{{Name: secret.NewName("a")}}); err == nil {
		t.Error("an entry that pins nothing was written")
	}
}
