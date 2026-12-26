package custody

import (
	"context"
	"errors"
	"fmt"
	"io/fs"

	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
)

const (
	canaryBytes = 128 << 10
	canaryRoot  = "306baba93b1a393cbd35172837c98b0f59a41f64e1b2682ae102d8b2534b9e1c"
	canaryMD5   = "d02199a197fb4b1777525fe375f9f5f1"
)

// CanaryError is the canary of a study read as another content (RELIABILITY.md
// M9): what is wrong is the tool or where it runs, and not the data.
type CanaryError struct{ Err error }

func (e *CanaryError) Error() string {
	return fmt.Sprintf("canary_failed: %s, a file of the study that colligo wrote and whose content it knows, %v; the tool, the disk or the memory is suspect, and not the data. If they are sound, something changed that file: remove it, and colligo writes it again", fsaccess.CanaryFileName, e.Err)
}

func (e *CanaryError) Unwrap() error { return e.Err }

func (*CanaryError) Severity() model.Severity { return model.Fatal }

// Canary reads a file of known content in the folder of the study, as a file of
// the study is read, and writes it when it is not there.
func Canary(ctx context.Context, folder secret.Name) error {
	name := folder.Join(secret.NewName(fsaccess.CanaryFileName))
	read, _, err := ReadOnce(ctx, name, "", false)
	if errors.Is(err, fs.ErrNotExist) {
		if err := fsaccess.WriteAtomically(fsaccess.OS{}, name, canaryContent()); err != nil {
			return &CanaryError{fmt.Errorf("cannot be written: %w", err)}
		}
		read, _, err = ReadOnce(ctx, name, "", false)
	}
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case err != nil:
		return &CanaryError{err}
	case read.Size != canaryBytes || read.RootHex() != canaryRoot || read.MD5Hex() != canaryMD5:
		return &CanaryError{errors.New("was read as another")}
	}
	return nil
}

func canaryContent() []byte {
	out := make([]byte, canaryBytes)
	for i := range out {
		out[i] = byte(i % 251)
	}
	return out
}
