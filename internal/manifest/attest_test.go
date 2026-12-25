package manifest

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"math/rand"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/colligo-go/colligo/internal/facts"
	"github.com/colligo-go/colligo/internal/lockfile"
	"github.com/colligo-go/colligo/internal/verifier"
	"github.com/colligo-go/colligo/secret"
)

type collection struct {
	t        *testing.T
	root     string
	manifest string
	held     Manifest
}

const (
	oneGroup  = "raw/one group.bin"
	manyGroup = "raw/many.bin"
)

func collected(t *testing.T) *collection {
	t.Helper()
	c := &collection{t: t, root: t.TempDir(), manifest: filepath.Join(t.TempDir(), "study.json")}
	c.held = New("demo", time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC))
	rng := rand.New(rand.NewSource(1))
	for _, f := range []struct {
		name string
		size int
	}{{"empty.bin", 0}, {oneGroup, 5000}, {"raw/whole.bin", facts.GroupSize}, {manyGroup, 4*facts.GroupSize + 7}} {
		data := make([]byte, f.size)
		rng.Read(data)
		path := c.path(f.name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
		c.hold(f.name)
	}
	c.write()
	return c
}

func (c *collection) path(name string) string { return filepath.Join(c.root, filepath.FromSlash(name)) }

func (c *collection) hold(name string) {
	c.t.Helper()
	res, err := verifier.Tree(context.Background(), secret.NewName(c.path(name)), nil)
	if err != nil {
		c.t.Fatal(err)
	}
	outboard, err := SaveOutboard(secret.NewName(c.manifest), res.Root, res.Size, res.Groups)
	if err != nil {
		c.t.Fatal(err)
	}
	c.held.Files = append(c.held.Files, File{ID: name, Name: secret.NewName(name), Size: &res.Size, GroupSize: facts.GroupSize, BLAKE3Root: res.RootHex(), Outboard: outboard, CustodyState: "verified"})
}

func (c *collection) write() {
	c.t.Helper()
	if err := c.held.Write(secret.NewName(c.manifest)); err != nil {
		c.t.Fatal(err)
	}
}

func (c *collection) attest() Attestation {
	c.t.Helper()
	a, err := Attest(context.Background(), secret.NewName(c.manifest), secret.NewName(c.root), AttestOptions{Jobs: 2})
	if err != nil {
		c.t.Fatal(err)
	}
	return a
}

func (c *collection) flip(name string, offset int64) {
	c.t.Helper()
	f, err := os.OpenFile(c.path(name), os.O_RDWR, 0)
	if err != nil {
		c.t.Fatal(err)
	}
	defer f.Close()
	b := make([]byte, 1)
	if _, err := f.ReadAt(b, offset); err != nil {
		c.t.Fatal(err)
	}
	b[0] ^= 1
	if _, err := f.WriteAt(b, offset); err != nil {
		c.t.Fatal(err)
	}
}

func (a Attestation) of(name string) Attested {
	return a.Files[slices.IndexFunc(a.Files, func(f Attested) bool { return f.File.Name.String() == name })]
}

func TestACollectionConformsToItsOwnManifest(t *testing.T) {
	c := collected(t)
	a := c.attest()
	if a.ExitCode() != verifier.ExitOK || a.Counts()[Conforming] != 4 || len(a.Files) != 4 || a.Manifest.StudyID != "demo" {
		t.Fatalf("exit %d, %+v", a.ExitCode(), a.Files)
	}
	if want := int64(5000 + 5*facts.GroupSize + 7); a.Read != want || a.Elapsed <= 0 {
		t.Fatalf("%d bytes read, want %d", a.Read, want)
	}
	if one, many := a.of(oneGroup).File, a.of(manyGroup).File; one.Outboard != "" || many.Outboard != "study.json.outboard/"+many.BLAKE3Root+".obao13" {
		t.Fatalf("outboards %q and %q", one.Outboard, many.Outboard)
	}
}

