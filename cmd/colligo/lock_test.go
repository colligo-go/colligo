package main

import (
	"bytes"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/internal/identity"
	"github.com/colligo-go/colligo/internal/verifier"
)

func pin(table identity.Table, args ...string) (int, string, string) {
	var out, errb bytes.Buffer
	code := runLock(args, &out, &errb, table)
	return code, out.String(), errb.String()
}

func release(label string, data []byte) identity.Checksum {
	sum := md5.Sum(data)
	return identity.Checksum{Label: label, Asset: "annotation.gtf", MD5: hex.EncodeToString(sum[:])}
}

func lines(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
}

func TestTradingOneReleaseForAnotherChangesOneLineOfTheLock(t *testing.T) {
	dir := t.TempDir()
	old := []byte(cliGencodeHeader + "chr1" + cliGencodeGene)
	next := bytes.ReplaceAll(old, []byte("DDX11L2"), []byte("DDX11L1"))
	table := identity.Table{Checksums: []identity.Checksum{release("GENCODE human 44", old), release("GENCODE human 45", next)}}
	put(t, dir, "a_1.fastq.gz", gz(fastq("S", 20)))
	put(t, dir, "a_2.fastq.gz", gz(mate2("S", 20)))
	put(t, dir, "annotation.gtf", old)
	put(t, dir, "aligned.bam", []byte(smallBAM))
	lock := filepath.Join(dir, "colligo.lock")
	paths := []string{"--out", lock, dir, filepath.Join(dir, "aligned.bam")}

	code, out, errb := pin(table, paths...)
	before := lines(t, lock)
	if code != verifier.ExitOK || !strings.Contains(out, "wrote "+lock+": 4 files\n") || len(before) != 5 {
		t.Fatalf("exit %d: %s%s%v", code, out, errb, before)
	}
	for i, want := range []string{"colligo-lock 1", "a_1.fastq.gz blake3=", "a_2.fastq.gz blake3=", "aligned.bam blake3=", "annotation.gtf blake3="} {
		if !strings.HasPrefix(before[i], want) {
			t.Errorf("line %d is %q, want %q", i+1, before[i], want)
		}
	}
	if !strings.HasSuffix(before[1], " format=fastq/gzip reads=20 bases=200") || !strings.HasSuffix(before[4], " format=gtf release=gencode-44") {
		t.Errorf("the lock says %q and %q", before[1], before[4])
	}
	if code, out, _ = pin(table, paths...); code != verifier.ExitOK || !strings.Contains(out, "already pins 4 files: nothing changed\n") {
		t.Fatalf("exit %d: %s", code, out)
	}

	put(t, dir, "annotation.gtf", next)
	if code, out, _ = invoke("check", "--lock", lock); code != verifier.ExitFatal || !strings.Contains(out, "lock_mismatch") {
		t.Fatalf("the other release is still taken for the pinned one: exit %d\n%s", code, out)
	}
	if code, out, _ = pin(table, paths...); code != verifier.ExitOK || !strings.Contains(out, ": 4 files (0 added, 1 changed, 0 no longer there)\n") {
		t.Fatalf("exit %d: %s", code, out)
	}
	after := lines(t, lock)
	for i := range before {
		if (before[i] != after[i]) != (i == 4) {
			t.Errorf("line %d went from %q to %q", i+1, before[i], after[i])
		}
	}
	if !strings.HasSuffix(after[4], " release=gencode-45") {
		t.Errorf("the lock says %q", after[4])
	}
}

func TestALockPinsOnlyWhatPasses(t *testing.T) {
	dir := t.TempDir()
	good := put(t, dir, "good.fastq", fastq("S", 10))
	cut := put(t, dir, "cut.fastq", fastq("S", 10)[:100])
	lock := filepath.Join(dir, "colligo.lock")
	code, _, errb := pin(identity.Table{}, "--out", lock, good, cut)
	if _, err := os.Stat(lock); code != verifier.ExitIncomplete || !os.IsNotExist(err) || !strings.Contains(errb, "was not written") {
		t.Fatalf("exit %d, %v: %s", code, err, errb)
	}
	code, out, _ := pin(identity.Table{}, "--permissive", "--out", lock, good, cut)
	if got := lines(t, lock); code != verifier.ExitOK || len(got) != 2 || !strings.HasPrefix(got[1], "good.fastq ") || !strings.Contains(out, "cut.fastq") {
		t.Fatalf("exit %d: %v\n%s", code, got, out)
	}
	before := lines(t, lock)
	if code, _, errb = pin(identity.Table{}, "--permissive", "--out", lock, cut); !strings.Contains(errb, "was not written") || strings.Join(lines(t, lock), "\n") != strings.Join(before, "\n") {
		t.Fatalf("exit %d: a lock with no file in it replaced the one there: %s", code, errb)
	}
	if code, _, errb = pin(identity.Table{}, "--permissive", "--out", lock, good, filepath.Join(dir, "gone.fastq")); code != verifier.ExitFatal {
		t.Fatalf("exit %d: %s", code, errb)
	}
}

