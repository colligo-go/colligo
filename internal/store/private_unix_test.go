//go:build unix

package store

import (
	"context"
	"os"
	"testing"

	"github.com/colligo-go/colligo/secret"
)

func modesBeside(t *testing.T, name secret.Name) map[string]os.FileMode {
	t.Helper()
	entries, err := os.ReadDir(rawPath(name.Dir()))
	if err != nil {
		t.Fatal(err)
	}
	modes := map[string]os.FileMode{}
	for _, e := range entries {
		info, err := e.Info()
		if err != nil {
			t.Fatal(err)
		}
		modes[e.Name()] = info.Mode().Perm()
	}
	return modes
}

func TestEveryFileOfARestrictedDatabaseIsForItsOwnerAlone(t *testing.T) {
	for journal, beside := range map[JournalMode][]string{
		JournalWAL:    {"study.db", "study.db-mutex", "study.db-shm", "study.db-wal"},
		JournalDelete: {"study.db", "study.db-journal", "study.db-mutex"},
	} {
		t.Run(string(journal), func(t *testing.T) {
			name := secret.RestrictedName(rawPath(freshName(t)), "study-1")
			s, run := runOn(t, name, WithJournalMode(journal))
			declareAdopted(t, s, run, "x.fastq.gz")
			tx, err := s.db.BeginTx(context.Background(), nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			if _, err := tx.Exec(`UPDATE files SET path = 'y.fastq.gz'`); err != nil {
				t.Fatal(err)
			}
			modes := modesBeside(t, name)
			for _, base := range beside {
				if mode, there := modes[base]; !there || mode != 0o600 {
					t.Errorf("%s there %v with mode %04o, want 0600", base, there, mode)
				}
			}
			if len(modes) != len(beside) {
				t.Errorf("the study has %v, want %v", modes, beside)
			}
		})
	}
}

func TestADatabaseThatExistsOpensWithTheModeItHas(t *testing.T) {
	name := freshName(t)
	for _, want := range []os.FileMode{0o640, 0o600, 0o400} {
		s, err := openLocal(t, name)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(rawPath(name), want); err != nil {
			t.Fatal(err)
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		if s, err = openLocal(t, name); err != nil {
			t.Fatal(err)
		}
		if got := modesBeside(t, name)["study.db"]; got != want {
			t.Errorf("mode %04o became %04o", want, got)
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