func TestADamagedByteIsNamedByItsGroup(t *testing.T) {
	c := collected(t)
	last := int64(4*facts.GroupSize + 6)
	for _, k := range []struct {
		name    string
		offsets []int64
		groups  []int
		says    string
	}{
		{manyGroup, []int64{0}, []int{0}, "group 0 of 5 differs"},
		{manyGroup, []int64{facts.GroupSize - 1}, []int{0}, "group 0 of 5 differs"},
		{manyGroup, []int64{facts.GroupSize}, []int{1}, "group 1 of 5 differs"},
		{manyGroup, []int64{3*facts.GroupSize + 99}, []int{3}, "group 3 of 5 differs"},
		{manyGroup, []int64{last}, []int{4}, "group 4 of 5 differs"},
		{manyGroup, []int64{last, 2 * facts.GroupSize, 9}, []int{0, 2, 4}, "groups 0, 2 and 4 of 5 differ"},
		{oneGroup, []int64{4999}, []int{0}, "group 0 of 1 differs"},
	} {
		for _, at := range k.offsets {
			c.flip(k.name, at)
		}
		a := c.attest()
		if got := a.of(k.name); got.State != Diverging || !slices.Equal(got.Groups, k.groups) || got.Reason != k.says {
			t.Errorf("%s changed at %v: %s %v %q", k.name, k.offsets, got.State, got.Groups, got.Reason)
		}
		if a.Counts()[Conforming] != 3 || a.ExitCode() != verifier.ExitIncomplete {
			t.Errorf("exit %d, %v", a.ExitCode(), a.Counts())
		}
		for _, at := range k.offsets {
			c.flip(k.name, at)
		}
	}
	if a := c.attest(); a.ExitCode() != verifier.ExitOK {
		t.Fatalf("the bytes are back and %+v", a.Files)
	}
}