func TestALockIsRefusedBeforeAnyFileIsRead(t *testing.T) {
	dir, elsewhere := t.TempDir(), t.TempDir()
	good := put(t, dir, "good.fastq", fastq("S", 10))
	notes := put(t, dir, "notes.txt", []byte("the notes of a person\n"))
	newer := put(t, dir, "newer.lock", []byte("colligo-lock 9\n"))
	for name, c := range map[string]struct {
		args []string
		says string
	}{
		"nothing to pin":            {nil, "give the files to pin"},
		"a file of someone":         {[]string{"--out", notes, good}, "notes.txt is there and was not replaced"},
		"a lock of a newer colligo": {[]string{"--out", newer, good}, "newer.lock is there and was not replaced"},
		"a file outside the root":   {[]string{"--out", filepath.Join(elsewhere, "colligo.lock"), good}, "is outside " + elsewhere},
		"a list that is not there":  {[]string{"--files-from", filepath.Join(dir, "gone.txt")}, "gone.txt"},
		"a flag that is not there":  {[]string{"--rot", dir, good}, "did you mean --root?"},
		"a colour that is not":      {[]string{"--color", "blue", good}, "--color"},
	} {
		code, out, errb := pin(identity.Table{}, c.args...)
		if code != verifier.ExitUsage || out != "" || !strings.Contains(errb, c.says) {
			t.Errorf("%s: exit %d, %q, %q", name, code, out, errb)
		}
	}
	if got := lines(t, notes); len(got) != 1 || got[0] != "the notes of a person" {
		t.Errorf("the notes became %q", got)
	}
	if _, err := os.Stat(filepath.Join(elsewhere, "colligo.lock")); !os.IsNotExist(err) {
		t.Error("a refused lock was written")
	}
}

func TestALockCanBeKeptAwayFromTheData(t *testing.T) {
	data, repo := t.TempDir(), t.TempDir()
	if err := os.Mkdir(filepath.Join(data, "run 7"), 0o755); err != nil {
		t.Fatal(err)
	}
	put(t, data, "run 7/a.fastq", fastq("S", 10))
	lock := filepath.Join(repo, "colligo.lock")
	if code, out, errb := pin(identity.Table{}, "--root", data, "--out", lock, "--recursive", data); code != verifier.ExitOK {
		t.Fatalf("exit %d: %s%s", code, out, errb)
	}
	if got := lines(t, lock); !strings.HasPrefix(got[1], `"run 7/a.fastq" blake3=`) {
		t.Fatalf("%q", got)
	}
	if code, out, _ := invoke("check", "--lock", lock, "--root", data); code != verifier.ExitOK || !strings.Contains(out, "lock: 1 file is the one it pins") {
		t.Errorf("exit %d: %s", code, out)
	}
	if code, _, _ := invoke("check", "--lock", lock); code != verifier.ExitFatal {
		t.Errorf("exit %d: the files are not beside the lock", code)
	}
}

func TestTheLockOfAFolderDoesNotPinItself(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, "a.fastq", fastq("S", 10))
	t.Chdir(dir)
	for range 2 {
		if code, out, errb := pin(identity.Table{}, "a.fastq", "colligo.lock"); code != verifier.ExitOK && code != verifier.ExitUsage {
			t.Fatalf("exit %d: %s%s", code, out, errb)
		}
		if code, out, errb := pin(identity.Table{}, "."); code != verifier.ExitOK {
			t.Fatalf("exit %d: %s%s", code, out, errb)
		}
	}
	if got := lines(t, "colligo.lock"); len(got) != 2 || !strings.HasPrefix(got[1], "a.fastq ") {
		t.Fatalf("%q", got)
	}
}

func TestTheReportOfALockCanBeReadByAProgram(t *testing.T) {
	dir := t.TempDir()
	good := put(t, dir, "good.fastq", fastq("S", 10))
	lock := filepath.Join(dir, "colligo.lock")
	code, out, errb := pin(identity.Table{}, "--json", "--out", lock, good)
	if !json.Valid([]byte(out)) || code != verifier.ExitOK || !strings.Contains(errb, "wrote "+lock) {
		t.Fatalf("exit %d: %q, %q", code, out, errb)
	}
	if code, out, errb = pin(identity.Table{}, "--quiet", "--out", lock, good); code != verifier.ExitOK || strings.Contains(out+errb, "already pins") {
		t.Fatalf("exit %d: %q, %q", code, out, errb)
	}
	if code, out, _ = invoke("check", "--json", "--lock", lock); code != verifier.ExitOK || !json.Valid([]byte(out)) {
		t.Fatalf("exit %d: %q", code, out)
	}
}

