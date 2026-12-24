// Package crashtest checks what a crash left of a download against the
// invariants of spec/resume.tla. Only tests import it.
package crashtest

import (
	"bytes"
	"encoding/hex"
	"fmt"

	"github.com/colligo-go/colligo/internal/facts"
	"github.com/colligo-go/colligo/model"
)

// File is a file at rest: what its journal claims, what the disk holds
// under its final name and its .part, nil for a name that is not there, and
// the content of the source it was declared with.
type File struct {
	Status model.Status
	Size   int64
	Groups []string
	Final  []byte
	Part   []byte
	Source []byte
}

// Broken says which invariant of the model the file breaks, nil when it
// keeps them all.
func (f File) Broken() error {
	if f.Final != nil {
		switch f.Status {
		case model.StatusValidating, model.StatusDone, model.StatusSuperseded:
		default:
			return fmt.Errorf("FinalNameOnlyAfterAssertions: a final name with the journal in %s", f.Status)
		}
		if !bytes.Equal(f.Final, f.Source) {
			return fmt.Errorf("FinalFileIsSourceContent: the final file is not the source")
		}
	}
	disk := f.Part
	if disk == nil {
		disk = f.Final
	}
	pending := false
	for g, want := range f.Groups {
		if want == "" {
			pending = true
			continue
		}
		start, end := int64(g)*facts.GroupSize, min(int64(g+1)*facts.GroupSize, f.Size)
		if int64(len(disk)) < end {
			return fmt.Errorf("VerifiedGroupsMatchDisk: group %d is verified and the disk holds %d bytes", g, len(disk))
		}
		h := facts.NewGroupHasher(g, len(f.Groups) == 1)
		h.Write(disk[start:end])
		if cv := h.Sum(); hex.EncodeToString(cv[:]) != want {
			return fmt.Errorf("VerifiedGroupsMatchDisk: group %d is verified and its bytes on disk differ", g)
		}
	}
	switch f.Status {
	case model.StatusVerifying, model.StatusValidating, model.StatusDone:
		if pending || len(f.Groups) == 0 {
			return fmt.Errorf("DiaryClaimsSustained: %s with groups still pending", f.Status)
		}
	}
	switch f.Status {
	case model.StatusValidating, model.StatusDone:
		if !bytes.Equal(disk, f.Source) {
			return fmt.Errorf("DiaryClaimsSustained: %s and the file on disk is not the source", f.Status)
		}
	}
	if f.Status == model.StatusDone && f.Final == nil {
		return fmt.Errorf("DiaryClaimsSustained: done without the final name")
	}
	return nil
}
