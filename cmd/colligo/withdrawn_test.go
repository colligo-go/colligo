package main

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/internal/verifier"
)

func TestCheckOfAStudyFailsTheFilesOfARunWithdrawnAfterTheDownload(t *testing.T) {
	server, net := enaStudy(t)
	dir := t.TempDir()
	if code, out, errs := get(t, net, "--dir", dir, "PRJEB0001"); code != verifier.ExitOK {
		t.Fatalf("exit %d\n%s\n%s", code, out, errs)
	}
	if code, out, _ := checkSource(t, net, "--source", "ena:PRJEB0001", dir); code != verifier.ExitOK {
		t.Fatalf("before: exit %d\n%s", code, out)
	}
	server.Withdraw("SRR0000001", "suppressed")

	for _, args := range [][]string{{dir}, {"--samplesheet", filepath.Join(dir, "samplesheet.csv")}} {
		code, out, errs := checkSource(t, net, append([]string{"--source", "ena:PRJEB0001", "--json"}, args...)...)
		if code != verifier.ExitIncomplete {
			t.Fatalf("exit %d\n%s\n%s", code, out, errs)
		}
		doc := decodeSource(t, out)
		if len(doc.Source.Runs) != 2 || doc.Source.Runs[1].Accession != "SRR0000001" || doc.Source.Runs[1].Status != "suppressed" {
			t.Fatalf("runs %+v", doc.Source.Runs)
		}
		if first := doc.Source.Runs[1].Assertions[0]; first.ID != "source_status" || first.Passed || first.Severity != "blocking" || first.Observed != "suppressed" {
			t.Fatalf("%+v", first)
		}
		for _, f := range doc.Files {
			if withdrawn := strings.Contains(f.Path, "SRR0000001"); withdrawn == (f.Status == "verified") {
				t.Errorf("%s is %s", f.Path, f.Status)
			}
		}
	}
}

func TestCheckOfAWithdrawnRunSaysItsStatus(t *testing.T) {
	server, net := enaStudy(t)
	dir := t.TempDir()
	if code, out, errs := get(t, net, "--dir", dir, "SRR0000001"); code != verifier.ExitOK {
		t.Fatalf("exit %d\n%s\n%s", code, out, errs)
	}
	server.Withdraw("SRR0000001", "suppressed")
	for _, source := range []string{"ena:SRR0000001", "ena"} {
		code, out, errs := checkSource(t, net, "--source", source, "--color", "never", dir)
		if code != verifier.ExitIncomplete {
			t.Fatalf("exit %d\n%s\n%s", code, out, errs)
		}
		for _, want := range []string{"ENA status suppressed", "source_status · blocking · M16", "source_run_failed"} {
			if !strings.Contains(out, want) {
				t.Errorf("report lacks %q:\n%s", want, out)
			}
		}
	}
}

func TestCheckSaysWhenItCouldNotLearnWhetherARunWasWithdrawn(t *testing.T) {
	server, net := enaStudy(t)
	dir := t.TempDir()
	if code, out, errs := get(t, net, "--dir", dir, "PRJEB0001"); code != verifier.ExitOK {
		t.Fatalf("exit %d\n%s\n%s", code, out, errs)
	}
	server.Withdraw("SRR0000001", "suppressed")
	server.ServeRunMembers(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) })
	code, out, errs := checkSource(t, net, "--source", "ena:PRJEB0001", "--color", "never", dir)
	if code != verifier.ExitOK || !strings.Contains(out, "source_accession_unlisted · advisory · M16") || !strings.Contains(out, "The source does not list SRR0000001: the archive may have withdrawn it, and could not be asked") {
		t.Fatalf("exit %d\n%s\n%s", code, out, errs)
	}
	code, out, errs = checkSource(t, net, "--source", "ena:SRR0000001", "--json", dir)
	if code != verifier.ExitFatal || out != "" || !strings.Contains(errs, "could not be asked") || !strings.Contains(errs, "nothing is verified") {
		t.Fatalf("exit %d\n%s\n%s", code, out, errs)
	}
}

func TestAnAccessionNoSourceKnowsIsStillAFailure(t *testing.T) {
	server, net := enaStudy(t)
	server.Withdraw("SRR0000002", "")
	dir := t.TempDir()
	put(t, dir, "SRR0000002.fastq", fastq("SRR0000002", 3))
	code, out, errs := checkSource(t, net, "--source", "ena:SRR0000002", dir)
	if code != verifier.ExitFatal || out != "" || !strings.Contains(errs, "no archive says that it withdrew the run") {
		t.Fatalf("exit %d\n%s\n%s", code, out, errs)
	}
	code, out, errs = get(t, net, "--dir", dir, "PRJEB0404")
	if code != verifier.ExitFatal || out != "" || !strings.Contains(errs, "the archive withdrew every run of it") || !strings.Contains(errs, "nothing was downloaded") {
		t.Fatalf("exit %d\n%s\n%s", code, out, errs)
	}
}

func TestGetOfAWithdrawnRunSaysItsStatusAndDownloadsNothing(t *testing.T) {
	server, net := enaStudy(t)
	server.Withdraw("SRR0000001", "suppressed")
	dir := t.TempDir()
	code, out, errs := get(t, net, "--dir", dir, "--color", "never", "SRR0000001")
	if code != verifier.ExitIncomplete || len(server.Requests()) != 0 {
		t.Fatalf("exit %d after %v\n%s\n%s", code, server.Requests(), out, errs)
	}
	for _, want := range []string{"colligo get SRR0000001: the source lists no FASTQ file to download", "marks run SRR0000001 as suppressed", "running colligo get again will not change that"} {
		if !strings.Contains(out, want) {
			t.Errorf("report lacks %q:\n%s", want, out)
		}
	}
	if left, err := os.ReadDir(dir); err != nil || len(left) != 0 {
		t.Errorf("left in the directory: %v, %v", left, err)
	}
}
