package drift

import (
	"slices"
	"testing"

	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
	"github.com/colligo-go/colligo/source"
)

func TestDiffValuesComparesEachFileOfARunWithItself(t *testing.T) {
	restricted := func(raw string) secret.Name { return secret.RestrictedName(raw, "file-1") }
	for class, named := range map[string]func(string) secret.Name{"public": secret.NewName, "restricted": restricted} {
		run := func(md5s map[string]string) source.Fetched {
			s := model.Sample{Accession: "ERR1"}
			for _, base := range []string{"a.fastq.gz", "b.fastq.gz", "c.fastq.gz"} {
				if md5, listed := md5s[base]; listed {
					s.Artifacts = append(s.Artifacts, model.Artifact{Name: named(base), MD5: md5})
				}
			}
			return source.Fetched{Samples: []model.Sample{s}}
		}
		got := DiffValues(run(map[string]string{"a.fastq.gz": "aa", "b.fastq.gz": "bb"}), run(map[string]string{"b.fastq.gz": "b2", "c.fastq.gz": "cc"}))
		want := []string{
			"run ERR1: file " + named("a.fastq.gz").String() + " no longer listed",
			"run ERR1: md5 of " + named("b.fastq.gz").String() + " was bb, is now b2",
			"run ERR1: file " + named("c.fastq.gz").String() + " newly listed",
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: got %q, want %q", class, got, want)
		}
	}
}
