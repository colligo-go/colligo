package heavy

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/internal/enafake"
	"github.com/colligo-go/colligo/internal/manifest"
	"github.com/colligo-go/colligo/internal/verifier"
	"github.com/colligo-go/colligo/secret"
	"github.com/colligo-go/colligo/source/ena"
)

const restrictedStudy = "[study]\nname = \"trial\"\ndb = \"study.db\"\n\n[sources.ena]\nclassification = \"restricted\"\n\n[sources.clinic]\nclassification = \"restricted\"\n"

type witness struct {
	*cli
	said bytes.Buffer
}

func restrictedHere(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("a restricted study is refused on native Windows")
	}
}

func newRestricted(t *testing.T) *witness {
	t.Helper()
	restrictedHere(t)
	t.Setenv("COLLIGO_SYNC_DIRS", "")
	c := newCLI(t, restrictedStudy)
	if err := os.Chmod(c.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return &witness{cli: c}
}

func (w *witness) do(want int, command func(args []string, stdout, stderr io.Writer) int, args ...string) string {
	w.t.Helper()
	var out bytes.Buffer
	if code := command(args, &out, &out); code != want {
		w.t.Errorf("%q: exit %d, want %d\n%s", args, code, want, out.String())
	}
	w.said.Write(out.Bytes())
	return out.String()
}

func (w *witness) fetched(args []string, stdout, stderr io.Writer) int {
	return Fetch(args, stdout, stderr, w.net)
}

func (w *witness) rechecked(args []string, stdout, stderr io.Writer) int {
	return Recheck(args, stdout, stderr, w.net)
}

func (w *witness) holdsNone(what, text string, secrets map[string]string) {
	w.t.Helper()
	for name, value := range secrets {
		if at := strings.Index(text, value); at >= 0 {
			w.t.Errorf("%s holds %s: …%s…", what, name, text[max(0, at-120):min(len(text), at+len(value)+40)])
		}
	}
}

func (w *witness) query(statement string, into any) {
	w.t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(w.dir, "study.db")+"?mode=ro")
	if err != nil {
		w.t.Fatal(err)
	}
	defer db.Close()
	if err := db.QueryRow(statement).Scan(into); err != nil {
		w.t.Fatal(err)
	}
}

