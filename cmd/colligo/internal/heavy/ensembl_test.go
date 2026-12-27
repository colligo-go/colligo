package heavy

import (
	"bytes"
	"crypto/md5"
	"fmt"
	"maps"
	"math/bits"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/colligo-go/colligo/internal/verifier"
	"github.com/colligo-go/colligo/source/ensembl"
)

type checksummed map[string][]byte

func (c checksummed) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	data, ok := c[req.URL.Path]
	if folder, base := path.Split(req.URL.Path); base == "CHECKSUMS" {
		data = c.listOf(folder)
		ok = len(data) > 0
	}
	if !ok {
		http.NotFound(w, req)
		return
	}
	w.Header().Set("ETag", fmt.Sprintf(`"%x"`, md5.Sum(data)))
	http.ServeContent(w, req, "", time.Time{}, bytes.NewReader(data))
}

func (c checksummed) listOf(folder string) []byte {
	var list bytes.Buffer
	for _, at := range slices.Sorted(maps.Keys(c)) {
		if in, name := path.Split(at); in == folder {
			fmt.Fprintf(&list, "%s %s\n", sumOf(c[at]), name)
		}
	}
	return list.Bytes()
}

func sumOf(data []byte) string {
	var sum uint16
	for _, b := range data {
		sum = bits.RotateLeft16(sum, -1) + uint16(b)
	}
	return fmt.Sprintf("%05d %d", sum, (len(data)+1023)/1024)
}

const (
	ensemblGTF    = "/pub/release-116/gtf/homo_sapiens/Homo_sapiens.GRCh38.116.gtf.gz"
	ensemblGenome = "/pub/release-116/fasta/homo_sapiens/dna/Homo_sapiens.GRCh38.dna.primary_assembly.fa.gz"
)

func ensemblRelease(t *testing.T) checksummed {
	t.Helper()
	return checksummed{
		ensemblGTF:    gzipped(t, "#!genome-build GRCh38.p14\n#!genome-version GRCh38\n1\thavana\tgene\t11869\t14409\t.\t+\t.\tgene_id \"ENSG00000290825\"; gene_biotype \"lncRNA\";\n"),
		ensemblGenome: gzipped(t, ">1 dna:chromosome chromosome:GRCh38:1:1:10:1 REF\nACGTACGTNN\n"),
	}
}

func TestAReleaseOfEnsemblIsHeldToItsSumOf16BitsAndToTheDeclaration(t *testing.T) {
	c := referenceCLI(t, ensembl.New(), ensemblRelease(t))
	c.reference("ensembl", "release = \"Ensembl 116\"\nassembly = \"GRCh38\"\n")
	code, stdout, stderr := c.fetch("--config", c.conf, "ensembl:Homo_sapiens-116")
	if code != verifier.ExitOK {
		t.Fatalf("exit %d\n%s%s", code, stdout, stderr)
	}
	contains(t, stdout, "colligo fetch ensembl:homo_sapiens-116 (homo_sapiens-116): 2 of 2 files done\n",
		"Homo_sapiens.GRCh38.116.gtf.gz: gtf, GRCh38, release Ensembl 116, confirmed\n",
		"Homo_sapiens.GRCh38.dna.primary_assembly.fa.gz: fasta, GRCh38, release Ensembl 116, confirmed\n",
		"the source publishes only a sum of 16 bits for 2 of them")
	if _, err := os.Stat(filepath.Join(c.dir, "ensembl", "homo_sapiens-116", "Homo_sapiens.GRCh38.116.gtf.gz")); err != nil {
		t.Error(err)
	}
	if code, stdout, stderr := c.recheck("ensembl:homo_sapiens-116"); code != verifier.ExitOK || !strings.Contains(stdout, "2 of 2 files as the source declares them") {
		t.Errorf("recheck: exit %d\n%s%s", code, stdout, stderr)
	}
	lock := filepath.Join(c.dir, "colligo.lock")
	if code, stdout, stderr := c.lock("--out", lock); code != verifier.ExitOK {
		t.Fatalf("lock: exit %d\n%s%s", code, stdout, stderr)
	}
	if pinned, err := os.ReadFile(lock); err != nil || strings.Count(string(pinned), " release=ensembl-116") != 2 {
		t.Errorf("the lock does not pin the release (%v)\n%s", err, pinned)
	}
}

func TestAReleaseOfEnsemblThatIsNotTheDeclaredOneIsFatal(t *testing.T) {
	for lines, says := range map[string]string{
		"release = \"ensembl-115\"\n": "[reference] release declares Ensembl 115, and this is Ensembl 116; nothing of it was downloaded",
		"release = \"44\"\n":          "[reference] release declares GENCODE 44, and this is Ensembl 116",
		"assembly = \"GRCh37\"\n":     "[reference] assembly declares GRCh37, and this is GRCh38; nothing of it was downloaded",
	} {
		c := referenceCLI(t, ensembl.New(), ensemblRelease(t))
		c.reference("ensembl", lines)
		if code, stdout, stderr := c.fetch("--config", c.conf, "ensembl:homo_sapiens-116"); code != verifier.ExitFatal || !strings.Contains(stdout+stderr, says) {
			t.Errorf("%s: exit %d\n%s%s", lines, code, stdout, stderr)
		}
	}
}

func TestAnArgumentThatIsNoReleaseSaysHowOneIsWritten(t *testing.T) {
	c := referenceCLI(t, ensembl.New(), ensemblRelease(t))
	for arg, says := range map[string]string{
		"ensembl:":       `"ensembl:" does not say what to take, such as ensembl:homo_sapiens-116`,
		"ensembl:116":    "the accession is not a species and a release of Ensembl, such as homo_sapiens-116",
		"ensemble:human": "a release of a reference is written gencode:44, ensembl:homo_sapiens-116 or dfam:4.0",
	} {
		if code, stdout, stderr := c.fetch("--config", c.conf, arg); code != verifier.ExitUsage || !strings.Contains(stdout+stderr, says) {
			t.Errorf("%s: exit %d\n%s%s", arg, code, stdout, stderr)
		}
	}
	code, stdout, stderr := c.fetch("--config", c.conf, "ensembl:homo_sapiens-117")
	if code != verifier.ExitFatal || !strings.Contains(stdout+stderr, "publishes no checksum of an annotation before release 72") {
		t.Errorf("a release to come: exit %d\n%s%s", code, stdout, stderr)
	}
}
