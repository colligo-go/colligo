package format

import (
	"fmt"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/internal/identity"
)

const (
	entryPDB = `HEADER    OXYGEN TRANSPORT                        07-MAR-84   4HHB              
TITLE     THE CRYSTAL STRUCTURE OF HUMAN DEOXYHAEMOGLOBIN                       
REVDAT   9   12-AUG-26 4HHB    1       REMARK                                   
REVDAT   1   17-JUL-84 4HHB    0                                                
` + atomsPDB + `CONECT  650 4684                                                                
MASTER      226    0    2    0    0    0    0    6    3    0    0    0          
END                                                                             
`
	atomsPDB = `ATOM      1  N   VAL A   1      19.323  29.727  42.781  1.00 49.05           N  
ATOM      2  CA  VAL A   1      20.141 -30.469  42.414  1.00 43.14           C  
TER       3      VAL A   1                                                      
HETATM10000  O   HOH D 197       7.112   9.399  19.049  1.00 45.10           O  
`
)

func TestAPDBFileSaysItsEntryAndTheDateOfItsLastRevision(t *testing.T) {
	for text, want := range map[string]identity.Entry{
		entryPDB: {ID: "4HHB", Date: "2026-08-12"},
		strings.Replace(entryPDB, "12-AUG-26", "17-JUL-84", 1): {ID: "4HHB", Date: "1984-07-17"},
		strings.Replace(entryPDB, "12-AUG-26", "12-XXX-26", 1): {ID: "4HHB"},
		atomsPDB:                                {},
		"HEADER    FROM A PROGRAM\n" + atomsPDB: {},
		strings.Replace(entryPDB, "4HHB    ", "        ", 1): {},
	} {
		for _, chunk := range chunkSizes {
			facts := extract(t, pdbValidator{}, text, chunk)
			if s := structureOf(t, facts); !s.Valid {
				t.Fatalf("chunk %d: %+v\n%s", chunk, s, text)
			}
			if got := entryOf(t, facts); got != want {
				t.Errorf("chunk %d: %+v, want %+v\n%s", chunk, got, want, text)
			}
		}
	}
}

func TestPDBEdgeCases(t *testing.T) {
	atom := strings.SplitAfter(atomsPDB, "\n")[0]
	unended := strings.TrimSuffix(entryPDB, entryPDB[strings.LastIndex(entryPDB, "END"):])
	cases := []struct {
		name  string
		data  string
		want  string
		ended bool
		atoms int64
	}{
		{"an entry of the archive", entryPDB, "", true, 3},
		{"line breaks of Windows", strings.ReplaceAll(entryPDB, "\n", "\r\n"), "", true, 3},
		{"no line break after END", strings.TrimRight(entryPDB, " \n"), "", true, 3},
		{"blank lines after END", entryPDB + "\n\n", "", true, 3},
		{"atoms alone", atomsPDB, "", false, 3},
		{"a model of a program", "MODEL        1\n" + atom + "ENDMDL\n", "", false, 1},
		{"two models and the end", "MODEL 1\n" + atom + "ENDMDL\nMODEL 2\n" + atom + "ENDMDL\nEND\n", "", true, 2},
		{"a table after the atoms", atom + "# All scores below are weighted scores\nlabel fa_atr\n", "", false, 1},
		{"a number of six digits", strings.Replace(atom, "ATOM      1", "ATOM 100000", 1), "", false, 1},
		{"a plus and no digit after the point", strings.Replace(atom, " 19.323", "   +19.", 1), "", false, 1},
		{"an atom that ends with its coordinates", atom[:54] + "\n", "", false, 1},

		{"END is missing", unended, "the last record is not END", false, 0},
		{"a line after END", entryPDB + "<html>\n", "the last record is not END", false, 0},
		{"a model that does not end", "MODEL 1\n" + atom, "the last record is not END", false, 0},
		{"cut inside the coordinates", atomsPDB + atom[:50], "an atom has no coordinates in columns 31 to 54", false, 0},
		{"cut one byte before the end of them", atom[:53], "an atom has no coordinates in columns 31 to 54", false, 0},
		{"a line one byte short", atom[:53] + "\n" + atom, "an atom has no coordinates in columns 31 to 54", false, 0},
		{"a letter in x", strings.Replace(atom, "19.323", "19.3a3", 1), "an atom has no coordinates", false, 0},
		{"a letter in y", strings.Replace(atom, "29.727", "29.7l7", 1), "an atom has no coordinates", false, 0},
		{"a letter in z", strings.Replace(atom, "42.781", "42.78O", 1), "an atom has no coordinates", false, 0},
		{"not a number", strings.Replace(atom, " 19.323", "    nan", 1), "an atom has no coordinates", false, 0},
		{"two points", strings.Replace(atom, "19.323", "1.9.23", 1), "an atom has no coordinates", false, 0},
		{"no digit", strings.Replace(atom, " 19.323", "      -", 1), "an atom has no coordinates", false, 0},
		{"a blank coordinate", strings.Replace(atom, " 19.323", "       ", 1), "an atom has no coordinates", false, 0},
		{"no atoms", "HEADER    X\nEND\n", "no atoms", false, 0},
		{"a line that is too long", atom + "REMARK " + strings.Repeat("x", maxKeptLine) + "\n", "line is longer than 65536 bytes", false, 0},
	}
	for _, tc := range cases {
		for _, chunk := range chunkSizes {
			t.Run(fmt.Sprintf("%s/chunk %d", tc.name, chunk), func(t *testing.T) {
				facts := extract(t, pdbValidator{}, tc.data, chunk)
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
