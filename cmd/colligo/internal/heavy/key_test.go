package heavy

import (
	"bytes"
	"context"
	"database/sql"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/klauspost/compress/zstd"

	"github.com/colligo-go/colligo/internal/manifest"
	"github.com/colligo-go/colligo/internal/request"
	"github.com/colligo-go/colligo/internal/sentineltest"
	"github.com/colligo-go/colligo/internal/verifier"
	"github.com/colligo-go/colligo/secret"
	"github.com/colligo-go/colligo/source"
	"github.com/colligo-go/colligo/source/ena"
	"github.com/colligo-go/colligo/transport"
)

const canary = sentineltest.Text

type keyedENA struct{ *ena.Source }

func (keyedENA) Key() source.Key {
	return source.Key{Host: "www.ebi.ac.uk", Header: "X-Api-Key", Rate: 1000}
}

var withKey = Adapters{"ena": func(net transport.Transport) source.Source { return keyedENA{ena.New(ena.WithTransport(net))} }}

type watched struct {
	inner http.RoundTripper
	mu    sync.Mutex
	asked map[string]int
	keyed map[string]int
}

func (w *watched) RoundTrip(r *http.Request) (*http.Response, error) {
	w.mu.Lock()
	w.asked[r.URL.Host]++
	if r.Header.Get("X-Api-Key") == canary {
		w.keyed[r.URL.Host]++
	}
	w.mu.Unlock()
	resp, err := w.inner.RoundTrip(r)
	if err != nil || r.URL.Query().Get("accession") != "PRJEB0403" {
		return resp, err
	}
	resp.Body.Close()
	resp.StatusCode, resp.ContentLength = http.StatusForbidden, -1
	resp.Body = io.NopCloser(strings.NewReader("the key " + r.Header.Get("X-Api-Key") + " is not valid"))
	return resp, nil
}

func watch(t *testing.T, c *cli) *watched {
	w := &watched{inner: c.ena.HTTPClient().Transport, asked: map[string]int{}, keyed: map[string]int{}}
	saved := http.DefaultTransport
	http.DefaultTransport = w
	t.Cleanup(func() { http.DefaultTransport = saved })
	return w
}