func TestNothingThatARestrictedStudyWritesNamesWhatItHolds(t *testing.T) {
	w := newRestricted(t)
	config := []string{"--config", w.conf}
	with := func(args ...string) []string { return append(append([]string{}, config...), args...) }
	w.ena.AddRun("PRJEB0009", "SRR0000009", "PAIRED",
		enafake.File{Base: "SRR0000009_" + canary + "_R1.fastq.gz", Data: enafake.Gzip(t, enafake.FASTQ(canary, 20, 50, 'A'))},
		enafake.File{Base: "SRR0000009_" + canary + "_R2.fastq.gz", Data: enafake.Gzip(t, enafake.FASTQ(canary, 30, 50, 'C'))})
	w.do(verifier.ExitOK, w.fetched, with("ena:PRJEB0001")...)
	w.do(verifier.ExitOK, w.fetched, with("--json", "ena:PRJEB0001")...)
	w.do(verifier.ExitIncomplete, w.fetched, with("ena:PRJEB0009")...)
	w.do(verifier.ExitIncomplete, w.fetched, with("--json", "ena:PRJEB0009")...)
	contains(t, w.do(verifier.ExitFatal, w.fetched, with("ena:PRJEB0404")...), ": not found\n")

	reads := enafake.Gzip(t, enafake.FASTQ(canary, 20, 50, 'G'))
	file := w.put("clinic/"+canary+"_a.fastq.gz", reads)
	list := w.put("clinic/"+canary+".csv", []byte("path,sample\n"+canary+"_a.fastq.gz,"+canary+"_S1\n"+canary+"_b.fastq.gz,"+canary+"_S2\n"))
	from := []string{"--source", "clinic", "--experiment", canary + "_ward"}
	w.do(verifier.ExitUsage, Adopt, with(append(from, "--manifest", list)...)...)
	w.do(verifier.ExitUsage, Adopt, with(append(from, "--sample", canary, file, filepath.Join(w.dir, canary))...)...)
	w.do(verifier.ExitUsage, Adopt, with(append(from, "--sample", canary, "--md5sum", list, file)...)...)
	w.put("clinic/"+canary+"_b.fastq.gz", reads)
	w.do(verifier.ExitUsage, Adopt, with(append(from, "--manifest", w.put("clinic/headless.csv", []byte(canary+"_a.fastq.gz,"+canary+"\n")))...)...)
	w.do(verifier.ExitOK, Adopt, with(append(from, "--manifest", list)...)...)
	w.do(verifier.ExitOK, Adopt, with(append(from, "--json", "--manifest", list)...)...)
	w.do(verifier.ExitUsage, Adopt, with(append(from, "--sample", canary+"_other", file)...)...)
	made := append(from, "--sample", canary+"_counts", "--format", canary, "--builder", canary, "--builder-version", canary, "--params", canary, w.put("clinic/"+canary+"_counts", []byte(canary)))
	w.do(verifier.ExitIncomplete, Adopt, with(append([]string{"--derived-from", filepath.Join(w.dir, canary)}, made...)...)...)
	made = append([]string{"--derived-from", file}, made...)
	contains(t, w.do(verifier.ExitOK, Adopt, with(made...)...), "  · made by [REDACTED] [REDACTED] from ")
	w.do(verifier.ExitOK, Adopt, with(append([]string{"--json"}, made...)...)...)

	w.do(verifier.ExitOK, w.rechecked, with("--upstream")...)
	w.do(verifier.ExitOK, w.rechecked, with("--upstream", "--json")...)
	w.do(verifier.ExitUsage, w.rechecked, with("--upstream", "ena:PRJEB0404")...)
	w.do(verifier.ExitUsage, w.rechecked, with("--upstream", canary)...)
	w.do(verifier.ExitUsage, w.fetched, with(canary)...)
	w.do(verifier.ExitOK, Status, config...)
	w.do(verifier.ExitOK, Status, with("--json")...)
	w.do(verifier.ExitUsage, Lock, with("--out", filepath.Join(w.dir, "colligo.lock"))...)
	out, names := filepath.Join(w.dir, "manifest.json"), filepath.Join(w.dir, "names.csv")
	w.do(verifier.ExitOK, Manifest, append([]string{"export"}, with("--permissive", "--out", out, "--names", names)...)...)
	tables := []string{filepath.Join(w.dir, "files.tsv"), filepath.Join(w.dir, "files.csv"), filepath.Join(w.dir, "files.json")}
	for _, table := range tables {
		contains(t, w.do(verifier.ExitOK, Export, with("--permissive", "--out", table)...), "! WRITTEN  the table, of a study that is not complete, and beside it the table.custody.json")
	}
	w.do(verifier.ExitUsage, Export, with("--permissive", "--out", w.put("clinic/"+canary+"_sheet.tsv", []byte(canary)))...)
	w.do(verifier.ExitOK, Verify, with("--deep")...)

	if err := os.WriteFile(file, bytes.Replace(reads, reads[40:44], []byte("ACGT"), 1), 0o600); err != nil {
		t.Fatal(err)
	}
	w.ena.RemoveRun("PRJEB0009", "SRR0000009")
	w.do(verifier.ExitFatal, Verify, with("--deep")...)
	w.do(verifier.ExitFatal, Verify, with("--deep", "--json")...)
	w.do(verifier.ExitFatal, Status, config...)
	w.do(verifier.ExitIncomplete, w.rechecked, with("--upstream")...)
	w.do(verifier.ExitFatal, Status, with("--json")...)

	var salt []byte
	w.query(`SELECT value FROM study_meta WHERE key = 'salt'`, &salt)
	var bodies int
	w.query(`SELECT count(body) FROM raw_responses`, &bodies)
	if len(salt) != 32 || bodies != 0 {
		t.Fatalf("a salt of %d bytes and %d bodies", len(salt), bodies)
	}
	secrets := map[string]string{
		"the sentinel": canary, "the study accession": "PRJEB0", "the run": "SRR000000", "the folder": w.dir, "the address": "/vol1/",
		"the salt": hex.EncodeToString(salt), "the salt in base64": base64.StdEncoding.EncodeToString(salt), "the raw salt": string(salt),
	}
	w.holdsNone("what the commands print", w.said.String(), secrets)
	exported, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	w.holdsNone("the manifest", string(exported), secrets)
	if text := string(exported); !strings.Contains(text, `"classification": "restricted"`) || !strings.Contains(text, `"redacted": true`) || strings.Contains(text, `"url"`) || strings.Contains(text, `"params_hash"`) || strings.Count(text, `"blake3_root"`) != 8 {
		t.Errorf("the manifest:\n%s", text)
	}
	m, err := manifest.Read(secret.NewName(out))
	if err != nil {
		t.Fatal(err)
	}
	listed := map[string]string{}
	for _, f := range m.Files {
		listed[f.ID] = f.BLAKE3Root
	}
	for _, table := range tables {
		rows, sidecar := read(t, table), read(t, table+manifest.SidecarSuffix)
		w.holdsNone(filepath.Base(table), rows, secrets)
		w.holdsNone("the sidecar of "+filepath.Base(table), sidecar, secrets)
		for _, f := range m.Files {
			if !strings.Contains(rows, f.Name.String()) || strings.Contains(rows, "://") {
				t.Errorf("%s does not name %s as the manifest does, or has an address", filepath.Base(table), f.Name)
			}
		}
		contains(t, sidecar, `"classification": "restricted"`, `"redacted": true`, `"name": "the table"`)
	}
	if len(m.Derived) != 1 || listed[m.Derived[0].ID] == "" || len(m.Derived[0].Parents) != 1 || listed[m.Derived[0].Parents[0].ID] != m.Derived[0].Parents[0].BLAKE3Root {
		t.Errorf("the manifest does not say by their ids which file was made and from which: %+v", m.Derived)
	}
	if err := filepath.WalkDir(w.dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err == nil && info.Mode().Perm()&0o077 != 0 && path != w.conf && !strings.HasPrefix(path, filepath.Join(w.dir, "clinic")) && path != filepath.Join(w.dir, "manifest.json") {
			t.Errorf("%s has the mode %v", path, info.Mode())
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}

	attested, err := manifest.Attest(context.Background(), secret.NewName(out), secret.NewName(w.dir), manifest.AttestOptions{Names: secret.NewName(names)})
	if err != nil {
		t.Fatal(err)
	}
	if n := attested.Counts(); n[manifest.Conforming] != 6 || n[manifest.Diverging] != 1 {
		t.Errorf("attested %v", n)
	}
	for _, f := range attested.Files {
		w.holdsNone("the attestation", f.File.Name.String()+f.File.Sample+f.File.Experiment+f.Reason, secrets)
	}
}

func TestARestrictedStudyIsOpenedOnlyWithItsNameAndNoDebugLog(t *testing.T) {
	for what, c := range map[string]struct {
		toml, level, folder, says string
		args                      []string
	}{
		"--debug":            {toml: restrictedStudy, args: []string{"--debug"}, says: "no debug log"},
		"COLLIGO_LOG_LEVEL":  {toml: restrictedStudy, level: "debug", says: "no debug log"},
		"no name":            {toml: strings.Replace(restrictedStudy, "name = \"trial\"\n", "", 1), says: "[study] name"},
		"a synced folder":    {toml: restrictedStudy, folder: ".", says: "--allow-synced-path"},
		"a folder of others": {toml: strings.Replace(restrictedStudy, "study.db", "open/study.db", 1), says: "--allow-insecure-permissions"},
	} {
		t.Run(what, func(t *testing.T) {
			w := newRestricted(t)
			if err := os.WriteFile(w.conf, []byte(c.toml), 0o600); err != nil {
				t.Fatal(err)
			}
			w.put("open/x", nil)
			t.Setenv("COLLIGO_LOG_LEVEL", c.level)
			if c.folder != "" {
				t.Setenv("COLLIGO_SYNC_DIRS", "/nowhere"+string(filepath.ListSeparator)+w.dir)
			}
			if said := w.do(verifier.ExitUsage, w.fetched, append([]string{"--config", w.conf, "ena:PRJEB0001"}, c.args...)...); !strings.Contains(said, c.says) {
				t.Errorf("it says %s", said)
			}
			if _, err := os.Stat(filepath.Join(w.dir, "study.db")); err == nil {
				t.Error("a database was created")
			}
		})
	}
	w := newRestricted(t)
	t.Setenv("COLLIGO_SYNC_DIRS", w.dir)
	if err := os.Chmod(w.dir, 0o755); err != nil {
		t.Fatal(err)
	}
	said := w.do(verifier.ExitOK, w.fetched, "--config", w.conf, "--allow-synced-path", "--allow-insecure-permissions", "ena:PRJEB0001")
	contains(t, said, "as allowed by --allow-synced-path", "as allowed by --allow-insecure-permissions")
	var shape string
	w.query(`SELECT argv_shape FROM tool_runs`, &shape)
	contains(t, shape, "--allow-synced-path", "--allow-insecure-permissions")
}

func TestWhatComesOutOfARestrictedStudyStaysOutOfACloud(t *testing.T) {
	w := newRestricted(t)
	w.do(verifier.ExitOK, w.fetched, "--config", w.conf, "ena:PRJEB0001")
	cloud, other := t.TempDir(), t.TempDir()
	t.Setenv("COLLIGO_SYNC_DIRS", cloud)
	export := func(want int, args ...string) string {
		return w.do(want, Manifest, append([]string{"export", "--config", w.conf}, args...)...)
	}
	contains(t, export(verifier.ExitUsage, "--out", filepath.Join(cloud, "m.json")), "copied to a cloud")
	contains(t, export(verifier.ExitUsage, "--out", filepath.Join(w.dir, "m.json"), "--names", filepath.Join(cloud, "n.csv")), "copied to a cloud")
	contains(t, w.do(verifier.ExitUsage, Export, "--config", w.conf, "--out", filepath.Join(cloud, "files.tsv")), "copied to a cloud")
	contains(t, w.do(verifier.ExitOK, Export, "--config", w.conf, "--out", filepath.Join(other, "files.tsv")), "outside the folder of a restricted study")
	if left, err := os.ReadDir(cloud); err != nil || len(left) != 0 {
		t.Errorf("%d files went there (%v)", len(left), err)
	}
	contains(t, export(verifier.ExitOK, "--out", filepath.Join(other, "m.json")), "outside the folder of a restricted study")
	if said := export(verifier.ExitOK, "--out", filepath.Join(w.dir, "m.json")); strings.Contains(said, "outside") {
		t.Errorf("inside it, it says %s", said)
	}
}

func TestARestrictedStudyAsksOnlyTheHostsOfItsSources(t *testing.T) {
	w := newRestricted(t)
	net := watch(t, w.cli)
	fetch := func(args []string, stdout, stderr io.Writer) int {
		return fetchFrom(nil, args, stdout, stderr, nil)
	}
	w.do(verifier.ExitOK, fetch, "--config", w.conf, "ena:PRJEB0001")
	w.do(verifier.ExitOK, Status, "--config", w.conf)
	w.do(verifier.ExitOK, Verify, "--config", w.conf, "--deep")
	if said := w.do(verifier.ExitFatal, fetch, "--config", w.conf, "ena:PRJEB0403"); strings.Contains(said, "PRJEB0403") || !strings.Contains(said, "https://www.ebi.ac.uk/[REDACTED]: access refused (status 403); check the credential, or try again later when the source is public") {
		t.Errorf("a refusal says %s", said)
	}
	allowed := ena.New().Hosts()
	declared := func(host string) bool {
		return slices.ContainsFunc(allowed, func(domain string) bool { return host == domain || strings.HasSuffix(host, "."+domain) })
	}
	if len(net.asked) == 0 {
		t.Fatal("nothing was asked")
	}
	for host := range net.asked {
		if !declared(host) {
			t.Errorf("asked %s, which is none of %v", host, allowed)
		}
	}
}

func TestAPanicOfACommandIsAFatalErrorWithoutItsMessage(t *testing.T) {
	c := newCLI(t, publicENA)
	if code, out, said := c.fetch("--config", c.conf, "ena:PRJEB0001"); code != verifier.ExitOK {
		t.Fatalf("exit %d\n%s%s", code, out, said)
	}
	var said bytes.Buffer
	code := Run("status", []string{"--config", c.conf}, panics{}, &said)
	if code != verifier.ExitFatal || strings.Contains(said.String(), canary) || !strings.Contains(said.String(), "colligo status: ") {
		t.Errorf("exit %d: %s", code, said.String())
	}
}

type panics struct{}

func (panics) Write([]byte) (int, error) { panic(canary) }
