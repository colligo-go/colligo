package heavy

import (
	"bytes"
	"compress/gzip"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/colligo-go/colligo/internal/manifest"
	"github.com/colligo-go/colligo/internal/verifier"
	"github.com/colligo-go/colligo/secret"
	"github.com/colligo-go/colligo/source"
	"github.com/colligo-go/colligo/source/dfam"
	"github.com/colligo-go/colligo/source/ensembl"
	"github.com/colligo-go/colligo/source/gencode"
	"github.com/colligo-go/colligo/source/pdb"
	"github.com/colligo-go/colligo/transport"
)

type gencodeRelease map[string][]byte

func (r gencodeRelease) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	base := path.Base(req.URL.Path)
	if base == "MD5SUMS" {
		for name, data := range r {
			sum := md5.Sum(data)
			fmt.Fprintf(w, "%s  %s\n", hex.EncodeToString(sum[:]), name)
		}
		return
	}
	data, ok := r[base]
	if !ok {
		http.NotFound(w, req)
		return
	}
	w.Header().Set("ETag", fmt.Sprintf(`"%x"`, md5.Sum(data)))
	http.ServeContent(w, req, "", time.Time{}, bytes.NewReader(data))
}

type toServer struct {
	host string
	next http.RoundTripper
}

func (t toServer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.URL.Scheme, r.URL.Host, r.Host = "http", t.host, t.host
	return t.next.RoundTrip(r)
}

func gzipped(t *testing.T, plain string) []byte {
	t.Helper()
	var b bytes.Buffer
	w := gzip.NewWriter(&b)
	if _, err := io.WriteString(w, plain); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func gencodeCLI(t *testing.T) *cli {
	t.Helper()
	return gencodeCLIOf(t, "(GRCh38), version 44 (Ensembl 110)")
}

func gencodeCLIOf(t *testing.T, header string) *cli {
	t.Helper()
	return releaseCLI(t, "44", header)
}

func releaseCLI(t *testing.T, number, header string) *cli {
	t.Helper()
	return referenceCLI(t, gencode.New(), gencodeRelease{
		"gencode.v" + number + ".annotation.gtf.gz": gzipped(t, "##description: evidence-based annotation of the human genome "+header+"\n##provider: GENCODE\nchr1\tHAVANA\tgene\t11869\t14409\t.\t+\t.\tgene_id \"ENSG00000290825.1\"; gene_type \"lncRNA\";\n"),
		"GRCh38.primary_assembly.genome.fa.gz":      gzipped(t, ">chr1 1\nACGTACGTNN\n"),
	})
}

type withdrawable struct {
	http.Handler
	withdrawn bool
}

func (s *withdrawable) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	if s.withdrawn {
		http.NotFound(w, req)
		return
	}
	s.Handler.ServeHTTP(w, req)
}