func bodiesKept(t *testing.T, database string) []byte {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+database+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.Query(`SELECT body FROM raw_responses`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	decoder, err := zstd.NewReader(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer decoder.Close()
	var all []byte
	for rows.Next() {
		var body []byte
		if err := rows.Scan(&body); err != nil {
			t.Fatal(err)
		}
		if all, err = decoder.DecodeAll(body, all); err != nil {
			t.Fatal(err)
		}
	}
	return all
}

func TestTheKeyOfASourceIsInNothingThatColligoWrites(t *testing.T) {
	file := filepath.Join(t.TempDir(), "ena.key")
	if err := os.WriteFile(file, []byte(canary+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c := newCLI(t, publicENA+"credential_file = \""+file+"\"\n")
	net := watch(t, c)
	var said bytes.Buffer
	do := func(want int, command func(args []string, stdout, stderr io.Writer) int, args ...string) {
		t.Helper()
		if code := command(args, &said, &said); code != want {
			t.Fatalf("%q: exit %d\n%s", args, code, said.String())
		}
	}
	fetch := func(args []string, stdout, stderr io.Writer) int {
		return fetchFrom(withKey, args, stdout, stderr, nil)
	}
	do(verifier.ExitOK, fetch, "--config", c.conf, "--debug", "--json", "ena:PRJEB0001")
	do(verifier.ExitFatal, fetch, "--config", c.conf, "--debug", "ena:PRJEB0403")
	do(verifier.ExitOK, Status, "--config", c.conf)
	do(verifier.ExitOK, Status, "--config", c.conf, "--json")
	do(verifier.ExitOK, Verify, "--config", c.conf, "--deep")
	do(verifier.ExitOK, Lock, "--config", c.conf, "--out", filepath.Join(c.dir, "colligo.lock"))
	do(verifier.ExitOK, Manifest, "export", "--config", c.conf, "--out", filepath.Join(c.dir, "manifest.json"))
	do(verifier.ExitOK, Export, "--config", c.conf, "--out", filepath.Join(c.dir, "files.tsv"))
	read := secret.NewName(filepath.Join(c.dir, "ena", "PRJEB0001", "SRR0000001_1.fastq.gz"))
	report, err := verifier.Check(context.Background(), request.Request{Files: []request.File{{Name: read}}}, nil, verifier.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := manifest.Write(report.Files[0]); err != nil {
		t.Fatal(err)
	}

	if api, files := "www.ebi.ac.uk", "ftp.sra.ebi.ac.uk"; net.asked[api] < 2 || net.keyed[api] != net.asked[api] || net.asked[files] < 2 || net.keyed[files] != 0 {
		t.Fatalf("asked %v, with the key %v", net.asked, net.keyed)
	}
	if !strings.Contains(said.String(), "http request") || !strings.Contains(said.String(), "status=403") {
		t.Fatalf("the debug log is not there:\n%s", said.String())
	}
	if strings.Contains(said.String(), canary) {
		t.Errorf("the output shows the key:\n%s", said.String())
	}
	if kept := bodiesKept(t, filepath.Join(c.dir, "study.db")); !bytes.Contains(kept, []byte("SRR0000001")) || bytes.Contains(kept, []byte(canary)) {
		t.Errorf("the answers kept:\n%s", kept)
	}
	written := map[string]bool{}
	if err := filepath.WalkDir(c.dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		written[filepath.Base(path)] = true
		data, err := os.ReadFile(path)
		if bytes.Contains(data, []byte(canary)) {
			t.Errorf("%s holds the key", path)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"study.db", "colligo.lock", "manifest.json", "files.tsv", "files.tsv.custody.json", "SRR0000001_1.fastq.gz.colligo-cert.json"} {
		if !written[want] {
			t.Errorf("no %s among %v", want, written)
		}
	}
}

func TestAKeyThatCannotBeUsedStopsTheFetchBeforeAnyRequest(t *testing.T) {
	const geo = "\n[sources.geo]\nclassification = \"public\"\ncredential_file = \"missing\"\n"
	for name, k := range map[string]struct {
		toml     string
		adapters Adapters
		want     string
	}{
		"a source without a key":        {publicENA + "credential_env = \"PATH\"\n", nil, "[sources.ena] the source takes no key"},
		"a file that is not there":      {publicENA + "credential_file = \"" + canary + "\"\n", withKey, "[sources.ena] credential_file: open: "},
		"a variable that is not set":    {publicENA + "credential_env = \"" + canary[:14] + "\"\n", withKey, "[sources.ena] credential_env: there is no key in it"},
		"the key of a source not asked": {publicENA + geo, nil, ""},
	} {
		t.Run(name, func(t *testing.T) {
			c := newCLI(t, k.toml)
			net := watch(t, c)
			var stdout, stderr bytes.Buffer
			code := fetchFrom(k.adapters, []string{"--config", c.conf, "ena:PRJEB0001"}, &stdout, &stderr, nil)
			if k.want == "" {
				if code != verifier.ExitOK {
					t.Errorf("exit %d\n%s", code, stderr.String())
				}
				return
			}
			if code != verifier.ExitUsage || !strings.Contains(stderr.String(), k.want) || !strings.Contains(stderr.String(), "nothing was downloaded") || strings.Contains(stderr.String(), "CANARY") {
				t.Errorf("exit %d\n%s", code, stderr.String())
			}
			if _, err := os.Stat(filepath.Join(c.dir, "study.db")); err == nil || len(net.asked) != 0 {
				t.Errorf("a study was opened (%v) or a host was asked %v", err, net.asked)
			}
		})
	}
}
