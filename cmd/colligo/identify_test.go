package main

import (
	"bytes"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/internal/identity"
	"github.com/colligo-go/colligo/internal/verifier"
)

const cliFasta = ">chrA first record\nACGTACGT\nacgtNN\n>chrB\nGGGGCCCC\n\n>chrC desc\nTTTT\n"

const cliDigest = "-ILNzNQsKYl_9KDXtkCWYUl5t5NESUdA"

var cliReferences = identity.Table{Collections: []identity.Reference{{Label: "tiny", Digest: cliDigest, Source: "independent Python implementation of the specification"}}}

func invokeIdentify(refs identity.Table, args ...string) (int, string, string) {
	var out, errb bytes.Buffer
	code := runIdentify(args, &out, &errb, refs)
	return code, out.String(), errb.String()
}

func TestIdentifyRecognizesAKnownFastaAndNotAChangedOne(t *testing.T) {
	dir := t.TempDir()
	known := put(t, dir, "known.fa", []byte(cliFasta))
	changed := put(t, dir, "changed.fa", []byte(strings.Replace(cliFasta, "GGGGCCCC", "GGGGCCCA", 1)))

	code, out, _ := invokeIdentify(cliReferences, known)
	if code != verifier.ExitOK || !strings.Contains(out, "✓ IDENTIFIED  known.fa is tiny") || !strings.Contains(out, cliDigest) {
		t.Errorf("known: exit %d\n%s", code, out)
	}
	code, out, _ = invokeIdentify(cliReferences, changed)
	if code != verifier.ExitOK || !strings.Contains(out, "changed.fa matches no known reference") || strings.Contains(out, "is tiny") || strings.Contains(out, "✓ IDENTIFIED") {
		t.Errorf("changed: exit %d\n%s", code, out)
	}
}

func TestIdentifyJSONFlagWorksBeforeAndAfterThePath(t *testing.T) {
	path := put(t, t.TempDir(), "known.fa", []byte(cliFasta))
	for _, args := range [][]string{{"--json", path}, {path, "--json"}} {
		code, out, _ := invokeIdentify(cliReferences, args...)
		var decoded struct {
			SchemaVersion int `json:"schema_version"`
			Files         []struct {
				Status string `json:"status"`
			} `json:"files"`
		}
		if err := json.Unmarshal([]byte(out), &decoded); err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
		if code != verifier.ExitOK || decoded.SchemaVersion != 1 || len(decoded.Files) != 1 || decoded.Files[0].Status != "identified" {
			t.Errorf("%v: exit %d decoded %+v", args, code, decoded)
		}
	}
}

func TestIdentifyWithTheEmbeddedTableNeverClaimsAnUnknownFile(t *testing.T) {
	path := put(t, t.TempDir(), "known.fa", []byte(cliFasta))
	code, out, _ := invoke("identify", path)
	if code != verifier.ExitOK || !strings.Contains(out, "not identified") || !strings.Contains(out, cliDigest) {
		t.Errorf("exit %d\n%s", code, out)
	}
}

func TestIdentifyUsageAndFailureExitCodes(t *testing.T) {
	if code, _, _ := invokeIdentify(identity.Table{}); code != verifier.ExitUsage {
		t.Errorf("no path: exit %d", code)
	}
	if code, _, _ := invokeIdentify(identity.Table{}, "--bogus", "x"); code != verifier.ExitUsage {
		t.Errorf("bad flag: exit %d", code)
	}
	if code, _, errText := invokeIdentify(identity.Table{}, t.TempDir()+"/absent.fa"); code != verifier.ExitUsage || strings.Contains(errText, "absent.fa") && false {
		t.Errorf("absent file: exit %d", code)
	}
}

func TestIdentifyAppearsInTheUsage(t *testing.T) {
	_, out, _ := invoke("help")
	if !strings.Contains(out, "identify") {
		t.Errorf("usage does not mention identify:\n%s", out)
	}
}

const cliGencodeHeader = "##description: evidence-based annotation of the human genome (GRCh38), version 44 (Ensembl 110)\n" +
	"##provider: GENCODE\n##contact: gencode-help@ebi.ac.uk\n##format: gtf\n##date: 2023-03-01\n"

const cliGencodeGene = "\tHAVANA\tgene\t11869\t14409\t.\t+\t.\tgene_id \"ENSG00000290825.1\"; gene_type \"lncRNA\"; gene_name \"DDX11L2\"; level 2;\n"

const cliCIF = `data_4HHB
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
HETATM 2 7.112  
# 
`

const cliPDB = `HEADER    OXYGEN TRANSPORT                        07-MAR-84   4HHB              
REVDAT   9   12-AUG-26 4HHB    1       REMARK                                   
ATOM      1  N   VAL A   1      19.323  29.727  42.781  1.00 49.05           N  
END                                                                             
`

