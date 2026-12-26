package format

import (
	"regexp"
	"strings"

	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/secret"
)

var (
	pairSuffix   = regexp.MustCompile(`^(.*?)(_R|\.R|_|\.)([12])(_\d{3})?$`)
	gsaMate      = regexp.MustCompile(`^(CRR[0-9]+)_(?:f1|r[12])$`)
	runAccession = regexp.MustCompile(`^(?:[CDES]RR[0-9]+|ENCFF[0-9]{3}[A-Z]{3})$`)
)

func splitMate(name secret.Name) (match []string, extensions string) {
	base := baseOf(name)
	lower := strings.ToLower(base)
	end := len(base)
	for _, ext := range []string{".gz", ".bgz"} {
		if strings.HasSuffix(lower[:end], ext) {
			end -= len(ext)
		}
	}
	for _, ext := range []string{".fastq", ".fq"} {
		if strings.HasSuffix(lower[:end], ext) {
			end -= len(ext)
			break
		}
	}
	stem, extensions := base[:end], base[end:]
	if m := gsaMate.FindStringSubmatch(stem); m != nil {
		return []string{stem, m[1], "_r", stem[len(stem)-1:], ""}, extensions
	}
	m := pairSuffix.FindStringSubmatch(stem)
	if m == nil || m[1] == "" {
		return nil, ""
	}
	return m, extensions
}

// PairKey returns the name both mates of a pair share, with # for the digit
// that tells them apart, and which mate name says it is.
func PairKey(name secret.Name) (stem secret.Name, mate int, ok bool) {
	m, _ := splitMate(name)
	if m == nil {
		return secret.Name{}, 0, false
	}
	mate = int(m[3][0] - '0')
	return name.Dir().Join(secret.NewName(m[1] + m[2] + "#" + m[4])), mate, true
}

// SaysMate reports whether name states which mate it holds, as _R1 and the
// names of the archives do. A bare _1 or .1 also numbers replicates.
func SaysMate(name secret.Name) bool {
	m, _ := splitMate(name)
	return m != nil && (strings.HasSuffix(m[2], "R") || runAccession.MatchString(m[1]))
}

// RunKey is the key of what a file name has before its first dot, underscore
// or hyphen, where the archives write the run.
func RunKey(name secret.Name) fsaccess.Key {
	base := baseOf(name)
	if end := strings.IndexAny(base, "._-"); end >= 0 {
		base = base[:end]
	}
	return fsaccess.KeyOf(secret.NewName(base).Raw)
}

// MateName returns the base name, without the directory, that the other mate
// would have: _R2 for _R1, _r2 for the _f1 of the GSA, and so on. ok is false
// when name carries no mate suffix.
func MateName(name secret.Name) (mate secret.Name, ok bool) {
	m, extensions := splitMate(name)
	if m == nil {
		return secret.Name{}, false
	}
	mark, other := m[2], "1"
	switch {
	case m[3] == "1":
		other = "2"
	case gsaMate.MatchString(m[0]):
		mark = "_f"
	}
	return name.Dir().Join(secret.NewName(m[1] + mark + other + m[4] + extensions)).Base(), true
}
