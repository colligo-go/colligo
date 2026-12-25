//go:build unix

package fetch

import (
	"io/fs"
	"path/filepath"
	"testing"

	"github.com/colligo-go/colligo/secret"
)

func TestAllThatAFetchWritesInARestrictedStudyIsForItsOwnerAlone(t *testing.T) {
	s := newStudy(t)
	s.dir, s.db = secret.RestrictedName(s.root, "study-1"), secret.RestrictedName(s.db.String(), "study-1-db")
	s.pairedAndSingle()
	if res, err := s.run(s.enaRequest("PRJEB0001")); err != nil || !res.Complete {
		t.Fatalf("complete %v (%v)", res.Complete, err)
	}
	seen := map[string]bool{}
	err := filepath.WalkDir(s.root, func(path string, e fs.DirEntry, err error) error {
		if err != nil || path == s.root {
			return err
		}
		info, err := e.Info()
		if err != nil {
			return err
		}
		if mode := info.Mode().Perm(); mode&0o077 != 0 {
			t.Errorf("others may use %s, of mode %04o", path, mode)
		}
		seen[e.Name()] = true
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"study.db", "study.db-wal", "ena", "PRJEB0001", single} {
		if !seen[want] {
			t.Errorf("the study has no %s: %v", want, seen)
		}
	}
}
