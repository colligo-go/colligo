package format

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/internal/identity"
)

const entryCIF = `data_4HHB
# 
_entry.id   4HHB 
# 
loop_
_pdbx_audit_revision_history.ordinal 
_pdbx_audit_revision_history.data_content_type 
_pdbx_audit_revision_history.major_revision 
_pdbx_audit_revision_history.minor_revision 
_pdbx_audit_revision_history.revision_date 
1 'Structure model' 1 0 1984-07-17 
2 'Structure model' 4 3 2026-08-12 
3 'Primary map'     9 9 2027-01-01 
# 
_struct.title 
;THE STRUCTURE OF HAEMOGLOBIN
data_ loop_ _of.no "value"
;
_struct.entry_id   4HHB 
# 
loop_
_atom_site.group_PDB 
_atom_site.id 
_atom_site.label_atom_id 
_atom_site.Cartn_x 
ATOM   1 N     19.323 
ATOM   2 "C5'" 20.141 
HETATM 3 O     7.112  
# 
`

func entryOf(t *testing.T, facts map[string]json.RawMessage) identity.Entry {
	t.Helper()
	var entry identity.Entry
	if raw, ok := facts[identity.EntryKind]; ok {
		if err := json.Unmarshal(raw, &entry); err != nil {
			t.Fatal(err)
		}
	}
	return entry
}

func TestACIFSaysItsEntryAndTheLastRevisionOfItsStructure(t *testing.T) {
	alone := strings.NewReplacer("loop_\n_pdbx", "_pdbx", " \n1 'Structure model' 1 0 1984-07-17 \n2 'Structure model' 4 3 2026-08-12 \n3 'Primary map'     9 9 2027-01-01", "",
		"ordinal", "ordinal 1", "content_type", "content_type 'Structure model'", "major_revision", "major_revision 1", "minor_revision", "minor_revision 0", "revision_date", "revision_date 2026-12-23").Replace(entryCIF)
	for text, want := range map[string]identity.Entry{
		entryCIF: {ID: "4HHB", Revision: "4.3", Date: "2026-08-12"},
		alone:    {ID: "4HHB", Revision: "1.0", Date: "2026-12-23"},
		strings.Replace(entryCIF, "_entry.id", "_ENTRY.ID", 1):  {ID: "4HHB", Revision: "4.3", Date: "2026-08-12"},
		strings.Replace(entryCIF, "4 3 2026-08-12", "4 3 ?", 1): {ID: "4HHB", Revision: "4.3"},
		strings.Replace(entryCIF, "4 3 2026", "4 ? 2026", 1):    {ID: "4HHB", Revision: "1.0", Date: "1984-07-17"},
		strings.Replace(entryCIF, "4 3 2026", ". 3 2026", 1):    {ID: "4HHB", Revision: "1.0", Date: "1984-07-17"},
		"data_x\n_entry.id .\n":                                 {},
		"data_x\n_entry.id ?\n":                                 {},
		"data_x\nloop_\n_entry.id\n1ABC\n":                      {ID: "1ABC"},
		"data_x\n_entry.id 1ABC\ndata_y\n_entry.id 2DEF\n":      {ID: "1ABC"},
		"data_x\n_entry.id " + strings.Repeat("A", 1000) + "\n": {ID: strings.Repeat("A", sampledNameBytes)},
	} {
		for _, chunk := range chunkSizes {
			facts := extract(t, cifValidator{}, text, chunk)
			if s := structureOf(t, facts); !s.Valid {
				t.Fatalf("chunk %d: %+v\n%s", chunk, s, text)
			}
			if got := entryOf(t, facts); got != want {
				t.Errorf("chunk %d: %+v, want %+v\n%s", chunk, got, want, text)
			}
		}
	}
}

