package verifier

import (
	"bytes"
	"crypto/md5"
	"encoding/hex"
	"math/rand"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/internal/diagnoses"
	"github.com/colligo-go/colligo/internal/format"
	"github.com/colligo-go/colligo/internal/identity"
)

const (
	aCIF = `data_4HHB
# 
_entry.id   4HHB 
# 
loop_
_pdbx_audit_revision_history.data_content_type 
_pdbx_audit_revision_history.major_revision 
_pdbx_audit_revision_history.minor_revision 
_pdbx_audit_revision_history.revision_date 
'Structure model' 1 0 1984-07-17 
'Structure model' 4 3 2026-08-12 
# 
loop_
_atom_site.group_PDB 
_atom_site.id 
_atom_site.Cartn_x 
ATOM   1 19.323 
ATOM   2 20.141 
HETATM 3 7.112  
# 
`
	aPDB = `HEADER    OXYGEN TRANSPORT                        07-MAR-84   4HHB              
REVDAT   9   12-AUG-26 4HHB    1       REMARK                                   
ATOM      1  N   VAL A   1      19.323  29.727  42.781  1.00 49.05           N  
ATOM      2  CA  VAL A   1      20.141  30.469  42.414  1.00 43.14           C  
END                                                                             
`
)

func TestAStructureThatIsCutOrDamagedIsNeverVerified(t *testing.T) {
	dir := t.TempDir()
	for base, text := range map[string]string{"4hhb.cif": aCIF, "4hhb.pdb": aPDB} {
		whole := run(t, Options{}, write(t, dir, base, []byte(text)), write(t, dir, base+".gz", gzipped(t, []byte(text))))
		for _, f := range whole.Files {
			if f.Status != StatusVerified || len(failed(f)) > 0 {
				t.Fatalf("%s: %s %v", f.Name, f.Status, failed(f))
			}
		}
		data := map[string][]byte{"empty": nil, "page": []byte("<!DOCTYPE html><title>404</title>\n"), "damaged": bytes.Replace([]byte(text), []byte("20.141"), []byte("20 141"), 1)}
		random := rand.New(rand.NewSource(7))
		for i := range 10 {
			at := 1 + random.Intn(len(strings.TrimRight(text, " \n"))-1)
			data["cut"+string(rune('0'+i))] = []byte(text[:at])
		}
		for label, damaged := range data {
			for _, f := range run(t, Options{}, write(t, dir, label+"-"+base, damaged)).Files {
				if f.Status != StatusInvalid {
					t.Errorf("%s of %d bytes: %s %v", f.Name, len(damaged), f.Status, failed(f))
				}
			}
		}
	}
}

func TestAStructureThatShowsItsEndNeedsNoLastLineBreak(t *testing.T) {
	dir := t.TempDir()
	open := "data_x\n_cell.length_a 1\n_cell.length_b 12"
	sum := md5.Sum([]byte(open))
	for _, tc := range []struct {
		base, text, want string
		opts             Options
	}{
		{"ended.pdb", strings.TrimRight(aPDB, "\n"), "", Options{}},
		{"ended.cif", strings.TrimRight(aCIF, " \n"), "", Options{}},
		{"open.pdb", strings.Split(aPDB, "\n")[2], diagnoses.StructureInvalid, Options{}},
		{"open.cif", open, diagnoses.StructureInvalid, Options{}},
		{"published.cif", open, diagnoses.FinalNewlineMissing, Options{Expected: Expected{MD5: hex.EncodeToString(sum[:])}}},
		{"quick-ended.pdb", strings.TrimRight(aPDB, "\n"), "", Options{Quick: true}},
		{"quick-ended.cif", strings.TrimRight(aCIF, " \n"), "", Options{Quick: true}},
		{"quick-open.pdb", strings.TrimRight(aPDB, "END \n"), diagnoses.StructureInvalid, Options{Quick: true}},
		{"quick-open.cif", strings.TrimRight(aCIF, "# \n"), diagnoses.StructureInvalid, Options{Quick: true}},
	} {
		f := run(t, tc.opts, write(t, dir, tc.base, []byte(tc.text))).Files[0]
		if got := strings.Join(failed(f), " "); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.base, got, tc.want)
		}
	}
}

func TestIdentifySaysTheEntryThatAStructureDeclares(t *testing.T) {
	dir := t.TempDir()
	unnamed := "data_x\n_cell.length_a 1\n"
	sum := md5.Sum([]byte(aPDB))
	table := identity.Table{Checksums: []identity.Checksum{{Label: "An archive", Asset: "4hhb.pdb", MD5: hex.EncodeToString(sum[:]), Origin: "https://example.org/MD5SUMS", Retrieved: "2026-12-26"}}}
	for _, tc := range []struct {
		base, text, status, reason string
		table                      identity.Table
		entry                      identity.Entry
	}{
		{"a.cif", aCIF, IdentityDeclared, "the file declares entry 4HHB, revision 4.3, and a file can be edited", identity.Table{}, identity.Entry{ID: "4HHB", Revision: "4.3", Date: "2026-08-12"}},
		{"a.pdb", aPDB, IdentityDeclared, "the file declares entry 4HHB, and a file can be edited", identity.Table{}, identity.Entry{ID: "4HHB", Date: "2026-08-12"}},
		{"b.pdb", aPDB, IdentityIdentified, "", table, identity.Entry{ID: "4HHB", Date: "2026-08-12"}},
		{"c.cif", unnamed, IdentityNotIdentified, "the file does not say which entry of an archive it is", identity.Table{}, identity.Entry{}},
	} {
		got, err := IdentifyFile(t.Context(), write(t, dir, tc.base, []byte(tc.text)), tc.table)
		if err != nil {
			t.Fatal(err)
		}
		var entry identity.Entry
		if got.Entry != nil {
			entry = *got.Entry
		}
		if got.Status != tc.status || !strings.HasPrefix(got.Reason, tc.reason) || (tc.reason == "") != (got.Reason == "") || entry != tc.entry {
			t.Errorf("%s: %s %+v %q", tc.base, got.Status, entry, got.Reason)
		}
	}
	reads, err := IdentifyFile(t.Context(), write(t, dir, "reads.fastq", fastqText("S", 2, "ACGT")), identity.Table{})
	if err != nil || reads.Content != format.ContentFastq || !strings.Contains(reads.Reason, "only FASTA, GTF, CIF and PDB can be identified") {
		t.Errorf("%+v %v", reads, err)
	}
}