func TestAnAttestationSaysWhyAFileDoesNotConform(t *testing.T) {
	outboard := func(c *collection) string {
		return filepath.Join(filepath.Dir(c.manifest), c.held.Files[3].Outboard)
	}
	for name, k := range map[string]struct {
		change func(t *testing.T, c *collection)
		file   string
		state  State
		says   string
		read   int64
	}{
		"gone": {func(t *testing.T, c *collection) { must(t, os.Remove(c.path(oneGroup))) }, oneGroup, Missing, "no file has this name", 5*facts.GroupSize + 7},
		"longer": {func(t *testing.T, c *collection) { must(t, os.Truncate(c.path(oneGroup), 5001)) }, oneGroup, SizeDivergent,
			"it has 5001 bytes, and the manifest gives it 5000; it was not read", 5*facts.GroupSize + 7},
		"shorter": {func(t *testing.T, c *collection) { must(t, os.Truncate(c.path(manyGroup), facts.GroupSize)) }, manyGroup, SizeDivergent,
			"and the manifest gives it", 5000 + facts.GroupSize},
		"a folder": {func(t *testing.T, c *collection) {
			must(t, errors.Join(os.Remove(c.path(oneGroup)), os.Mkdir(c.path(oneGroup), 0o755)))
		}, oneGroup, Unreadable, "it is not a regular file", 5*facts.GroupSize + 7},
		"not readable": {func(t *testing.T, c *collection) {
			if os.Getuid() == 0 {
				t.Skip("root reads every file")
			}
			must(t, os.Chmod(c.path(oneGroup), 0))
		}, oneGroup, Unreadable, "permission denied", 5*facts.GroupSize + 7},
		"a folder that is a file": {func(t *testing.T, c *collection) {
			must(t, errors.Join(os.RemoveAll(filepath.Join(c.root, "raw")), os.WriteFile(filepath.Join(c.root, "raw"), nil, 0o644)))
		}, oneGroup, Unreadable, "not a directory", 0},
		"never read": {func(t *testing.T, c *collection) {
			c.held.Files[1] = File{ID: oneGroup, Name: secret.NewName(oneGroup), GroupSize: facts.GroupSize, CustodyState: "unverified"}
			c.write()
		}, oneGroup, NotAttestable, "the study never read it (unverified)", 5*facts.GroupSize + 7},
		"without its outboard": {func(t *testing.T, c *collection) { c.flip(manyGroup, 0); must(t, os.Remove(outboard(c))) }, manyGroup, Diverging,
			"its content is another one, and the manifest cannot tell where: ", 5000 + 5*facts.GroupSize + 7},
		"with a changed outboard": {func(t *testing.T, c *collection) {
			c.flip(manyGroup, 0)
			must(t, os.Truncate(outboard(c), 100))
		}, manyGroup, Diverging, "cannot tell where: the outboard is not of a file of", 5000 + 5*facts.GroupSize + 7},
		"with no outboard named": {func(t *testing.T, c *collection) {
			c.flip(manyGroup, 0)
			c.held.Files[3].Outboard = ""
			c.write()
		}, manyGroup, Diverging, "it has no outboard for this file", 5000 + 5*facts.GroupSize + 7},
	} {
		t.Run(name, func(t *testing.T) {
			c := collected(t)
			k.change(t, c)
			a := c.attest()
			got := a.of(k.file)
			if got.State != k.state || !strings.Contains(got.Reason, k.says) || len(got.Groups) != 0 || a.ExitCode() != verifier.ExitIncomplete || a.Read != k.read {
				t.Fatalf("exit %d, %s %q %v, %d bytes read, want %d", a.ExitCode(), got.State, got.Reason, got.Groups, a.Read, k.read)
			}
		})
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestAnAttestationThatIsInterruptedIsNoAnswer(t *testing.T) {
	c := collected(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if a, err := Attest(ctx, secret.NewName(c.manifest), secret.NewName(c.root), AttestOptions{}); !errors.Is(err, context.Canceled) || len(a.Files) != 0 {
		t.Fatalf("%+v (%v)", a, err)
	}
	c.held.Files = []File{}
	c.write()
	if a := c.attest(); a.ExitCode() != verifier.ExitIncomplete {
		t.Fatalf("exit %d: a manifest without a file attests nothing", a.ExitCode())
	}
}

func TestAttestReadsAsManyFilesAtOnceAsItIsTold(t *testing.T) {
	c := collected(t)
	for jobs, patience := range map[int]time.Duration{1: 300 * time.Millisecond, 2: 10 * time.Second} {
		var reading atomic.Int32
		var first, second sync.Once
		met := make(chan struct{})
		progress := verifier.NewProgress(func(done, _ int64) {
			if done == 0 {
				return
			}
			if reading.Add(1) > 1 {
				second.Do(func() { close(met) })
			}
			first.Do(func() {
				select {
				case <-met:
				case <-time.After(patience):
				}
			})
			reading.Add(-1)
		})
		if _, err := Attest(context.Background(), secret.NewName(c.manifest), secret.NewName(c.root), AttestOptions{Jobs: jobs, Progress: progress}); err != nil {
			t.Fatal(err)
		}
		together := false
		select {
		case <-met:
			together = true
		default:
		}
		if together != (jobs > 1) {
			t.Errorf("--jobs %d: two files read at once: %t", jobs, together)
		}
	}
}

func TestAManifestThatCannotBeUsedSaysWhy(t *testing.T) {
	root := strings.Repeat("ab", 32)
	file := func(fields string) string {
		return `{"schema_version":1,"study_id":"demo","files":[` + fields + `]}`
	}
	good := `{"name":"a","size":1,"group_size":8388608,"blake3_root":"` + root + `"}`
	for name, k := range map[string]struct{ text, says string }{
		"no JSON":                    {"not JSON", "invalid character"},
		"cut":                        {file(good)[:40], "it was cut"},
		"empty":                      {"", "it was cut"},
		"more than JSON":             {file(good) + "x", "something follows"},
		"two manifests":              {file(good) + "\n" + file(good), "something follows"},
		"another document":           {`{"schema_version":1,"files":[]}`, "no schema_version, study_id or files"},
		"no version":                 {`{"study_id":"demo","files":[]}`, "no schema_version, study_id or files"},
		"no files":                   {`{"schema_version":1,"study_id":"demo"}`, "no schema_version, study_id or files"},
		"a newer version":            {`{"schema_version":2,"study_id":"demo","files":[]}`, "it is of version 2, and this colligo reads version 1"},
		"redacted":                   {`{"schema_version":1,"study_id":"demo","redacted":true,"files":[]}`, "it is redacted"},
		"no name":                    {file(`{"size":1}`), "the name of the file is empty"},
		"an absolute name":           {file(`{"name":"/etc/passwd"}`), "/etc/passwd: the name is absolute"},
		"a name outside":             {file(`{"name":"../a"}`), "the name leads outside"},
		"a name in long form":        {file(`{"name":"b/../a"}`), "shortest form"},
		"a name twice":               {file(good + "," + good), "a is there twice"},
		"a short root":               {file(strings.Replace(good, root, "ab", 1)), "is not the 64 hexadecimal digits"},
		"a long root":                {file(strings.Replace(good, root, root+root, 1)), "is not the 64 hexadecimal digits"},
		"no size":                    {file(strings.Replace(good, `"size":1,`, "", 1)), "it has no size"},
		"a negative size":            {file(strings.Replace(good, `"size":1,`, `"size":-1,`, 1)), "it has no size"},
		"other groups":               {file(strings.Replace(good, "8388608", "1024", 1)), "its groups have 1024 bytes"},
		"an outboard outside":        {file(strings.Replace(good, `"size"`, `"outboard":"../x","size"`, 1)), "its outboard: the name leads outside"},
		"an address that is not one": {file(strings.Replace(good, `"size"`, `"url":"http://[","size"`, 1)), "the url of a is not one"},
	} {
		path := filepath.Join(t.TempDir(), "m.json")
		must(t, os.WriteFile(path, []byte(k.text), 0o644))
		_, err := Read(secret.NewName(path))
		var malformed *FormatError
		if !errors.As(err, &malformed) || !strings.Contains(err.Error(), "the manifest cannot be used: ") || !strings.Contains(err.Error(), k.says) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := Read(secret.NewName(filepath.Join(t.TempDir(), "gone.json"))); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a manifest that is not there: %v", err)
	}
	var malformed *FormatError
	if _, err := Read(secret.NewName(t.TempDir())); err == nil || errors.As(err, &malformed) {
		t.Errorf("a manifest that cannot be read: %v", err)
	}
}

func TestAManifestLargerThanTheLimitIsNotReadToItsEnd(t *testing.T) {
	text := `{"schema_version":1,"study_id":"demo","files":[]}`
	size := int64(len(text))
	if _, err := read(strings.NewReader(text), size); err != nil {
		t.Errorf("a manifest of the largest size: %v", err)
	}
	for name, k := range map[string]struct {
		text  string
		limit int64
	}{
		"inside the document": {strings.Replace(text, "demo", "demonstration", 1), size},
		"right after its end": {text, size},
		"far after its end":   {text, 8 << 10},
	} {
		rest := strings.NewReader(k.text + strings.Repeat(" ", 64<<10))
		_, err := read(rest, k.limit)
		var malformed *FormatError
		if !errors.As(err, &malformed) || !strings.Contains(err.Error(), "it is larger than") {
			t.Errorf("%s: %v", name, err)
		}
		if took := int64(len(k.text)+64<<10) - int64(rest.Len()); took > k.limit+1 {
			t.Errorf("%s: %d bytes were read, and the limit is %d", name, took, k.limit)
		}
	}
}

func TestAManifestThatNobodyCouldReadIsNotWritten(t *testing.T) {
	m := New("demo", time.Now())
	whole, err := m.encode(MaxBytes)
	must(t, err)
	if _, err := m.encode(len(whole)); err != nil {
		t.Errorf("a manifest of the largest size: %v", err)
	}
	if _, err := m.encode(len(whole) - 1); err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Errorf("a manifest one byte larger than any reader takes: %v", err)
	}
}

func TestADataFileGivenAsTheManifestIsNotReadToItsEnd(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sample.fastq")
	must(t, os.WriteFile(path, []byte("@r1\n"), 0o644))
	must(t, os.Truncate(path, 64<<20))
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	_, err := Read(secret.NewName(path))
	runtime.ReadMemStats(&after)
	var malformed *FormatError
	if !errors.As(err, &malformed) {
		t.Errorf("a FASTQ given as the manifest: %v", err)
	}
	if took := after.TotalAlloc - before.TotalAlloc; took > 1<<20 {
		t.Errorf("refusing it took %d bytes of memory", took)
	}
}

func TestAManifestIsReadAsItWasWritten(t *testing.T) {
	c := collected(t)
	reads, bases := int64(3), int64(9)
	f := &c.held.Files[1]
	f.Source, f.Experiment, f.Sample, f.Format, f.MD5, f.SHA256 = "ena", "PRJEB1", "SRR1", "fastq/gzip", strings.Repeat("1", 32), strings.Repeat("2", 64)
	f.Reads, f.Bases, f.LastVerifiedAt = &reads, &bases, "2026-12-24T09:00:00.000Z"
	var err error
	if f.URL, err = secret.NewEndpoint("https://ftp.sra.ebi.ac.uk/vol1/SRR1.fastq.gz"); err != nil {
		t.Fatal(err)
	}
	c.held.References = []Reference{{ID: f.ID, Kind: "gtf", Assembly: "GRCh38", Release: "GENCODE 44", ReleaseConfidence: "confirmed"}}
	c.held.LeftOut = []LeftOut{{Experiment: "PRJEB1", Run: "SRR2", Reason: "suppressed"}, {Experiment: "PRJEB1", File: secret.NewName("SRR1_2.fastq.gz"), Reason: "no longer declared"}}
	c.write()
	got, err := Read(secret.NewName(c.manifest))
	if err != nil {
		t.Fatal(err)
	}
	want, back := mustJSON(t, c.held), mustJSON(t, got)
	if want != back {
		t.Fatalf("written\n%s\nread\n%s", want, back)
	}
	for _, field := range []string{`"schema_version":1`, `"study_id":"demo"`, `"classification":"public"`, `"redacted":false`, `"created_at":"2026-12-24T09:00:00Z"`, `"git_sha":`, `"derived":[]`, `"url":"https://ftp.sra.ebi.ac.uk/vol1/SRR1.fastq.gz"`, `"custody_state":"verified"`,
		`"left_out":[{"experiment":"PRJEB1","run":"SRR2","reason":"suppressed"},{"experiment":"PRJEB1","file":"SRR1_2.fastq.gz","reason":"no longer declared"}]`} {
		if !strings.Contains(want, field) {
			t.Errorf("the manifest has no %s: %s", field, want)
		}
	}
	if strings.Count(want, `"url"`) != 1 {
		t.Errorf("a file without an address has one: %s", want)
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestAManifestReplacesOnlyAManifest(t *testing.T) {
	c := collected(t)
	c.write()
	for name, text := range map[string]string{"notes": "the notes of a person\n", "a report": `{"schema_version":1,"files":[{"path":"a"}],"exit_code":0}`} {
		must(t, os.WriteFile(c.manifest, []byte(text), 0o644))
		var misplaced *lockfile.PlaceError
		if err := c.held.Write(secret.NewName(c.manifest)); !errors.As(err, &misplaced) || !strings.Contains(err.Error(), "study.json is there and was not replaced") {
			t.Errorf("%s: %v", name, err)
		}
		if held, err := os.ReadFile(c.manifest); err != nil || string(held) != text {
			t.Errorf("%s became %q (%v)", name, held, err)
		}
	}
	must(t, os.Remove(c.manifest))
	c.held.Files[1].Name = secret.NewName("caf\xe9.bin")
	var misplaced *lockfile.PlaceError
	if err := c.held.Write(secret.NewName(c.manifest)); !errors.As(err, &misplaced) || !strings.Contains(err.Error(), "not UTF-8") {
		t.Errorf("a name JSON cannot hold: %v", err)
	}
	if _, err := os.Stat(c.manifest); !os.IsNotExist(err) {
		t.Error("a refused manifest was written")
	}
	c.held.Files[1].Name = secret.NewName(oneGroup)
	if err := c.held.Write(secret.NewName(filepath.Join(c.root, "gone", "m.json"))); err == nil || errors.As(err, &misplaced) {
		t.Errorf("a manifest in a folder that is not there: %v", err)
	}
}

func TestAnOutboardIsWrittenOnceAndRepaired(t *testing.T) {
	c := collected(t)
	path := filepath.Join(filepath.Dir(c.manifest), c.held.Files[3].Outboard)
	before, err := os.Stat(path)
	must(t, err)
	time.Sleep(5 * time.Millisecond)
	c.hold(manyGroup)
	if after, err := os.Stat(path); err != nil || !after.ModTime().Equal(before.ModTime()) {
		t.Fatalf("an outboard that was right was written again (%v)", err)
	}
	must(t, os.Truncate(path, before.Size()-1))
	c.hold(manyGroup)
	if after, err := os.Stat(path); err != nil || after.Size() != before.Size() {
		t.Fatalf("a cut outboard stayed (%v)", err)
	}
	must(t, os.WriteFile(filepath.Join(c.root, "file"), nil, 0o644))
	root := [32]byte{1}
	if _, err := SaveOutboard(secret.NewName(filepath.Join(c.root, "file", "m.json")), root, 1, make([][32]byte, 2)); err == nil || !strings.Contains(err.Error(), "m.json.outboard") {
		t.Fatalf("an outboard below a file: %v", err)
	}
}