func TestCIFEdgeCases(t *testing.T) {
	loops := "data_x\n#\nloop_\n_a\n1\n#\nloop_\n_b\n1\n"
	cases := []struct {
		name  string
		data  string
		want  string
		ended bool
		atoms int64
	}{
		{"an entry of the archive", entryCIF, "", true, 3},
		{"line breaks of Windows", strings.ReplaceAll(entryCIF, "\n", "\r\n"), "", true, 3},
		{"no line break after the last #", strings.TrimRight(entryCIF, " \n"), "", true, 3},
		{"one item", "data_x\n_cell.length_a 1\n", "", false, 0},
		{"words in capitals", "DATA_x\nLOOP_\n_a\n1\nSAVE_y\n_a 1\nsave_\n", "", false, 0},
		{"quotes inside a value", "data_x\n_a 'C5'H7'\n_b \"5'-end\"\n_c O5'\n_d ''\n", "", false, 0},
		{"a comment after a value", "data_x\n_a 1 # it's\n", "", false, 0},
		{"a value that looks like a word of the format", "data_x\n_a loop_1\n_b 'data_x'\n", "", false, 0},
		{"a value after a text field", "data_x\nloop_\n_a\n_b\n;text\n; 2\n", "", false, 0},
		{"a semicolon inside a line", "data_x\n_a\n ;b\n", "", false, 0},
		{"a loop with no rows before another", "data_x\nloop_\n_a\n_b\nloop_\n_c\n1\n", "", false, 0},
		{"a loop with no rows before another block", "data_x\nloop_\n_a\n_b\ndata_y\n_c 1\n", "", false, 0},
		{"a loop with no rows at the end of a frame", "data_x\nsave_y\nloop_\n_a\n_b\nsave_\n_c 1\n", "", false, 0},
		{"the atoms of a small molecule", "data_x\nloop_\n_atom_site_label\n_atom_site_fract_x\nC1 0.1\nC2 0.2\n", "", false, 2},
		{"one atom as items", "data_x\n_atom_site.id 1\n_atom_site.Cartn_x 2\n", "", false, 1},
		{"two blocks", "data_a\n_a 1\ndata_b\n_a 1\n", "", false, 0},
		{"a long line of text", "data_x\n_a\n;" + strings.Repeat("x", 2*maxKeptLine) + "\n" + strings.Repeat("y", 2*maxKeptLine) + "\n;\n", "", false, 0},
		{"one loop after a #", "data_x\n#\nloop_\n_a\n1\n", "", false, 0},
		{"a # before the first loop alone", "data_x\n#\nloop_\n_a\n1\nloop_\n_b\n1\n", "", false, 0},
		{"a heading before each loop", "data_x\n# atoms\nloop_\n_a\n1\n# bonds\nloop_\n_b\n1\n", "", false, 0},
		{"a # after each loop", loops + "#\n", "", true, 0},
		{"a # after each loop and blank lines", loops + "##\n\n\n", "", true, 0},
		{"a last line of another comment", loops + "#END OF REFLECTIONS\n", "", true, 0},

		{"a value after the last #", loops + "#\n;x\n;\n", "the last line is not the #", false, 0},
		{"the last # is missing", loops, "the last line is not the #", false, 0},
		{"cut inside a row", "data_x\nloop_\n_a\n_b\n1 2\n3\n", "the last row of a loop has 1 values for 2 columns", false, 0},
		{"a row short before another loop", "data_x\nloop_\n_a\n_b\n1 2 3\nloop_\n_c\n1\n", "the last row of a loop has 1 values", false, 0},
		{"cut after the columns", "data_x\nloop_\n_a\n_b\n", "the last loop has no rows", false, 0},
		{"cut after the word loop_", "data_x\n_a 1\nloop_\n", "a loop has no columns", false, 0},
		{"two words loop_", "data_x\nloop_\nloop_\n_a\n1\n", "a loop has no columns", false, 0},
		{"cut before a value", "data_x\n_a 1\n_b\n", "an item has no value", false, 0},
		{"an item in place of a value", "data_x\n_a\n_b 1\n", "an item has no value", false, 0},
		{"a value too many", "data_x\n_a 1 2\n", "a value that belongs to no item", false, 0},
		{"a value first", "data_x\n1\n", "a value that belongs to no item", false, 0},
		{"a text field too many", "data_x\n_a 1\n;b\n;\n", "a value that belongs to no item", false, 0},
		{"cut inside a text field", "data_x\n_a\n;text\n", "a text field is not closed", false, 0},
		{"cut inside a quoted value", "data_x\n_a 'text\n", "a quoted value does not end on its line", false, 0},
		{"a save frame left open", "data_x\nsave_y\n_a 1\n", "the last save frame is not closed", false, 0},
		{"no block", "_a 1\n", "an item before the first data block", false, 0},
		{"only a comment", "# x\n", "no items", false, 0},
		{"only the name of a block", "data_x\n", "no items", false, 0},
		{"a line that is too long", "data_x\n_a " + strings.Repeat("x", maxKeptLine) + "\n", "line is longer than 65536 bytes", false, 0},
		{"a line that is too long and begins blank", "data_x\n_a" + strings.Repeat(" ", maxKeptLine) + "1\n" + strings.Repeat(" ", maxKeptLine) + "1\n", "line is longer than 65536 bytes", false, 0},
		{"a line that is too long after a text field", "data_x\n_a\n;\n;" + strings.Repeat(" ", maxKeptLine) + "1\n", "line is longer than 65536 bytes", false, 0},
	}
	for _, tc := range cases {
		for _, chunk := range chunkSizes {
			t.Run(fmt.Sprintf("%s/chunk %d", tc.name, chunk), func(t *testing.T) {
				facts := extract(t, cifValidator{}, tc.data, chunk)
				s := structureOf(t, facts)
				if s.Valid != (tc.want == "") || !strings.HasPrefix(s.Reason, tc.want) || s.Ended != tc.ended {
					t.Fatalf("%+v, want %q and ended %v", s, tc.want, tc.ended)
				}
				if !s.Valid {
					if len(facts) != 1 {
						t.Fatalf("an invalid file has %d facts", len(facts))
					}
					return
				}
				if n, _ := recordCounts(t, facts); n != tc.atoms {
					t.Fatalf("%d atoms, want %d", n, tc.atoms)
				}
			})
		}
	}
}

func TestTheOffsetOfACIFProblemIsTheLineThatHasIt(t *testing.T) {
	before := "data_x\n_a 1\n"
	for _, problem := range []string{"_b 'x\n", "2\n", ";x\n;\n", "loop_\n_c\n_d\n1 2 3\n", "_b\n;never closed\nand more\n"} {
		s := structureOf(t, extract(t, cifValidator{}, before+problem, 7))
		if want := int64(len(before) + strings.LastIndex(problem[:len(problem)-1], "\n") + 1); s.Valid || (s.Offset != want && !strings.Contains(problem, ";")) {
			t.Errorf("%q: %+v, want it at %d", problem, s, want)
		}
	}
}
