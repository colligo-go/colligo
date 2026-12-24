package fetch

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/internal/enafake"
	"github.com/colligo-go/colligo/secret"
)

func TestAFetchIntoARestrictedFolderRecordsWhatItDoesInAPublicOne(t *testing.T) {
	fetched := func(s *study) (rows []fileRow, ends []string, shown string) {
		s.pairedAndSingle()
		s.ena.Declare("SRR0000001", "base_count", "5000")
		for range 2 {
			res, err := s.run(s.enaRequest("PRJEB0001"))
			if err != nil {
				t.Fatal(err)
			}
			ends = append(ends, fmt.Sprintf("exit %d", res.ExitCode(false)))
			for _, f := range res.Files {
				ends = append(ends, fmt.Sprintf("%s %s %t", f.Declared.Name, f.Status, f.Err != nil))
				shown += fmt.Sprintln(f.Name, f.Err)
			}
			s.reupload(single, enafake.Gzip(t, enafake.FASTQ("SRR0000002", 31, 70, 'T')))
		}
		for _, check := range s.openChecks(t) {
			ends = append(ends, strings.Join(strings.Fields(check)[:2], " "))
			shown += check
		}
		return s.rows(t), ends, shown
	}
	public, restricted := newStudy(t), newStudy(t)
	restricted.dir = secret.RestrictedName(restricted.root, "study-1")
	restricted.db = secret.RestrictedName(restricted.db.String(), "study-1-db")
	wantRows, wantEnds, _ := fetched(public)
	rows, ends, shown := fetched(restricted)
	if len(wantRows) != 4 || !slices.Contains(wantEnds, "SRR0000001_2.fastq.gz count_mismatch") || !slices.Contains(wantEnds, single+" superseded true") {
		t.Fatalf("%d files, which end in %q: the scenario lost a failure or the swap", len(wantRows), wantEnds)
	}
	if !slices.Equal(rows, wantRows) || !slices.Equal(ends, wantEnds) {
		t.Errorf("restricted, the study holds\n%+v\n%q\nand public\n%+v\n%q", rows, ends, wantRows, wantEnds)
	}
	if strings.Contains(shown, "ena/PRJEB0001") {
		t.Errorf("a restricted study shows where its files are:\n%s", shown)
	}
}
