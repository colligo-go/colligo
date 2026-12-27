package heavy

import (
	"bytes"
	"database/sql"
	"fmt"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/colligo-go/colligo/cmd/colligo/internal/doors"
	"github.com/colligo-go/colligo/internal/config"
	"github.com/colligo-go/colligo/internal/doctor"
	"github.com/colligo-go/colligo/internal/verifier"
	"github.com/colligo-go/colligo/secret"
	"github.com/colligo-go/colligo/source"
	"github.com/colligo-go/colligo/source/pdb"
)

type archive struct {
	revisions map[string]string
	replaced  map[string]string
	files     map[string][]byte
}

func (a *archive) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	id := path.Base(req.URL.Path)
	answer := ""
	major, minor, current := strings.Cut(a.revisions[id], ".")
	switch path.Dir(req.URL.Path) {
	case "/rest/v1/core/entry":
		if current {
			answer = fmt.Sprintf(`{"rcsb_id":%q,"rcsb_accession_info":{"major_revision":%s,"minor_revision":%s}}`, id, major, minor)
		}
	case "/rest/v1/holdings/status":
		if by := a.replaced[id]; by != "" {
			answer = fmt.Sprintf(`{"rcsb_repository_holdings_combined":{"id_code_replaced_by_latest":%q,"status":"REMOVED","status_code":"OBS"}}`, by)
		} else if current {
			answer = `{"rcsb_repository_holdings_combined":{"status":"CURRENT","status_code":"REL"}}`
		}
	default:
		if data, ok := a.files[id]; ok {
			w.Header().Set("ETag", fmt.Sprintf("%q", id))
			http.ServeContent(w, req, "", time.Time{}, bytes.NewReader(data))
			return
		}
	}
	if answer == "" {
		http.NotFound(w, req)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	fmt.Fprint(w, answer)
}

func aStructure(t *testing.T, id, revision string) []byte {
	major, minor, _ := strings.Cut(revision, ".")
	return gzipped(t, fmt.Sprintf(`data_%[1]s
# 
_entry.id   %[1]s 
# 
loop_
_pdbx_audit_revision_history.data_content_type 
_pdbx_audit_revision_history.major_revision 
_pdbx_audit_revision_history.minor_revision 
_pdbx_audit_revision_history.revision_date 
'Structure model' 1 0 1984-07-17 
'Structure model' %[2]s %[3]s 2026-08-12 
# 
loop_
_atom_site.group_PDB 
_atom_site.id 
_atom_site.Cartn_x 
ATOM   1 19.323 
HETATM 2 7.112  
# 
`, id, major, minor))
}

func pdbCLI(t *testing.T, entry, revision string) (*cli, *archive) {
	t.Helper()
	a := &archive{
		revisions: map[string]string{entry: revision},
		replaced:  map[string]string{},
		files:     map[string][]byte{fileOf(entry, revision): aStructure(t, entry, revision)},
	}
	return referenceCLI(t, pdb.New(), a), a
}

func (c *cli) typeOf(experiment string) (typ string) {
	c.t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(c.dir, "study.db")+"?mode=ro")
	if err != nil {
		c.t.Fatal(err)
	}
	defer db.Close()
	if err := db.QueryRow(`SELECT type FROM experiments WHERE id = ?`, experiment).Scan(&typ); err != nil {
		c.t.Fatal(err)
	}
	return typ
}

func fileOf(entry, revision string) string {
	return fmt.Sprintf("pdb_0000%s_xyz_v%s.cif.gz", strings.ToLower(entry), strings.Replace(revision, ".", "-", 1))
}