func TestALockCheckFailsClosed(t *testing.T) {
	dir := t.TempDir()
	lock := put(t, dir, "colligo.lock", []byte("colligo-lock 1\n"))
	broken := put(t, dir, "broken.lock", []byte("colligo-lock 1\n<<<<<<< HEAD\n"))
	for says, args := range map[string][]string{
		"--permissive does not apply to --lock":   {"--lock", lock, "--permissive"},
		"--quick does not apply to --lock":        {"--lock", lock, "--quick"},
		"--expected does not apply to --lock":     {"--lock", lock, "--expected", "size=1"},
		"--format does not apply to --lock":       {"--lock", lock, "--format", "fastq"},
		"--lock and --source cannot be combined":  {"--lock", lock, "--source", "ena"},
		"the lock lists the files; no other path": {"--lock", lock, "a.fastq"},
		"--lock or --md5sum are, and neither was": {"--root", dir, "a.fastq"},
		"colligo.lock line 2: a merge conflict":   {"--lock", broken},
		"gone.lock does not exist":                {"--lock", filepath.Join(dir, "gone.lock")},
	} {
		if code, out, errb := invoke(append([]string{"check"}, args...)...); code != verifier.ExitUsage || out != "" || !strings.Contains(errb, says) {
			t.Errorf("%v: exit %d, %q, %q", args, code, out, errb)
		}
	}
	if code, _, errb := invoke("validate", "--lock", lock); code != verifier.ExitUsage || !strings.Contains(errb, "unknown flag --lock") {
		t.Errorf("exit %d: %s", code, errb)
	}
}

func TestALockHoldsAGenomeToItsSequences(t *testing.T) {
	dir := t.TempDir()
	genome := put(t, dir, "genome.fa", []byte(">chr1\nACGT\n>chr2\nGGCC\n"))
	lock := filepath.Join(dir, "colligo.lock")
	if code, out, errb := invoke("lock", "--out", lock, genome); code != verifier.ExitOK {
		t.Fatalf("exit %d: %s%s", code, out, errb)
	}
	if code, out, errb := invoke("check", "--lock", lock); code != verifier.ExitOK || !strings.Contains(out, "what the lock says of 1 file is what the content says") {
		t.Fatalf("exit %d: %s%s", code, out, errb)
	}
	line := lines(t, lock)[1]
	put(t, dir, "colligo.lock", []byte("colligo-lock 1\n"+line+" release=gencode-99\n"))
	if code, out, errb := invoke("check", "--lock", lock); code != verifier.ExitOK || !strings.Contains(out, "is the one it pins, with gaps: see Not checked") || !strings.Contains(out, "release of 1 file: the lock says it") {
		t.Fatalf("exit %d for what this colligo cannot derive: %s%s", code, out, errb)
	}
	put(t, dir, "colligo.lock", []byte("colligo-lock 1\n"+line[:strings.Index(line, " seqcol=")]+" seqcol=another\n"))
	if code, out, _ := invoke("check", "--lock", lock); code != verifier.ExitIncomplete || !strings.Contains(out, "seqcol=another") {
		t.Fatalf("exit %d for sequences that are not the ones of the lock: %s", code, out)
	}
}

func TestTheLockOfAStudyIsTheOneOfItsFiles(t *testing.T) {
	dir := t.TempDir()
	conf := put(t, dir, "colligo.toml", []byte("[study]\ndb = \"study.db\"\n\n[sources.ega]\nclassification = \"public\"\n"))
	files := []string{
		put(t, dir, "s_1.fastq.gz", gz(fastq("S", 30))),
		put(t, dir, "s_2.fastq.gz", gz(mate2("S", 30))),
		put(t, dir, "annotation.gtf", []byte(cliGencodeHeader+"chr1"+cliGencodeGene)),
		put(t, dir, "aligned.bam", []byte(smallBAM)),
	}
	if code, out, errb := invoke(append([]string{"adopt", "--config", conf, "--source", "ega", "--experiment", "EGAD1", "--sample", "S1"}, files...)...); code != verifier.ExitOK {
		t.Fatalf("exit %d: %s%s", code, out, errb)
	}
	ofFiles, ofStudy := filepath.Join(dir, "files.lock"), filepath.Join(dir, "study.lock")
	if code, out, errb := invoke(append([]string{"lock", "--out", ofFiles}, files...)...); code != verifier.ExitOK {
		t.Fatalf("exit %d: %s%s", code, out, errb)
	}
	if code, out, errb := invoke("lock", "--config", conf, "--out", ofStudy); code != verifier.ExitOK {
		t.Fatalf("exit %d: %s%s", code, out, errb)
	}
	want, got := lines(t, ofFiles), lines(t, ofStudy)
	if len(want) != 5 || !slices.Equal(got, want) {
		t.Fatalf("the study pins\n%s\nand its files\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if code, out, errb := invoke("check", "--lock", ofStudy); code != verifier.ExitOK {
		t.Fatalf("exit %d: %s%s", code, out, errb)
	}
}

func TestOnlyAStudySendsLockToTheDatabase(t *testing.T) {
	for args, want := range map[string]bool{
		"a.fastq":                      false,
		"--out x.lock a.fastq":         false,
		"config db":                    false,
		"--config colligo.toml":        true,
		"-config=colligo.toml a.fastq": true,
		"--db=study.db":                true,
		"--permissive --db study.db":   true,
	} {
		if got := givesStudy(strings.Fields(args)); got != want {
			t.Errorf("%q: %v, want %v", args, got, want)
		}
	}
}