func TestAReferenceThatItsSourceNoLongerListsIsNoticed(t *testing.T) {
	for asked, of := range map[string]struct {
		adapter           source.Source
		server            http.Handler
		unit, id, spelled string
	}{
		"gencode:44": {gencode.New(), gencodeRelease{
			"gencode.v44.annotation.gtf.gz":        gzipped(t, "##description: evidence-based annotation of the human genome (GRCh38), version 44 (Ensembl 110)\n##provider: GENCODE\nchr1\tHAVANA\tgene\t11869\t14409\t.\t+\t.\tgene_id \"ENSG00000290825.1\"; gene_type \"lncRNA\";\n"),
			"GRCh38.primary_assembly.genome.fa.gz": gzipped(t, ">chr1 1\nACGTACGTNN\n"),
		}, "release", "GENCODE 44", "v44"},
		"ensembl:homo_sapiens-116": {ensembl.New(), ensemblRelease(t), "release", "homo_sapiens-116", "Homo_sapiens-116"},
		"dfam:4.0":                 {dfam.New(), withMD5Beside{"Dfam-RepeatMasker.lib.gz": gzipped(t, ">5S#rRNA @Vertebrata_vertebrates [S:40,50]\nGTCTACGGCCATACC\n")}, "release", "Dfam 4.0", "4.0"},
		"pdb:1HHB": {pdb.New(), &archive{
			revisions: map[string]string{"1HHB": "1.1"},
			files:     map[string][]byte{fileOf("1HHB", "1.1"): aStructure(t, "1HHB", "1.1")},
		}, "entry", "1HHB", "pdb_00001hhb"},
	} {
		t.Run(asked, func(t *testing.T) {
			server := &withdrawable{Handler: of.server}
			c := referenceCLI(t, of.adapter, server)
			atFirst, stdout, stderr := c.fetch("--config", c.conf, asked)
			if !strings.Contains(stdout, "files done\n") {
				t.Fatalf("exit %d\n%s%s", atFirst, stdout, stderr)
			}
			server.withdrawn = true
			for name, ask := range map[string]func() (int, string, string){
				"recheck": func() (int, string, string) { return c.recheck() },
				"fetch":   func() (int, string, string) { return c.fetch("--config", c.conf, asked) },
			} {
				if code, stdout, stderr := ask(); code != verifier.ExitIncomplete || !strings.Contains(stdout, "  ✗ "+of.id+"  the source no longer lists it") {
					t.Errorf("%s: exit %d\n%s%s", name, code, stdout, stderr)
				}
			}
			_, stdout, _ = c.status("--config", c.conf)
			contains(t, stdout, "; 1 "+of.unit+" the source no longer lists: "+of.id+"\n", "INCOMPLETE  the source no longer lists part of the study  ")

			server.withdrawn = false
			c.recheck()
			if code, stdout, stderr := c.fetch("--config", c.conf, asked); code != atFirst {
				t.Errorf("the source lists it again: exit %d, want %d\n%s%s", code, atFirst, stdout, stderr)
			}
			if _, stdout, _ := c.status("--config", c.conf); strings.Contains(stdout, "no longer") {
				t.Errorf("status, when the source lists it again:\n%s", stdout)
			}

			server.withdrawn = true
			id, accession, _ := strings.Cut(asked, ":")
			if strings.Contains(accession, ".") {
				accession = strconv.Quote(accession)
			}
			c.reference(id, "\n[experiments."+accession+"]\nleft_out = [\""+of.spelled+": withdrawn\"]\n")
			for name, ask := range map[string]func() (int, string, string){
				"recheck": func() (int, string, string) { return c.recheck() },
				"fetch":   func() (int, string, string) { return c.fetch("--config", c.conf, asked) },
			} {
				if code, stdout, stderr := ask(); code != verifier.ExitOK || !strings.Contains(stdout, "  – "+of.id+"  left out by the configuration: withdrawn\n") {
					t.Errorf("%s without it: exit %d\n%s%s", name, code, stdout, stderr)
				}
			}
		})
	}
}

func TestAReferenceGoesWithoutItselfOrAFileOfIt(t *testing.T) {
	c := gencodeCLI(t)
	for _, entry := range []string{"45", "SRR0000002", "4HHB"} {
		c.reference("gencode", "\n[experiments.44]\nleft_out = [\"gencode.v44.annotation.gtf.gz: not used\", \""+entry+": withdrawn\"]\n")
		code, stdout, stderr := c.fetch("--config", c.conf, "gencode:44")
		if code != verifier.ExitUsage || !strings.Contains(stderr, "left_out of argument 1: entry 2 is neither 44 nor the name of a file: ") {
			t.Errorf("%s: exit %d\n%s%s", entry, code, stdout, stderr)
		}
	}
}

func referenceCLI(t *testing.T, adapter source.Source, server http.Handler) *cli {
	t.Helper()
	c := newCLI(t, "[study]\nname = \"ref\"\ndb = \"study.db\"\n\n[sources."+adapter.ID()+"]\nclassification = \"public\"\n")
	srv := httptest.NewServer(server)
	t.Cleanup(srv.Close)
	opts := []transport.Option{
		transport.WithHTTPClient(&http.Client{Transport: toServer{host: strings.TrimPrefix(srv.URL, "http://"), next: srv.Client().Transport}}),
		transport.WithDefaultRate(1000),
		transport.WithMaxAttempts(1),
	}
	for _, host := range adapter.Hosts() {
		opts = append(opts, transport.WithRate(host, 1000))
	}
	net, err := transport.New(adapter.Hosts(), opts...)
	if err != nil {
		t.Fatal(err)
	}
	c.net = net
	return c
}

