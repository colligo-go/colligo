package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/internal/verifier"
)

func TestTheFilesOfAnArchiveAreComparedWithItsListWhereverTheyAre(t *testing.T) {
	dir, repo := t.TempDir(), t.TempDir()
	run, list := gsaRun(t, dir)
	held, err := os.ReadFile(list)
	if err != nil {
		t.Fatal(err)
	}
	away := put(t, repo, "md5sum.txt", held)
	t.Chdir(run)
	for name, args := range map[string][]string{
		"the folder of the study":     {"--md5sum", list, "--recursive", dir},
		"the files of the run":        {"--md5sum", list, "CRR900001_r1.fastq", "CRR900001_r2.fastq"},
		"a list kept in another root": {"--md5sum", away, "--root", dir, "."},
	} {
		code, out, errb := invoke(append([]string{"check"}, args...)...)
		if code != verifier.ExitOK || !strings.HasPrefix(out, "✓ VERIFIED  list: 2 files have the MD5 it gives  exit 0\n") || !strings.Contains(out, "1 other file of the list: not among the files given") {
			t.Errorf("%s: exit %d: %s%s", name, code, out, errb)
		}
	}
	if code, out, errb := invoke("check", "--md5sum", away, "."); code != verifier.ExitUsage || out != "" || !strings.Contains(errb, "the list names none of these files") {
		t.Errorf("the list is in another folder: exit %d: %s%s", code, out, errb)
	}
	if code, out, _ := invoke("check", "--md5sum", list); code != verifier.ExitFatal || !strings.Contains(out, "listed in list line 3") {
		t.Errorf("the list names a file that was not downloaded: exit %d: %s", code, out)
	}
}

func TestTheTwoReadsOfARunAreComparedAlthoughTheListIsRightAboutBoth(t *testing.T) {
	dir := t.TempDir()
	one, two := fastq("S", 20), mate2("S", 19)
	put(t, dir, "CRR900001_f1.fastq", one)
	put(t, dir, "CRR900001_r2.fastq", two)
	list := put(t, dir, "md5sum.txt", []byte(md5Line(one, "/CRA900001/CRR900001/CRR900001_f1.fastq")+md5Line(two, "/CRA900001/CRR900001/CRR900001_r2.fastq")))
	code, out, _ := invoke("check", "--md5sum", list)
	if code != verifier.ExitIncomplete || !strings.Contains(out, "✗ pair_count") || !strings.Contains(out, "✓ the MD5 of 2 files is the one that the list gives") {
		t.Fatalf("exit %d: %s", code, out)
	}
}

func TestTheReportSaysWhichFilesHaveNoLineAndHowManyLinesHaveNoFile(t *testing.T) {
	dir := t.TempDir()
	run, _ := gsaRun(t, dir)
	put(t, run, "extra.fa", []byte(cliFasta))
	list := put(t, dir, "md5sum.txt", []byte(md5Line(fastq("S", 20), "CRR900001/CRR900001_r1.fastq")+md5Line(nil, "a.sra")+md5Line(nil, "b.sra")))
	_, out, _ := invoke("check", "--md5sum", list, run)
	for _, want := range []string{
		"! VERIFIED  list: 1 file has the MD5 it gives, with gaps: see Not checked  exit 0\n",
		"the MD5 of 1 file is the one that the list gives\n",
		"the MD5 of CRR900001_r2.fastq, extra.fa: the list does not name them\n",
		"2 other files of the list: not among the files given to colligo\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}
	if strings.Contains(out, "files the list does not name: colligo does not look for them") {
		t.Errorf("the files without a line were named above:\n%s", out)
	}
}

func TestTheReportOfAListSaysToAProgramWhichFilesHaveNoLine(t *testing.T) {
	dir := t.TempDir()
	run, list := gsaRun(t, dir)
	put(t, run, "extra.fa", []byte(cliFasta))
	code, out, _ := invoke("check", "--json", "--md5sum", list, run)
	var report struct {
		SchemaVersion int `json:"schema_version"`
		Files         []struct {
			Assertions []struct {
				ID        string `json:"id"`
				Passed    bool   `json:"passed"`
				SkippedBy string `json:"skipped_by"`
			}
		}
	}
	if err := json.Unmarshal([]byte(out), &report); err != nil || code != verifier.ExitOK || report.SchemaVersion != verifier.SchemaVersion || len(report.Files) != 3 {
		t.Fatalf("exit %d, %v: %s", code, err, out)
	}
	for i, want := range []string{"", "", verifier.NotListed} {
		var found bool
		for _, a := range report.Files[i].Assertions {
			if a.ID == "checksum_mismatch" {
				found = true
				if a.SkippedBy != want || a.Passed != (want == "") {
					t.Errorf("file %d: %+v, want it skipped by %q", i, a, want)
				}
			}
		}
		if !found {
			t.Errorf("file %d says nothing of its MD5", i)
		}
	}
}

func TestAListOfMD5ThatCannotBeUsedEndsBeforeAnyFileIsRead(t *testing.T) {
	dir := t.TempDir()
	run, list := gsaRun(t, dir)
	edited := put(t, dir, "edited.txt", []byte("sample one\n"))
	for says, args := range map[string][]string{
		"--quick does not apply to --md5sum":            {"--md5sum", list, "--quick"},
		"--expected does not apply to --md5sum":         {"--md5sum", list, "--expected", "size=1"},
		"--md5sum and --lock cannot be combined":        {"--md5sum", list, "--lock", list},
		"--md5sum and --source cannot be combined":      {"--md5sum", list, "--source", "ena"},
		"--md5sum and --samplesheet cannot be combined": {"--md5sum", list, "--samplesheet", list},
		"edited.txt, line 1: it is not an MD5":          {"--md5sum", edited, run},
		"gone.txt does not exist":                       {"--md5sum", filepath.Join(dir, "gone.txt")},
		"--root says where the files of --lock or":      {"--root", dir, run},
	} {
		if code, out, errb := invoke(append([]string{"check"}, args...)...); code != verifier.ExitUsage || out != "" || !strings.Contains(errb, says) {
			t.Errorf("%v: exit %d, %q, %q", args, code, out, errb)
		}
	}
	if code, _, errb := invoke("validate", "--md5sum", list); code != verifier.ExitUsage || !strings.Contains(errb, "unknown flag --md5sum") {
		t.Errorf("exit %d: %s", code, errb)
	}
}