func TestAnEntryOfThePDBIsAStructureInItsRevision(t *testing.T) {
	c, _ := pdbCLI(t, "4HHB", "4.3")
	code, stdout, stderr := c.fetch("--config", c.conf, "pdb:pdb_00004hhb")
	if code != verifier.ExitOK {
		t.Fatalf("exit %d\n%s%s", code, stdout, stderr)
	}
	contains(t, stdout, "colligo fetch pdb:4HHB (4HHB): 1 of 1 files done\n", "the source publishes no checksum for 1 file")
	if _, err := os.Stat(filepath.Join(c.dir, "pdb", "4HHB", fileOf("4HHB", "4.3"))); err != nil {
		t.Error(err)
	}
	if check := c.examined(verifier.ExitOK)["source_pdb"]; check.State != doctor.OK || !strings.HasPrefix(check.Detail, "2 hosts answer; ") {
		t.Errorf("doctor: %+v", check)
	}
	if typ := c.typeOf("4HHB"); typ != "structure" {
		t.Errorf("the experiment is of the type %q", typ)
	}
	if _, stdout, _ := c.status("--config", c.conf); !strings.Contains(stdout, "✓ COMPLETE AND VERIFIED") {
		t.Errorf("status:\n%s", stdout)
	}
	if code, stdout, stderr := c.recheck(); code != verifier.ExitOK || !strings.Contains(stdout, "1 of 1 files as the source declares them now\n") {
		t.Errorf("recheck: exit %d\n%s%s", code, stdout, stderr)
	}
	if code, stdout, stderr := c.verify("--config", c.conf, "--deep"); code != verifier.ExitOK {
		t.Errorf("verify: exit %d\n%s%s", code, stdout, stderr)
	}
	lock := filepath.Join(c.dir, "colligo.lock")
	if code, stdout, stderr := c.lock("--out", lock); code != verifier.ExitOK {
		t.Fatalf("lock: exit %d\n%s%s", code, stdout, stderr)
	}
	if pinned, err := os.ReadFile(lock); err != nil || !strings.Contains(string(pinned), "pdb/4HHB/"+fileOf("4HHB", "4.3")+" ") || !strings.HasSuffix(string(pinned), " format=cif/gzip\n") {
		t.Errorf("the lock (%v)\n%s", err, pinned)
	}
}

func TestThePDBIsAskedAtItsOwnPace(t *testing.T) {
	for line, perSecond := range map[string]int{"": 4, "rate_limit = 1\n": 1} {
		cfg, err := config.Parse([]byte("[sources.pdb]\nclassification = \"public\"\n"+line), secret.NewName("colligo.toml"))
		if err != nil {
			t.Fatal(err)
		}
		if err := unsupported(cfg); err != nil {
			t.Errorf("%q: %v", line, err)
		}
		net, limiter, err := doors.Network(nil, []source.Source{pdb.New()}, nil, networkOf(cfg)...)
		if err != nil {
			t.Fatal(err)
		}
		for host, atMost := range map[string]int{"data.rcsb.org": perSecond, "files-versioned.wwpdb.org": 4} {
			if got, want := limitOf(net, limiter, host), fmt.Sprintf("at most %d requests a second and 4 connections to %s", atMost, host); got != want {
				t.Errorf("%q: %s, want %s", line, got, want)
			}
		}
	}
}

func TestARevisionOfAnEntryIsAnotherFile(t *testing.T) {
	c, a := pdbCLI(t, "4HHB", "4.3")
	c.fetch("--config", c.conf, "pdb:4HHB")
	a.revisions["4HHB"] = "4.4"
	a.files = map[string][]byte{fileOf("4HHB", "4.4"): aStructure(t, "4HHB", "4.4")}
	code, stdout, stderr := c.recheck()
	if code != verifier.ExitIncomplete || !strings.Contains(stdout, "added 4HHB/"+fileOf("4HHB", "4.4")+"; no longer declared pdb/4HHB/"+fileOf("4HHB", "4.3")+"\n") {
		t.Errorf("recheck: exit %d\n%s%s", code, stdout, stderr)
	}
	if code, stdout, stderr = c.fetch("--config", c.conf, "pdb:4HHB"); code != verifier.ExitIncomplete || !strings.Contains(stdout, "1 of 1 files done\n  ✗ pdb/4HHB/"+fileOf("4HHB", "4.3")+"  the source ") {
		t.Errorf("fetch: exit %d\n%s%s", code, stdout, stderr)
	}
	for _, revision := range []string{"4.3", "4.4"} {
		if _, err := os.Stat(filepath.Join(c.dir, "pdb", "4HHB", fileOf("4HHB", revision))); err != nil {
			t.Errorf("a revision is a file of its own: %v", err)
		}
	}
	c.reference("pdb", "\n[experiments.4HHB]\nleft_out = [\""+fileOf("4HHB", "4.3")+": the study goes on with revision 4.4\"]\n")
	if code, stdout, stderr = c.fetch("--config", c.conf, "pdb:4HHB"); code != verifier.ExitOK {
		t.Errorf("without the old revision: exit %d\n%s%s", code, stdout, stderr)
	}
	if _, stdout, _ = c.status("--config", c.conf); !strings.Contains(stdout, "✓ COMPLETE AND VERIFIED") {
		t.Errorf("status:\n%s", stdout)
	}
}

