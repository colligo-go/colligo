package fetch

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/internal/acquire"
	"github.com/colligo-go/colligo/internal/downloader"
	"github.com/colligo-go/colligo/internal/enafake"
	"github.com/colligo-go/colligo/internal/store"
	"github.com/colligo-go/colligo/secret"
)

func TestAFileTheSourceNamesUnsafelyIsNeitherRecordedNorWrittenAndKeepsTheStudyIncomplete(t *testing.T) {
	for problem, base := range map[string]string{
		"it leads out of the folder":  "..",
		"no disk holds a name of 256": strings.Repeat("x", 247) + ".fastq.gz",
	} {
		t.Run(problem, func(t *testing.T) {
			s := newStudy(t)
			s.pairedAndSingle()
			s.ena.AddRun("PRJEB0001", "SRR0000003", "SINGLE", enafake.File{Base: base, Data: enafake.Gzip(t, enafake.FASTQ("SRR0000003", 4, 50, 'G'))})
			res, err := s.run(s.enaRequest("PRJEB0001"))
			if err != nil {
				t.Fatal(err)
			}
			if res.Complete || res.ExitCode(false) != 3 {
				t.Fatalf("complete %v, exit %d: a file the source declares and nobody downloaded leaves the study incomplete", res.Complete, res.ExitCode(false))
			}
			var named *acquire.NameError
			found := false
			for _, f := range res.Files {
				if errors.As(f.Err, &named) && named.Run == "SRR0000003" {
					found = true
				}
			}
			if !found {
				t.Fatalf("no file names the unsafe name: %+v", res.Files)
			}
			var rows, expected int
			if err := s.query(`SELECT (SELECT count(*) FROM files), (SELECT expected_file_count FROM experiments)`).Scan(&rows, &expected); err != nil {
				t.Fatal(err)
			}
			if rows != 3 || expected != 4 {
				t.Fatalf("%d rows for %d files declared: the unsafe name must have no row, and still count as declared", rows, expected)
			}
			entries, err := os.ReadDir(filepath.Join(s.root, "ena"))
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 1 || entries[0].Name() != "PRJEB0001" {
				t.Fatalf("the source directory holds %v: nothing may be written beside the experiment", entries)
			}
		})
	}
}

func TestAnExperimentDirectoryThatCannotBeMadeIsADiskErrorBeforeAnyDownload(t *testing.T) {
	s := newStudy(t)
	s.pairedAndSingle()
	if err := os.WriteFile(filepath.Join(s.root, "ena"), []byte("not a directory"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := s.run(s.enaRequest("PRJEB0001"))
	var disk *downloader.DiskError
	if !errors.As(err, &disk) || disk.Op != "mkdir" {
		t.Fatalf("got %v, want a DiskError of mkdir", err)
	}
	if len(res.Files) != 0 || len(s.ena.Requests()) != 0 {
		t.Fatalf("%d files, %d file requests: nothing may be downloaded without its directory", len(res.Files), len(s.ena.Requests()))
	}
}

func TestACancelledFetchStopsBeforeRecordingTheSource(t *testing.T) {
	s := newStudy(t)
	s.pairedAndSingle()
	_, run := s.open()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := Fetch(ctx, run, s.net, s.enaRequest("PRJEB0001"), Options{Root: secret.NewName(s.root), Jobs: 2})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, want context.Canceled", err)
	}
	if err := run.End(4); err != nil {
		t.Fatal(err)
	}
	var sources int
	if err := s.query(`SELECT count(*) FROM sources`).Scan(&sources); err != nil || sources != 0 {
		t.Fatalf("%d sources (%v): a cancelled fetch records nothing it did not read", sources, err)
	}
}

func TestASwapWithoutAReplacementSaysOnlyWhatChanged(t *testing.T) {
	e := &SwappedError{Name: secret.NewName("/s/ena/PRJ1/a.fastq.gz"), Changes: []store.Change{{Field: "md5", Declared: "bb", Recorded: ""}}}
	msg := e.Error()
	if !strings.Contains(msg, "md5 bb (it declared none when the file was downloaded)") || strings.Contains(msg, "superseded") || strings.Contains(msg, "goes to") {
		t.Fatalf("message %q", msg)
	}
	e.Replacement = secret.NewName("/s/ena/PRJ1/0123abcd/a.fastq.gz")
	if msg := e.Error(); !strings.Contains(msg, "now superseded") || !strings.Contains(msg, "0123abcd") {
		t.Fatalf("message %q", msg)
	}
}
