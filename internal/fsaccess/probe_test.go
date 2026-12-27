package fsaccess_test

import (
	"errors"
	"os"
	"strings"
	"syscall"
	"testing"

	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/internal/fsfake"
	"github.com/colligo-go/colligo/secret"
)

func TestAProbeLeavesNothingInTheFolder(t *testing.T) {
	folder := t.TempDir()
	if err := fsaccess.Probe(fsaccess.OS{}, secret.NewName(folder)); err != nil {
		t.Fatal(err)
	}
	if left, err := os.ReadDir(folder); err != nil || len(left) != 0 {
		t.Errorf("%d files left (%v)", len(left), err)
	}
}

func TestAProbeNamesTheStepThatTheFolderRefuses(t *testing.T) {
	for kind, step := range map[fsfake.OpKind]string{
		fsfake.OpCreate:  "create a file",
		fsfake.OpWrite:   "write a file",
		fsfake.OpSync:    "make a file durable",
		fsfake.OpRename:  "give a file its final name",
		fsfake.OpSyncDir: "make the name of a file durable",
		fsfake.OpRemove:  "remove a file",
	} {
		folder := t.TempDir()
		fsys := fsfake.NewFaulty(fsaccess.OS{}, func(op fsfake.Op) error {
			if op.Kind == kind {
				return syscall.EROFS
			}
			return nil
		})
		err := fsaccess.Probe(fsys, secret.NewName(folder))
		var refused *fsaccess.ProbeError
		if !errors.As(err, &refused) || refused.Step != step || !errors.Is(err, syscall.EROFS) || strings.Contains(err.Error(), folder) {
			t.Errorf("%s: %v", kind, err)
		}
		if left, _ := os.ReadDir(folder); kind != fsfake.OpRemove && len(left) != 0 {
			t.Errorf("%s: %d files left", kind, len(left))
		}
	}
}
