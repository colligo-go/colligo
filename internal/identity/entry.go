package identity

import "strings"

// EntryKind is the kind of the fact whose value is an Entry.
const EntryKind = "entry"

// Entry is what a CIF or PDB file says of itself: the entry of its archive, the
// revision, as 4.3, which only a CIF tells, and the date of that revision.
type Entry struct {
	ID       string `json:"id"`
	Revision string `json:"revision,omitempty"`
	Date     string `json:"date,omitempty"`
}

// Is reports whether this is the entry with that ID. The PDB writes one in two
// forms, 4HHB and pdb_00004hhb.
func (e Entry) Is(id string) bool { return short(e.ID) == short(id) }

func short(id string) string { return strings.TrimPrefix(strings.ToLower(id), "pdb_0000") }

// Label names the entry and its revision: "entry 4HHB, revision 4.3".
func (e Entry) Label() string {
	if e.Revision == "" {
		return "entry " + e.ID
	}
	return "entry " + e.ID + ", revision " + e.Revision
}
