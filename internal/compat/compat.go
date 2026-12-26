// Package compat compares the coordinate systems of files: the names of their
// sequences and, where a format has them, the lengths. It is pure: the bytes
// arrive through a reader, and it never opens a file.
package compat

import (
	"strings"

	"github.com/colligo-go/colligo/internal/format"
	"github.com/colligo-go/colligo/internal/identity"
)

// UnknownLength is the length of a sequence that its file only names.
const UnknownLength = -1

type Sequence struct {
	Label  string `json:"name"`
	Length int64  `json:"length"`
}

// System is the coordinate system of one file, its sequences in file order.
// HeaderOnly says that the rest of the file was not read.
type System struct {
	Format     string
	Sequences  []Sequence
	HeaderOnly bool
}

func (s System) isReference() bool {
	return s.Format == format.ContentFasta || s.Format == FormatIndex
}

func (s System) labels() []string {
	out := make([]string, len(s.Sequences))
	for i, q := range s.Sequences {
		out[i] = q.Label
	}
	return out
}

// Convention is how the file names its chromosomes: ucsc, ensembl, mixed or
// unknown.
func (s System) Convention() string { return format.Convention(s.labels()) }

// Digest is the one of sorted_name_length_pairs. It is empty when the file does
// not give every length, or a name is not UTF-8.
func (s System) Digest() string {
	lengths := make([]int64, len(s.Sequences))
	for i, q := range s.Sequences {
		if q.Length == UnknownLength {
			return ""
		}
		lengths[i] = q.Length
	}
	digest, err := identity.CoordinateDigest(s.labels(), lengths)
	if err != nil {
		return ""
	}
	return digest
}

// Reference is the index of the system that the others are compared with: the
// first FASTA or index, or else the first one.
func Reference(systems []System) int {
	for i, s := range systems {
		if s.isReference() {
			return i
		}
	}
	return 0
}

const (
	RelationSame     = "same"
	RelationSubset   = "subset"
	RelationSuperset = "superset"
	RelationOverlap  = "overlap"
	RelationDisjoint = "disjoint"
)

// Conflict is a sequence that both files name and that has another length in
// each, as chr1 has in GRCh37 and in GRCh38.
type Conflict struct {
	Label     string `json:"name"`
	Length    int64  `json:"length"`
	Reference int64  `json:"reference_length"`
}

// Comparison is how a file stands to the reference. Relation is over the names.
// Unmeasured counts the names in common of which one file gives no length, and
// Renamed the ones that would match under the other convention.
type Comparison struct {
	Compatible      bool       `json:"compatible"`
	Relation        string     `json:"relation"`
	Common          int        `json:"common"`
	Unmeasured      int        `json:"unmeasured"`
	Conflicts       []Conflict `json:"length_conflicts"`
	OnlyInFile      []string   `json:"only_in_file"`
	OnlyInReference []string   `json:"only_in_reference"`
	Renamed         int        `json:"renamed"`
	OrderDiffers    bool       `json:"order_differs"`
}

// Compare says whether a file can be used with a reference. One that holds data
// may name fewer sequences than a FASTA, and never one that the FASTA lacks;
// between two files of one kind, either may be the smaller.
func Compare(reference, file System) Comparison {
	c := Comparison{Conflicts: []Conflict{}, OnlyInFile: []string{}, OnlyInReference: []string{}}
	at := make(map[string]int, len(reference.Sequences))
	for i, q := range reference.Sequences {
		at[q.Label] = i
	}
	shared := make([]bool, len(reference.Sequences))
	previous := -1
	for _, q := range file.Sequences {
		i, ok := at[q.Label]
		if !ok {
			c.OnlyInFile = append(c.OnlyInFile, q.Label)
			if other, ok := at[renamed(q.Label)]; ok && agree(q.Length, reference.Sequences[other].Length) {
				c.Renamed++
			}
			continue
		}
		c.Common++
		shared[i] = true
		c.OrderDiffers = c.OrderDiffers || i < previous
		previous = i
		length := reference.Sequences[i].Length
		switch {
		case q.Length == UnknownLength || length == UnknownLength:
			c.Unmeasured++
		case q.Length != length:
			c.Conflicts = append(c.Conflicts, Conflict{Label: q.Label, Length: q.Length, Reference: length})
		}
	}
	for i, q := range reference.Sequences {
		if !shared[i] {
			c.OnlyInReference = append(c.OnlyInReference, q.Label)
		}
	}
	c.Relation = relationOf(c)
	fits := c.Relation == RelationSame || c.Relation == RelationSubset ||
		(c.Relation == RelationSuperset && reference.isReference() == file.isReference())
	c.Compatible = fits && len(c.Conflicts) == 0
	return c
}

func relationOf(c Comparison) string {
	switch {
	case c.Common == 0:
		return RelationDisjoint
	case len(c.OnlyInFile) == 0 && len(c.OnlyInReference) == 0:
		return RelationSame
	case len(c.OnlyInFile) == 0:
		return RelationSubset
	case len(c.OnlyInReference) == 0:
		return RelationSuperset
	}
	return RelationOverlap
}

func agree(a, b int64) bool { return a == b || a == UnknownLength || b == UnknownLength }

func renamed(label string) string {
	switch label {
	case "chrM":
		return "MT"
	case "MT":
		return "chrM"
	}
	if bare, ok := strings.CutPrefix(label, "chr"); ok {
		return bare
	}
	return "chr" + label
}
