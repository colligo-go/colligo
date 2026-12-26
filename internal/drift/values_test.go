package drift

import (
	"slices"
	"testing"

	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
	"github.com/colligo-go/colligo/source"
)

func TestDiffValuesComparesTheRunsThatTheSourceSetsAside(t *testing.T) {
	before := source.Fetched{Samples: []model.Sample{{Accession: "ENCFF1"}}, SetAside: []model.Sample{{Accession: "ENCFF2", ReplacedBy: "ENCFF1"}, {Accession: "ENCFF3"}}}
	after := source.Fetched{SetAside: []model.Sample{{Accession: "ENCFF1"}, {Accession: "ENCFF2"}, {Accession: "ENCFF4"}}}
	want := []string{
		"run ENCFF1: it was taken, is now set aside",
		"run ENCFF2: the run in its place was ENCFF1, is now empty",
		"run ENCFF3: no longer returned",
		"run ENCFF4: newly returned",
	}
	if got := DiffValues(before, after); !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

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
