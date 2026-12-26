package compat

import (
	"slices"
	"testing"

	"github.com/colligo-go/colligo/internal/format"
)

func system(label string, sequences ...Sequence) System {
	return System{Format: label, Sequences: sequences}
}

func named(label string, names ...string) System {
	s := System{Format: label}
	for _, n := range names {
		s.Sequences = append(s.Sequences, Sequence{n, UnknownLength})
	}
	return s
}

func TestAFileFitsAReferenceOnlyWithTheSameNamesAndLengths(t *testing.T) {
	genome := system(format.ContentFasta, Sequence{"chr1", 100}, Sequence{"chr2", 50}, Sequence{"chrM", 16})
	cases := map[string]struct {
		file       System
		compatible bool
		relation   string
		conflicts  int
		renamed    int
	}{
		"the same":                      {system(FormatVCF, genome.Sequences...), true, RelationSame, 0, 0},
		"fewer sequences":               {system(format.ContentBAM, Sequence{"chr2", 50}), true, RelationSubset, 0, 0},
		"an annotation":                 {named(format.ContentGTF, "chr1", "chrM"), true, RelationSubset, 0, 0},
		"another assembly":              {system(format.ContentBAM, Sequence{"chr1", 101}, Sequence{"chr2", 50}), false, RelationSubset, 1, 0},
		"names of Ensembl":              {system(FormatVCF, Sequence{"1", 100}, Sequence{"2", 50}, Sequence{"MT", 16}), false, RelationDisjoint, 0, 3},
		"names of Ensembl, other build": {system(FormatVCF, Sequence{"1", 101}, Sequence{"2", 51}), false, RelationDisjoint, 0, 0},
		"annotation of Ensembl":         {named(format.ContentGTF, "1", "2"), false, RelationDisjoint, 0, 2},
		"data on a missing sequence":    {named(FormatBED, "chr1", "chr2", "chrM", "chrEBV"), false, RelationSuperset, 0, 0},
		"some of each":                  {named(FormatBED, "chr1", "chrEBV"), false, RelationOverlap, 0, 0},
		"a larger FASTA":                {system(format.ContentFasta, append(slices.Clone(genome.Sequences), Sequence{"chrEBV", 9})...), true, RelationSuperset, 0, 0},
		"a larger index":                {system(FormatIndex, append(slices.Clone(genome.Sequences), Sequence{"chrEBV", 9})...), true, RelationSuperset, 0, 0},
	}
	for name, c := range cases {
		got := Compare(genome, c.file)
		if got.Compatible != c.compatible || got.Relation != c.relation || len(got.Conflicts) != c.conflicts || got.Renamed != c.renamed {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

func TestADifferenceIsListedByNameAndLength(t *testing.T) {
	genome := system(format.ContentFasta, Sequence{"chr1", 100}, Sequence{"chr2", 50}, Sequence{"chr3", 7})
	got := Compare(genome, system(format.ContentBAM, Sequence{"chr2", 51}, Sequence{"chr1", 100}, Sequence{"chrEBV", 9}))
	if !slices.Equal(got.Conflicts, []Conflict{{"chr2", 51, 50}}) || !slices.Equal(got.OnlyInFile, []string{"chrEBV"}) || !slices.Equal(got.OnlyInReference, []string{"chr3"}) || got.Common != 2 || !got.OrderDiffers {
		t.Errorf("%+v", got)
	}
	same := Compare(genome, genome)
	if same.OrderDiffers || same.Unmeasured != 0 {
		t.Errorf("a file against itself: %+v", same)
	}
	if got := Compare(genome, named(format.ContentGTF, "chr1", "chr2")); got.Unmeasured != 2 {
		t.Errorf("an annotation gives no length: %+v", got)
	}
}

func TestTheReferenceIsTheFirstFastaOrIndexAndElseTheFirstFile(t *testing.T) {
	bam, vcf := system(format.ContentBAM), system(FormatVCF)
	for want, systems := range [][]System{
		{bam, vcf},
		{bam, system(FormatIndex), system(format.ContentFasta)},
		{bam, vcf, system(format.ContentFasta)},
	} {
		if got := Reference(systems); got != want {
			t.Errorf("reference %d, want %d", got, want)
		}
	}
}

func TestTheDigestNeedsEveryLengthAndIgnoresTheOrder(t *testing.T) {
	a := system(FormatVCF, Sequence{"chrX", 8}, Sequence{"chr1", 4}, Sequence{"chr2", 4})
	b := system(format.ContentBAM, Sequence{"chr1", 4}, Sequence{"chr2", 4}, Sequence{"chrX", 8})
	if a.Digest() != "zjM1Ie9m0zFbqsAnZ6jAJSXuFpKTr40J" || a.Digest() != b.Digest() {
		t.Errorf("digests %q and %q", a.Digest(), b.Digest())
	}
	a.Sequences[1].Length = UnknownLength
	if a.Digest() != "" {
		t.Errorf("digest %q of a file without every length", a.Digest())
	}
}
