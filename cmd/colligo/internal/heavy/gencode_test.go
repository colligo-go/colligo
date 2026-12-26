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
	"strings"
	"testing"
	"time"

	"github.com/colligo-go/colligo/internal/manifest"
	"github.com/colligo-go/colligo/internal/verifier"
	"github.com/colligo-go/colligo/secret"
	"github.com/colligo-go/colligo/source/gencode"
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
	c := newCLI(t, "[study]\nname = \"ref\"\ndb = \"study.db\"\n\n[sources.gencode]\nclassification = \"public\"\n")
	srv := httptest.NewServer(gencodeRelease{
		"gencode.v44.annotation.gtf.gz":        gzipped(t, "##description: evidence-based annotation of the human genome (GRCh38), version 44 (Ensembl 110)\n##provider: GENCODE\nchr1\tHAVANA\tgene\t11869\t14409\t.\t+\t.\tgene_id \"ENSG00000290825.1\"; gene_type \"lncRNA\";\n"),
		"GRCh38.primary_assembly.genome.fa.gz": gzipped(t, ">chr1 1\nACGTACGTNN\n"),
	})
	t.Cleanup(srv.Close)
	net, err := transport.New(gencode.New().Hosts(),
		transport.WithHTTPClient(&http.Client{Transport: toServer{host: strings.TrimPrefix(srv.URL, "http://"), next: srv.Client().Transport}}),
		transport.WithDefaultRate(1000),
		transport.WithRate("ebi.ac.uk", 1000),
		transport.WithMaxAttempts(1),
	)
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
	contains(t, stdout, "INCOMPLETE  nothing confirms the release of a reference  exit 0 (3 with --require-complete)\n")
}

func TestFetchOfAGencodeReleaseNamesEachAssetWithItsConfidence(t *testing.T) {
	c := gencodeCLI(t)
	code, stdout, stderr := c.fetch("--config", c.conf, "gencode:44")
	if code != verifier.ExitIncomplete {
		t.Fatalf("exit %d: nothing confirms these synthetic files as release 44, so the run is blocking\n%s\n%s", code, stdout, stderr)
	}
	for _, want := range []string{
		"2 of 2 files done",
		"release not confirmed: nothing in the file confirms that it is GENCODE 44",
		"gencode.v44.annotation.gtf.gz: gtf, GRCh38, release GENCODE 44, inferred",
		"GRCh38.primary_assembly.genome.fa.gz: fasta, GRCh38, release GENCODE 44, inferred",
		"nothing in a file above confirms its release, and running colligo fetch again will not change that",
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
