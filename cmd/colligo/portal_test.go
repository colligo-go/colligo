package main

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/colligo-go/colligo/internal/enafake"
	"github.com/colligo-go/colligo/internal/encodefake"
	"github.com/colligo-go/colligo/internal/verifier"
	"github.com/colligo-go/colligo/source/encode"
	"github.com/colligo-go/colligo/transport"
)

func portalStudy(t *testing.T) (*encodefake.Server, transport.Transport) {
	t.Helper()
	portal := encodefake.New(t)
	portal.Put(
		encodefake.File{Experiment: "ENCSR000AAA", Accession: "ENCFF001AAA", End: "1", Mate: "ENCFF002AAA", Data: enafake.Gzip(t, enafake.FASTQ("ENCFF001AAA", 30, 50, 'A'))},
		encodefake.File{Experiment: "ENCSR000AAA", Accession: "ENCFF002AAA", End: "2", Mate: "ENCFF001AAA", Data: enafake.Gzip(t, enafake.FASTQ("ENCFF001AAA", 30, 50, 'C'))},
		encodefake.File{Experiment: "ENCSR000AAA", Accession: "ENCFF003AAA", Data: enafake.Gzip(t, enafake.FASTQ("ENCFF003AAA", 12, 70, 'G'))},
		encodefake.File{Experiment: "ENCSR000AAA", Accession: "ENCFF004AAA", Status: "archived", Data: enafake.Gzip(t, enafake.FASTQ("ENCFF004AAA", 9, 70, 'T'))})
	net, err := transport.New(encode.New().Hosts(),
		transport.WithHTTPClient(portal.HTTPClient()),
		transport.WithDefaultRate(1000),
		transport.WithMaxAttempts(1),
		transport.WithJitter(func(time.Duration) time.Duration { return 0 }),
	)
	if err != nil {
		t.Fatal(err)
	}
	return portal, net
}