func TestAnEntryThatAnotherReplacedLeavesTheStudyIncomplete(t *testing.T) {
	c, a := pdbCLI(t, "1HHB", "1.1")
	c.fetch("--config", c.conf, "pdb:1HHB")
	delete(a.revisions, "1HHB")
	a.replaced["1HHB"] = "4HHB"
	const gone = "  ✗ 1HHB  the source no longer lists it: the archive withdrew it (obsolete, replaced by 4HHB); colligo status lists it\n"
	if code, stdout, stderr := c.recheck(); code != verifier.ExitIncomplete || !strings.Contains(stdout, gone) {
		t.Errorf("recheck: exit %d\n%s%s", code, stdout, stderr)
	}
	if code, stdout, stderr := c.fetch("--config", c.conf, "pdb:1HHB"); code != verifier.ExitIncomplete || !strings.Contains(stdout, gone) {
		t.Errorf("fetch: exit %d\n%s%s", code, stdout, stderr)
	}
	_, stdout, _ := c.status("--config", c.conf)
	contains(t, stdout, "; 1 entry the source no longer lists: 1HHB\n", "  blocking  source_status  pdb/1HHB/"+fileOf("1HHB", "1.1")+": obsolete, replaced by 4HHB\n")
}

func TestAnEntryThatIsNotThereSaysWhatBecameOfIt(t *testing.T) {
	c, a := pdbCLI(t, "4HHB", "4.3")
	a.replaced["1HHB"] = "4HHB"
	for asked, want := range map[string]struct {
		code int
		says string
	}{
		"pdb:1HHB": {verifier.ExitFatal, "accession 1HHB not found: the archive withdrew it (obsolete, replaced by 4HHB)\n"},
		"pdb:9ZZZ": {verifier.ExitFatal, "accession 9ZZZ not found: the number may be mistyped, or be that of an entry that is not released yet\n"},
		"pdb:hemo": {verifier.ExitUsage, "the accession is not the number of an entry of the PDB, such as 4HHB\n"},
		"pdb:":     {verifier.ExitUsage, "does not say what to take, such as pdb:4HHB\n"},
	} {
		if code, stdout, stderr := c.fetch("--config", c.conf, asked); code != want.code || !strings.Contains(stdout+stderr, want.says) {
			t.Errorf("%s: exit %d\n%s%s", asked, code, stdout, stderr)
		}
	}
}

func TestAStructureThatIsNotTheOneAskedForIsFatal(t *testing.T) {
	file := fileOf("4HHB", "4.3")
	for says, came := range map[string][]byte{
		"entry 1HHB, and it was downloaded as 4HHB":   aStructure(t, "1HHB", "4.3"),
		"revision 4.2, and it was downloaded as 4.3":  aStructure(t, "4HHB", "4.2"),
		"revision none, and it was downloaded as 4.3": gzipped(t, "data_4HHB\n_entry.id 4HHB\n"),
		"entry none, and it was downloaded as 4HHB":   gzipped(t, "data_4HHB\n_cell.length_a 63.15\n"),
	} {
		c, a := pdbCLI(t, "4HHB", "4.3")
		a.files[file] = came
		if code, stdout, stderr := c.fetch("--config", c.conf, "pdb:4HHB"); code != verifier.ExitFatal || !strings.Contains(stdout, "0 of 1 files done\n") || !strings.Contains(stdout, file+"  done: its header says "+says+"\n") || strings.Contains(stdout, "checksum") {
			t.Errorf("%s: exit %d\n%s%s", says, code, stdout, stderr)
		}
		if _, stdout, _ := c.status("--config", c.conf); !strings.Contains(stdout, "fatal  reference_mismatch  pdb/4HHB/"+file) {
			t.Errorf("%s: status:\n%s", says, stdout)
		}
	}
	c, a := pdbCLI(t, "4HHB", "4.3")
	a.files[file] = aStructure(t, "1HHB", "4.3")
	if _, stdout, _ := c.fetch("--config", c.conf, "--json", "pdb:4HHB"); fieldOf(t, stdout, "experiments", "complete") != "false" {
		t.Errorf("the study is complete with another entry:\n%s", stdout)
	}
}
