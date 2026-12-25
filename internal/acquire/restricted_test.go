package acquire

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/internal/lockfile"
	"github.com/colligo-go/colligo/secret"
)

func TestRestrictedNamesArriveAsPublicOnesAndAreNotShown(t *testing.T) {
	arrived := func(dir secret.Name, named func(raw string) secret.Name) (ends []string, outputs string) {
		s := newStudy(t)
		s.pairedRun("SRR0000001", 20)
		s.singleRun("SRR0000002", 15)
		decl := s.declaration("PRJEB0001")
		for _, sample := range decl.Samples {
			for i, a := range sample.Artifacts {
				sample.Artifacts[i].Name = named(a.Name.String())
			}
		}
		res, err := Get(context.Background(), s.net, decl, Options{Dir: dir, FS: s.mem})
		if err != nil {
			t.Fatal(err)
		}
		ends = append(ends, fmt.Sprintf("exit %d, %d entries, %d excluded", res.ExitCode(false), len(res.Entries), len(res.Excluded)))
		for _, base := range []string{"SRR0000001_1.fastq.gz", "SRR0000001_2.fastq.gz", "SRR0000002.fastq.gz"} {
			data, there := s.file(base)
			ends = append(ends, fmt.Sprintf("%s there %t with %d bytes", base, there, len(data)))
		}
		for _, base := range []string{SamplesheetName, lockfile.FileName} {
			text, there := s.file(base)
			ends = append(ends, fmt.Sprintf("%s there %t with %d lines", base, there, strings.Count(text, "\n")))
			outputs += text
		}
		return ends, outputs
	}
	want, _ := arrived(secret.NewName("/study"), secret.NewName)
	if want[0] != "exit 0, 2 entries, 0 excluded" {
		t.Fatalf("public, it ends in %q", want)
	}
	folder := secret.RestrictedName("/study", "study-1")
	if got, _ := arrived(folder, secret.NewName); !slices.Equal(got, want) {
		t.Errorf("in a restricted folder it ends in\n%q\nand in a public one\n%q", got, want)
	}
	issued := 0
	got, outputs := arrived(folder, func(raw string) secret.Name {
		issued++
		return secret.RestrictedName(raw, fmt.Sprintf("file-%d", issued))
	})
	if !slices.Equal(got, want) {
		t.Errorf("with restricted names it ends in\n%q\nand with public ones\n%q", got, want)
	}
	if strings.Contains(outputs, "fastq.gz") || !strings.Contains(outputs, "file-3") {
		t.Errorf("the samplesheet and the lock show the names of restricted files:\n%s", outputs)
	}
}