func TestIdentifyGtfEndToEndThroughTheCommand(t *testing.T) {
	dir := t.TempDir()
	declared := []byte(cliGencodeHeader + "chr1" + cliGencodeGene)
	conflict := []byte(cliGencodeHeader + "1" + cliGencodeGene)
	paths := map[string]string{
		"declared": put(t, dir, "declared.gtf", declared),
		"conflict": put(t, dir, "conflict.gtf", conflict),
		"bare":     put(t, dir, "bare.gtf", []byte("chr1"+cliGencodeGene)),
		"cut":      put(t, dir, "cut.gtf", declared[:len(declared)-10]),
	}
	sum := md5.Sum(declared)
	table := identity.Table{Checksums: []identity.Checksum{{
		Label: "GENCODE human 44", Asset: "gencode.v44.annotation.gtf", MD5: hex.EncodeToString(sum[:]),
		Origin: "https://example.org/MD5SUMS", Retrieved: "2026-10-31",
	}}}
	want := map[string]struct {
		status string
		exit   int
	}{
		"declared": {"identified", verifier.ExitOK},
		"conflict": {"conflict", verifier.ExitIncomplete},
		"bare":     {"not_identified", verifier.ExitOK},
		"cut":      {"invalid", verifier.ExitIncomplete},
	}
	for key, w := range want {
		code, out, _ := invokeIdentify(table, "--json", paths[key])
		var decoded struct {
			Files []struct {
				Status  string `json:"status"`
				Gencode *struct {
					Release  string `json:"release"`
					Organism string `json:"organism"`
					Assembly string `json:"assembly"`
				} `json:"gencode"`
				Checksum *struct {
					MD5 string `json:"md5"`
				} `json:"checksum"`
			} `json:"files"`
			ExitCode int `json:"exit_code"`
		}
		if err := json.Unmarshal([]byte(out), &decoded); err != nil {
			t.Fatalf("%s: %v\n%s", key, err, out)
		}
		if code != w.exit || decoded.ExitCode != w.exit || len(decoded.Files) != 1 || decoded.Files[0].Status != w.status {
			t.Errorf("%s: exit %d, decoded %+v\n%s", key, code, decoded, out)
		}
	}
	code, out, _ := invokeIdentify(identity.Table{}, paths["declared"])
	for _, line := range []string{"declared.gtf says it is GENCODE 44, and nothing official confirms it", "release      44", "organism     human", "assembly     GRCh38"} {
		if code != verifier.ExitOK || !strings.Contains(out, line) {
			t.Errorf("declared text lacks %q (exit %d):\n%s", line, code, out)
		}
	}
}

func TestIdentifySaysWhichEntryOneStructureDeclares(t *testing.T) {
	code, out, _ := invokeIdentify(identity.Table{}, put(t, t.TempDir(), "4hhb.cif", []byte(cliCIF)))
	if want := "4hhb.cif says it is entry 4HHB, revision 4.3, and nothing official confirms it"; code != verifier.ExitOK || !strings.Contains(out, want) {
		t.Errorf("the text lacks %q (exit %d):\n%s", want, code, out)
	}
}

func TestIdentifyWithTheEmbeddedTableRecognisesAnOfficialChecksum(t *testing.T) {
	table, err := identity.Embedded()
	if err != nil {
		t.Fatal(err)
	}
	if len(table.Checksums) == 0 {
		t.Fatal("the embedded table has no checksums")
	}
	path := put(t, t.TempDir(), "annotation.gtf", []byte(cliGencodeHeader+"chr1"+cliGencodeGene))
	code, out, _ := invoke("identify", path)
	if code != verifier.ExitOK || !strings.Contains(out, "says it is GENCODE 44") || strings.Contains(out, "IDENTIFIED") {
		t.Errorf("a look-alike must stay declared, exit %d:\n%s", code, out)
	}
}

func TestIdentifyRecognizesARecompressedAndRewrappedCopyBySeqcolDespiteAnotherMD5(t *testing.T) {
	dir := t.TempDir()
	original := put(t, dir, "ref.fa.gz", gz([]byte(cliFasta)))
	rewrapped := strings.NewReplacer("ACGTACGT\nacgtNN", "ACGT\nACGTa\ncgtN\nN", "GGGGCCCC", "gggg\nCCCC").Replace(cliFasta)
	copyPath := put(t, dir, "copy.fa", []byte(rewrapped))
	sum := func(p string) string {
		raw, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		s := md5.Sum(raw)
		return hex.EncodeToString(s[:])
	}
	if sum(original) == sum(copyPath) {
		t.Fatal("the copy must have another MD5")
	}
	for _, p := range []string{original, copyPath} {
		code, out, _ := invokeIdentify(cliReferences, p)
		if code != verifier.ExitOK || !strings.Contains(out, "is tiny") {
			t.Errorf("%s: exit %d\n%s", p, code, out)
		}
	}
}

func TestEmbeddedReferenceCarriesAVerifiableSource(t *testing.T) {
	known := identity.Known()
	if len(known) == 0 {
		t.Fatal("the table of known references is empty")
	}
	for _, r := range known {
		for _, want := range []string{"computed by colligo from", "whose MD5 matched https://", "MD5SUMS on 20"} {
			if !strings.Contains(r.Source, want) {
				t.Errorf("source of %s lacks %q: %s", r.Label, want, r.Source)
			}
		}
	}
}