func TestTheConfigurationOfAReleaseHoldsForEverySpellingOfIt(t *testing.T) {
	c := gencodeCLI(t)
	c.fetch("--config", c.conf, "gencode:44")
	toml := "[study]\nname = \"ref\"\ndb = \"study.db\"\n\n[sources.gencode]\nclassification = \"public\"\n\n[reference]\nassets = [\"gtf\"]\n\n[experiments.44]\nleft_out = [\"GRCh38.primary_assembly.genome.fa.gz: only the annotation is used\"]\n"
	if err := os.WriteFile(c.conf, []byte(toml), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, spelling := range []string{"gencode:44", "gencode:v44", "gencode:GENCODE 44"} {
		_, stdout, stderr := c.fetch("--config", c.conf, spelling)
		if !strings.HasPrefix(stdout, "colligo fetch gencode:44 (GENCODE 44): 1 of 1 files done, without GRCh38.primary_assembly.genome.fa.gz\n") {
			t.Errorf("%s:\n%s%s", spelling, stdout, stderr)
		}
		_, stdout, _ = c.status("--config", c.conf)
		contains(t, stdout, "gencode:44  incomplete: 1 file (1 declared by the source, without GRCh38.primary_assembly.genome.fa.gz) → 1 downloaded → 1 verified\n")
	}
	_, stdout, _ := c.status("--config", c.conf)
	contains(t, stdout, "INCOMPLETE  a reference is not the file that its release was published with  exit 0 (3 with --require-complete)\n")
}

func TestFetchOfAGencodeReleaseNamesEachAssetWithItsConfidence(t *testing.T) {
	c := gencodeCLI(t)
	code, stdout, stderr := c.fetch("--config", c.conf, "gencode:44")
	if code != verifier.ExitIncomplete {
		t.Fatalf("exit %d: release 44 was published with other files than these synthetic ones, so the run is blocking\n%s\n%s", code, stdout, stderr)
	}
	for _, want := range []string{
		"2 of 2 files done",
		"release not confirmed: the source published GENCODE 44 with another MD5 for this file, so only the directory it was downloaded from says that it is of this release",
		"gencode.v44.annotation.gtf.gz: gtf, GRCh38, release GENCODE 44, inferred",
		"GRCh38.primary_assembly.genome.fa.gz: fasta, GRCh38, release GENCODE 44, inferred",
		"but a file above is not the one that its release was published with, and running colligo fetch again will not change that",
	} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("no %q in:\n%s", want, stdout)
		}
	}
	code, stdout, _ = c.fetch("--config", c.conf, "--json", "gencode:44")
	var doc struct {
		Experiments []struct {
			Assets []struct {
				Kind       string `json:"kind"`
				Assembly   string `json:"assembly"`
				Release    string `json:"release"`
				Confidence string `json:"confidence"`
			} `json:"assets"`
		} `json:"experiments"`
	}
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		t.Fatalf("%v\n%s", err, stdout)
	}
	if code != verifier.ExitIncomplete || len(doc.Experiments) != 1 || len(doc.Experiments[0].Assets) != 2 {
		t.Fatalf("exit %d, %+v", code, doc)
	}
	for _, a := range doc.Experiments[0].Assets {
		if a.Assembly != "GRCh38" || a.Release != "GENCODE 44" || a.Confidence != "inferred" || (a.Kind != "gtf" && a.Kind != "fasta") {
			t.Fatalf("asset %+v", a)
		}
	}
}

func TestAReleaseThatColligoHasNoTableOfEndsComplete(t *testing.T) {
	c := releaseCLI(t, "45", "(GRCh38), version 45 (Ensembl 111)")
	code, stdout, stderr := c.fetch("--config", c.conf, "gencode:45")
	if code != verifier.ExitOK {
		t.Fatalf("exit %d\n%s%s", code, stdout, stderr)
	}
	contains(t, stdout, "gencode.v45.annotation.gtf.gz: gtf, GRCh38, release GENCODE 45, confirmed\n", "GRCh38.primary_assembly.genome.fa.gz: fasta, GRCh38, release GENCODE 45, confirmed\n")
	if code, stdout, _ := c.status("--config", c.conf, "--require-complete"); code != verifier.ExitOK {
		t.Errorf("status: exit %d\n%s", code, stdout)
	}
	lock := filepath.Join(c.dir, "colligo.lock")
	if code, stdout, stderr := c.lock("--out", lock); code != verifier.ExitOK {
		t.Fatalf("exit %d\n%s%s", code, stdout, stderr)
	}
	if pinned, err := os.ReadFile(lock); err != nil || strings.Count(string(pinned), " release=gencode-45") != 2 {
		t.Errorf("the lock does not pin the release (%v)\n%s", err, pinned)
	}
}

func TestTheManifestAndTheLockOfAStudyCarryTheCoordinatesOfItsGenome(t *testing.T) {
	c := gencodeCLI(t)
	c.fetch("--config", c.conf, "gencode:44")
	out := filepath.Join(c.dir, "m.json")
	if code, stdout, stderr := c.manifest("--out", out, "--permissive"); code != verifier.ExitOK {
		t.Fatalf("exit %d\n%s%s", code, stdout, stderr)
	}
	m, err := manifest.Read(secret.NewName(out))
	if err != nil || len(m.References) != 2 {
		t.Fatalf("%+v (%v)", m.References, err)
	}
	lock := filepath.Join(c.dir, "colligo.lock")
	if code, stdout, stderr := c.lock("--out", lock); code != verifier.ExitOK {
		t.Fatalf("exit %d\n%s%s", code, stdout, stderr)
	}
	data, err := os.ReadFile(lock)
	if err != nil {
		t.Fatal(err)
	}
	pinned := string(data)
	for _, r := range m.References {
		digests := " seqcol=" + r.SeqcolDigest + " coord=" + r.CoordDigest + "\n"
		if r.ChromosomeNaming != "ucsc" || r.Kind == "fasta" && (r.CoordDigest == "" || !strings.Contains(pinned, digests)) || r.Kind == "gtf" && r.SeqcolDigest+r.CoordDigest != "" {
			t.Errorf("%+v\n%s", r, pinned)
		}
	}
}

