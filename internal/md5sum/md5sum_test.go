package md5sum

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/secret"
)

const (
	one = "0123456789abcdef0123456789abcdef"
	two = "fedcba9876543210fedcba9876543210"
)

func folder(t *testing.T, files ...string) (dir string, root secret.Name) {
	t.Helper()
	dir = t.TempDir()
	for _, f := range files {
		path := filepath.Join(dir, filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir, secret.NewName(dir)
}

func inside(t *testing.T, dir string, entries []Entry) []string {
	t.Helper()
	var out []string
	for _, e := range entries {
		rel, err := filepath.Rel(dir, e.Name.String())
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, filepath.ToSlash(rel))
	}
	return out
}

func TestAListOfMd5sumNamesTheFilesOfItsFolder(t *testing.T) {
	dir, root := folder(t)
	entries, err := parse(strings.NewReader("\uFEFF# made by the lab\r\n"+
		one+"  a.fq.gz\r\n"+
		"\r\n"+
		strings.ToUpper(two)+" *./S1/b c.fq.gz\r\n"+
		one+"\ta.fq.gz\n"+
		two+"  ../other/d.bam"), root)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := inside(t, dir, entries), []string{"a.fq.gz", "S1/b c.fq.gz", "../other/d.bam"}; !slices.Equal(got, want) {
		t.Fatalf("%q, want %q", got, want)
	}
	for i, want := range []Entry{{Line: 2, MD5: one}, {Line: 4, MD5: two}, {Line: 6, MD5: two}} {
		if entries[i].Line != want.Line || entries[i].MD5 != want.MD5 {
			t.Errorf("entry %d is %+v, want line %d and %s", i, entries[i], want.Line, want.MD5)
		}
	}
}

func TestAPathOfTheServerIsFoundByTheLongestEndThatIsHere(t *testing.T) {
	list := secret.NewName(filepath.Join("testdata", "gsa_CRA021161.md5sum.txt"))
	for name, c := range map[string]struct {
		there []string
		want  []string
	}{
		"the folders of the archive": {
			[]string{"CRR1415354/CRR1415354_r1.fq.gz", "CRR1415354/CRR1415354_r2.fq.gz", "CRR1415354_r1.fq.gz"},
			[]string{"CRR1415354/CRR1415354_r1.fq.gz", "CRR1415354/CRR1415354_r2.fq.gz"},
		},
		"the folder of the study too": {
			[]string{"CRA021161/CRR1415354/CRR1415354_r1.fq.gz", "CRR1415354/CRR1415354_r1.fq.gz", "CRR1415354_r2.fq.gz"},
			[]string{"CRA021161/CRR1415354/CRR1415354_r1.fq.gz", "CRR1415354_r2.fq.gz"},
		},
		"one of the two files": {
			[]string{"CRR1415354_r1.fq.gz"},
			[]string{"CRR1415354_r1.fq.gz", "CRA021161/CRR1415354/CRR1415354_r2.fq.gz"},
		},
	} {
		dir, root := folder(t, c.there...)
		entries, err := Read(list, root)
		if err != nil {
			t.Fatal(err)
		}
		if got := inside(t, dir, entries); !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
		if entries[0].MD5 != "6b084f9a73642b05b11b290057c22e5f" {
			t.Errorf("%s: the MD5 of the first file is %s", name, entries[0].MD5)
		}
	}
}

func TestAPathOfThisDiskIsTheFileThere(t *testing.T) {
	dir, _ := folder(t, "run7/a.fq.gz")
	elsewhere, root := folder(t, "a.fq.gz")
	entries, err := parse(strings.NewReader(one+"  "+dir+"/run7/a.fq.gz\n"), root)
	if err != nil {
		t.Fatal(err)
	}
	if got := inside(t, dir, entries); !slices.Equal(got, []string{"run7/a.fq.gz"}) {
		t.Errorf("%q, and not the file of %s", got, elsewhere)
	}
}

func TestAListThatCannotBeUsedSaysTheLine(t *testing.T) {
	_, root := folder(t, "a.fq.gz")
	for name, c := range map[string]struct{ list, says string }{
		"a line of something else":    {one + "  a.fq.gz\nsample  a.fq.gz\n", "line 2: it is not an MD5"},
		"an MD5 without a file":       {one + "\n", "line 1: it is not an MD5"},
		"a list of SHA-256":           {one + two + "  a.fq.gz\n", "line 1: it is not an MD5, of 32 hexadecimal digits"},
		"two MD5 for one file":        {one + "  a.fq.gz\n" + one + "  b.fq.gz\n" + two + "  ./a.fq.gz\n", "is on line 1 too, with another MD5"},
		"two files under one name":    {one + "  /S1/a.fq.gz\n" + two + "  /S2/a.fq.gz\n", "is on line 1 too, with another MD5"},
		"no file":                     {"# nothing yet\n\n", "it names no file"},
		"nothing":                     {"", "it names no file"},
		"a data file given as a list": {one + "  a.fq.gz\n" + strings.Repeat("A", maxLine+1), "line 2: it is longer than the line of any list"},
	} {
		entries, err := parse(strings.NewReader(c.list), root)
		var bad *Error
		if entries != nil || !errors.As(err, &bad) || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v with %v, want %q", name, entries, err, c.says)
		}
	}
	if _, err := Read(secret.NewName(filepath.Join(t.TempDir(), "md5sum.txt")), root); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a list that is not there: %v", err)
	}
}

func TestTwoFilesOfOneNameThatAreNotHereAreStillTwo(t *testing.T) {
	dir, root := folder(t)
	entries, err := parse(strings.NewReader(one+"  /S1/a.fq.gz\n"+two+"  /S2/a.fq.gz\n"), root)
	if err != nil {
		t.Fatal(err)
	}
	if got := inside(t, dir, entries); !slices.Equal(got, []string{"S1/a.fq.gz", "S2/a.fq.gz"}) {
		t.Errorf("%q", got)
	}
}

func FuzzList(f *testing.F) {
	f.Add(one + "  a.fq.gz\n")
	f.Add("\uFEFF" + one + "\t/CRA1/CRR1/CRR1_r1.fq.gz\r\n#\n\n" + two + " *b")
	f.Add(one + "  /../..//\n")
	f.Fuzz(func(t *testing.T, list string) {
		entries, err := parse(strings.NewReader(list), secret.NewName("data"))
		if err != nil {
			var bad *Error
			if entries != nil || !errors.As(err, &bad) {
				t.Fatalf("%v with %v", entries, err)
			}
			return
		}
		lines := strings.Split(list, "\n")
		for _, e := range entries {
			if !strings.Contains(strings.ToLower(lines[e.Line-1]), e.MD5) || len(e.MD5) != 32 || e.Name.String() == "" {
				t.Fatalf("%+v is not what line %d says", e, e.Line)
			}
		}
	})
}