func TestGetTakesAnExperimentOfENCODEAndCheckComparesItLater(t *testing.T) {
	portal, net := portalStudy(t)
	dir := t.TempDir()
	code, out, errs := get(t, net, "--dir", dir, "--color", "never", "--debug", "ENCSR000AAA")
	if code != verifier.ExitOK || !strings.Contains(out, "colligo get ENCSR000AAA: 3 of 3 files done\n") {
		t.Fatalf("exit %d\n%s\n%s", code, out, errs)
	}
	if asked := portal.Requests(); len(asked) != 3 || slices.Contains(asked, "encode-public ENCFF004AAA") {
		t.Errorf("asked for %q", asked)
	}
	sheet, err := os.ReadFile(filepath.Join(dir, "samplesheet.csv"))
	if err != nil {
		t.Fatal(err)
	}
	const want = "sample,fastq_1,fastq_2,strandedness\nENCFF001AAA,ENCFF001AAA_1.fastq.gz,ENCFF001AAA_2.fastq.gz,auto\nENCFF003AAA,ENCFF003AAA.fastq.gz,,auto\n"
	if got := strings.ReplaceAll(string(sheet), dir+string(filepath.Separator), ""); got != want {
		t.Errorf("the samplesheet is\n%s", sheet)
	}
	said := out + errs
	for _, source := range []string{"encode:ENCSR000AAA", "https://www.encodeproject.org/experiments/ENCSR000AAA/"} {
		code, out, errs = checkSource(t, net, "--source", source, "--color", "never", "--debug", dir)
		if code != verifier.ExitOK {
			t.Fatalf("exit %d\n%s\n%s", code, out, errs)
		}
		for _, want := range []string{"ENCODE lists 2 runs as public", "source_runs_set_aside · advisory · M6", "1 archived (ENCFF004AAA)"} {
			if !strings.Contains(out, want) {
				t.Errorf("%s: the report lacks %q:\n%s", source, want, out)
			}
		}
		said += out + errs
	}
	portal.Change("ENCFF002AAA", func(f *encodefake.File) { f.Status = "revoked" })
	code, out, errs = checkSource(t, net, "--source", "encode:ENCSR000AAA", "--color", "never", "--samplesheet", filepath.Join(dir, "samplesheet.csv"))
	if code != verifier.ExitIncomplete {
		t.Fatalf("exit %d\n%s\n%s", code, out, errs)
	}
	for _, want := range []string{"ENCODE status revoked", "source_status · blocking · M16", "✗ invalid (its run failed)"} {
		if !strings.Contains(out, want) {
			t.Errorf("the report lacks %q:\n%s", want, out)
		}
	}
	if !strings.Contains(said, "https://www.encodeproject.org/files/ENCFF002AAA/") || strings.Contains(said+out+errs, encodefake.Signature) {
		t.Errorf("the log has no address of a download, or shows the signature of one:\n%s", said)
	}
	if err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		if bytes.Contains(data, []byte(encodefake.Signature)) {
			t.Errorf("%s holds the signature of an address", path)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func TestFilesThatCameFromThePortalByHandAreCheckedUnderItsNames(t *testing.T) {
	_, net := portalStudy(t)
	dir := t.TempDir()
	put := func(base string, data []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, base), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	put("ENCFF001AAA.fastq.gz", enafake.Gzip(t, enafake.FASTQ("ENCFF001AAA", 30, 50, 'A')))
	put("ENCFF002AAA.fastq.gz", enafake.Gzip(t, enafake.FASTQ("ENCFF001AAA", 30, 50, 'C')))
	put("ENCFF003AAA.fastq", enafake.FASTQ("ENCFF003AAA", 12, 70, 'G'))
	if code, out, errs := checkSource(t, net, "--source", "encode:ENCSR000AAA", "--color", "never", dir); code != verifier.ExitOK || !strings.Contains(out, "the mates among 2 files agree") || !strings.Contains(out, "1 extracted file") {
		t.Fatalf("exit %d\n%s\n%s", code, out, errs)
	}
	put("ENCFF003AAA.fastq", enafake.FASTQ("ENCFF003AAA", 7, 70, 'G'))
	code, out, _ := checkSource(t, net, "--source", "encode:ENCSR000AAA", "--color", "never", dir)
	if code != verifier.ExitIncomplete || !strings.Contains(out, "count_mismatch · blocking · M15") || !strings.Contains(out, "The content has 7 reads over the 1 file(s) of run ENCFF003AAA, but 12 were expected.") {
		t.Errorf("a file cut short: exit %d\n%s", code, out)
	}
}

func TestANumberThatIsNoExperimentIsRefusedWithTheOneToGive(t *testing.T) {
	portal, net := portalStudy(t)
	const ofAFile = "the accession is the one of a file: ask for its experiment, the ENCSR number that the page of the file names"
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "ENCFF003AAA.fastq"), enafake.FASTQ("ENCFF003AAA", 12, 70, 'G'), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, given := range []string{"ENCFF003AAA", "https://www.encodeproject.org/files/ENCFF003AAA/"} {
		if code, out, errs := get(t, net, "--dir", dir, given); code != verifier.ExitUsage || errs != "colligo get: \"ENCFF003AAA\": "+ofAFile+"\n" {
			t.Errorf("get %s: exit %d\n%s%s", given, code, out, errs)
		}
	}
	if code, out, errs := checkSource(t, net, "--source", "encode:ENCFF003AAA", dir); code != verifier.ExitUsage || errs != "colligo check --source: \"ENCFF003AAA\": "+ofAFile+"\n" {
		t.Errorf("check: exit %d\n%s%s", code, out, errs)
	}
	for _, number := range []string{"ENCFF001AAA", "ENCFF002AAA", "ENCFF003AAA", "ENCFF004AAA"} {
		portal.Change(number, func(f *encodefake.File) { f.Status = "revoked" })
	}
	const none = "accession ENCSR000AAA not found: the source lists only runs that a study does not take: 3 revoked (ENCFF001AAA, ENCFF003AAA, ENCFF004AAA)\nnothing was downloaded\n"
	if code, out, errs := get(t, net, "--dir", dir, "encode:ENCSR000AAA"); code != verifier.ExitFatal || !strings.HasSuffix(errs, none) || len(portal.Requests()) != 0 {
		t.Errorf("an experiment that was revoked: exit %d, asked for %q\n%s%s", code, portal.Requests(), out, errs)
	}
}