func (c *cli) reference(id, lines string) {
	c.t.Helper()
	toml := "[study]\nname = \"ref\"\ndb = \"study.db\"\n\n[sources." + id + "]\nclassification = \"public\"\n\n[reference]\n" + lines
	if err := os.WriteFile(c.conf, []byte(toml), 0o644); err != nil {
		c.t.Fatal(err)
	}
}

func TestAReferenceThatIsNotTheDeclaredOneIsFatalAndNothingIsDownloaded(t *testing.T) {
	for lines, says := range map[string]string{
		"release = \"45\"\n":      "[reference] release declares GENCODE 45, and this is GENCODE 44; nothing of it was downloaded",
		"release = \"M44\"\n":     "[reference] release declares GENCODE M44, and this is GENCODE 44",
		"assembly = \"GRCh37\"\n": "[reference] assembly declares GRCh37, and this is GRCh38; nothing of it was downloaded",
	} {
		c := gencodeCLI(t)
		c.reference("gencode", lines)
		if code, stdout, stderr := c.fetch("--config", c.conf, "gencode:44"); code != verifier.ExitFatal || !strings.Contains(stdout+stderr, says) {
			t.Errorf("%s: exit %d\n%s%s", lines, code, stdout, stderr)
		}
		if _, err := os.Stat(filepath.Join(c.dir, "gencode")); !os.IsNotExist(err) {
			t.Errorf("%s: the experiment has a folder (%v)", lines, err)
		}
		c.reference("gencode", "release = \"GENCODE 44\"\nassembly = \"grch38\"\n")
		if code, stdout, stderr := c.fetch("--config", c.conf, "gencode:44"); code != verifier.ExitIncomplete || strings.Contains(stderr, "configuration changed") || !strings.Contains(stdout, "2 of 2 files done") {
			t.Errorf("after the correction: exit %d\n%s%s", code, stdout, stderr)
		}
	}
	c := gencodeCLI(t)
	c.reference("gencode", "release = \"GRCh38\"\n")
	if code, _, stderr := c.fetch("--config", c.conf, "gencode:44"); code != verifier.ExitUsage || !strings.Contains(stderr, "[reference] release is not one of GENCODE") {
		t.Errorf("exit %d\n%s", code, stderr)
	}
}

func TestAHeaderOfAnotherReleaseIsFatal(t *testing.T) {
	for header, says := range map[string]string{
		"(GRCh38), version 45 (Ensembl 111)": "its header says release GENCODE 45, and it was downloaded as GENCODE 44",
		"(GRCh37), version 44 (Ensembl 110)": "its header says assembly GRCh37, and it was downloaded as GRCh38",
	} {
		c := gencodeCLIOf(t, header)
		code, stdout, stderr := c.fetch("--config", c.conf, "gencode:44")
		if code != verifier.ExitFatal || !strings.Contains(stdout+stderr, says) {
			t.Errorf("exit %d\n%s%s", code, stdout, stderr)
		}
		if _, stdout, _ := c.status("--config", c.conf); !strings.Contains(stdout, "reference_mismatch") {
			t.Errorf("status does not say it\n%s", stdout)
		}
	}
}

func TestAChangeOfTheDeclaredReferenceStopsAStudyUntilItIsAccepted(t *testing.T) {
	c := gencodeCLI(t)
	c.reference("gencode", "release = \"44\"\n")
	c.fetch("--config", c.conf, "gencode:44")
	step, _, exit := c.lastRun()
	c.reference("gencode", "assets = [\"gtf\"]\n")
	code, stdout, stderr := c.fetch("--config", c.conf, "gencode:44")
	if code != verifier.ExitIncomplete || stdout != "" || !strings.Contains(stderr, ": [reference] release, [reference] assets; with another [reference] release") {
		t.Fatalf("exit %d\n%s%s", code, stdout, stderr)
	}
	if s, _, e := c.lastRun(); s != step || e != exit {
		t.Fatalf("a run that was refused is recorded: %s %d", s, e)
	}
	if code, stdout, stderr = c.fetch("--config", c.conf, "--permissive", "gencode:44"); code != verifier.ExitOK || !strings.Contains(stderr, "the configuration changed since the last fetch or adopt") {
		t.Fatalf("exit %d\n%s%s", code, stdout, stderr)
	}
	if _, stdout, stderr = c.fetch("--config", c.conf, "gencode:44"); strings.Contains(stderr, "reference") || stdout == "" {
		t.Fatalf("it was accepted already\n%s%s", stdout, stderr)
	}
}
