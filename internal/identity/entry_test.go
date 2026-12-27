package identity

import "testing"

func TestAnEntryIsTheSameInItsTwoForms(t *testing.T) {
	for _, c := range []struct {
		says, id string
		want     bool
	}{
		{"4HHB", "4HHB", true},
		{"pdb_00004hhb", "4HHB", true},
		{"4hhb", "pdb_00004HHB", true},
		{"1HHB", "4HHB", false},
		{"pdb_00001hhb", "4HHB", false},
		{"pdb_10004hhb", "4HHB", false},
		{"", "4HHB", false},
	} {
		if got := (Entry{ID: c.says}).Is(c.id); got != c.want {
			t.Errorf("%q is %q: %v, want %v", c.says, c.id, got, c.want)
		}
	}
	for want, e := range map[string]Entry{"entry 4HHB": {ID: "4HHB"}, "entry 4HHB, revision 4.3": {ID: "4HHB", Revision: "4.3", Date: "2024-02-07"}} {
		if e.Label() != want {
			t.Errorf("%+v is %q, want %q", e, e.Label(), want)
		}
	}
}
