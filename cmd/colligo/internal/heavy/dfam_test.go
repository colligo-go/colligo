package heavy

import (
	"bytes"
	"crypto/md5"
	"fmt"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/colligo-go/colligo/internal/verifier"
	"github.com/colligo-go/colligo/source/dfam"
)

type withMD5Beside map[string][]byte

func (b withMD5Beside) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	file, isList := strings.CutSuffix(path.Base(req.URL.Path), ".md5")
	data, ok := b[file]
	if !ok {
		http.NotFound(w, req)
		return
	}
	sum := fmt.Sprintf("%x", md5.Sum(data))
	if isList {
		fmt.Fprintf(w, "%s  %s\n", sum, file)
		return
	}
	w.Header().Set("ETag", `"`+sum+`"`)
	http.ServeContent(w, req, "", time.Time{}, bytes.NewReader(data))
}

func dfamCLI(t *testing.T) *cli {
	t.Helper()
	return referenceCLI(t, dfam.New(), withMD5Beside{
		"Dfam-RepeatMasker.lib.gz":   gzipped(t, ">5S#rRNA @Vertebrata_vertebrates [S:40,50]\nGTCTACGGCCATACC\n"),
		"Dfam-curated_only-1.hmm.gz": gzipped(t, "#   Release: Dfam_4.0\nHMMER3/f\n"),
	})
}

func TestALibraryOfRepeatsIsAReferenceOfNoGenome(t *testing.T) {
	c := dfamCLI(t)
	c.reference("dfam", "release = \"GENCODE 44\"\nassembly = \"GRCh38\"\n")
	code, stdout, stderr := c.fetch("--config", c.conf, "dfam:4.0", "dfam:Dfam_4.0-hmm")
	if code != verifier.ExitOK {
		t.Fatalf("exit %d: a library has no assembly, so [reference] says nothing of it\n%s%s", code, stdout, stderr)
	}
	contains(t, stdout, "colligo fetch dfam:4.0 (Dfam 4.0): 1 of 1 files done\n", "  Dfam-RepeatMasker.lib.gz: fasta, release Dfam 4.0, confirmed\n", "colligo fetch dfam:4.0-hmm (Dfam 4.0-hmm): 1 of 1 files done\n")
	const unread = "  ! 1 file is in a format colligo does not read (hmm): only the hashes are kept, and the content was not checked\n"
	contains(t, stdout, unread)
	if _, stdout, _ := c.status("--config", c.conf); !strings.Contains(stdout, unread+"open discrepancies: 0 fatal") || !strings.Contains(stdout, "custody: 2 verified") {
		t.Errorf("status says that the content was not checked:\n%s", stdout)
	}
	if _, stdout, _ := c.fetch("--config", c.conf, "--json", "dfam:4.0", "dfam:4.0-hmm"); strings.Count(stdout, `"content_checked": true`) != 1 || strings.Count(stdout, `"content_checked": false`) != 1 {
		t.Errorf("one content was read and the other was not:\n%s", stdout)
	}
	if strings.Contains(stdout, "hmm.gz: ") {
		t.Errorf("a file of no kind of asset is told as one:\n%s", stdout)
	}
	for _, file := range []string{"Dfam_4.0/Dfam-RepeatMasker.lib.gz", "Dfam_4.0-hmm/Dfam-curated_only-1.hmm.gz"} {
		if _, err := os.Stat(filepath.Join(c.dir, "dfam", filepath.FromSlash(file))); err != nil {
			t.Error(err)
		}
	}
	lock := filepath.Join(c.dir, "colligo.lock")
	if code, stdout, stderr := c.lock("--out", lock); code != verifier.ExitOK {
		t.Fatalf("lock: exit %d\n%s%s", code, stdout, stderr)
	}
	if pinned, err := os.ReadFile(lock); err != nil || strings.Count(string(pinned), " release=dfam-4.0") != 1 {
		t.Errorf("the lock pins the release of the library, and the other file has none (%v)\n%s", err, pinned)
	}
	if code, stdout, stderr := c.verify("--config", c.conf, "--deep"); code != verifier.ExitOK {
		t.Errorf("verify: exit %d\n%s%s", code, stdout, stderr)
	}
	if code, stdout, stderr := c.recheck(); code != verifier.ExitOK || strings.Count(stdout, "1 of 1 files as the source declares them") != 2 {
		t.Errorf("recheck: exit %d\n%s%s", code, stdout, stderr)
	}
}

func TestAReleaseOfDfamThatIsNotThereSaysSinceWhenEachFileIs(t *testing.T) {
	c := dfamCLI(t)
	code, stdout, stderr := c.fetch("--config", c.conf, "dfam:3.7")
	if code != verifier.ExitFatal || !strings.Contains(stdout+stderr, "of the library of RepeatMasker since 3.8") {
		t.Errorf("exit %d\n%s%s", code, stdout, stderr)
	}
}
