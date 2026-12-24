package adopt

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/colligo-go/colligo/internal/enafake"
	"github.com/colligo-go/colligo/secret"
)

func TestRestrictedNamesAreAdoptedAsPublicOnes(t *testing.T) {
	adopted := func(named func(raw string) secret.Name) (ends []string) {
		s := newStudy(t)
		var files, refused []File
		for _, f := range []struct {
			base, sample, run, mate string
			letter                  byte
		}{
			{"S1_1.fastq.gz", "S1", "SRR0000001", "/1\n", 'A'}, {"S1_2.fastq.gz", "S1", "SRR0000001", "/2\n", 'C'},
			{"S2_1.fastq.gz", "S2", "SRR0000002", "/1\n", 'A'}, {"S2_2.fastq.gz", "S2", "SRR0000003", "/2\n", 'C'},
		} {
			data := bytes.ReplaceAll(enafake.FASTQ(f.run, 20, 50, f.letter), []byte("/1\n"), []byte(f.mate))
			raw := s.write("from-a-disk/"+f.base, enafake.Gzip(t, data))
			files = append(files, File{Name: named(raw.String()), Sample: f.sample})
		}
		for _, base := range []string{"S3.fastq.gz.part", "S3.fastq.gz.colligo.json", ".colligo-mutex"} {
			refused = append(refused, File{Name: named(s.write(base, []byte("x")).String()), Sample: "S3"})
		}
		db := s.db
		s.db = named(s.db.String())
		for range 2 {
			for i, f := range s.adopt(files...).Files {
				ends = append(ends, fmt.Sprintf("file %d %s with %d checks failed", i, f.Outcome, len(f.Failed)))
			}
		}
		var why *RefusedError
		if _, err := s.try(t.Context(), refused...); !errors.As(err, &why) {
			t.Fatalf("got %v, want them refused", err)
		}
		for _, p := range why.Problems {
			ends = append(ends, p.Reason)
		}
		s.db = db
		return append(ends, s.text(`SELECT group_concat(path || ' ' || status || ' ' || pair_id || ' ' || blake3_root, ', ') FROM (SELECT * FROM files ORDER BY path)`))
	}
	want := adopted(secret.NewName)
	if !slices.Contains(want, "file 3 invalid with 1 checks failed") {
		t.Fatalf("%q: the mates of S2 hold other reads", want)
	}
	issued := 0
	got := adopted(func(raw string) secret.Name {
		issued++
		return secret.RestrictedName(raw, fmt.Sprintf("file-%d", issued))
	})
	if !slices.Equal(got, want) {
		t.Errorf("restricted, they end in\n%q\nand public\n%q", got, want)
	}
}
