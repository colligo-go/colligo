package main

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/colligo-go/colligo/internal/drift"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/source"
	"github.com/colligo-go/colligo/source/dfam"
	"github.com/colligo-go/colligo/source/ena"
	"github.com/colligo-go/colligo/source/encode"
	"github.com/colligo-go/colligo/source/ensembl"
	"github.com/colligo-go/colligo/source/gencode"
	"github.com/colligo-go/colligo/source/pdb"
	"github.com/colligo-go/colligo/transport"
)

const (
	exitClean   = 0
	exitDrift   = 1
	exitFailure = 2
)

type meta struct {
	URL       string `json:"url"`
	Accession string `json:"accession"`
	SHA256    string `json:"sha256"`
}

type fixture struct {
	name      string
	accession string
	body      []byte
}

type recorded struct {
	source  string
	ending  string
	revised bool
	adapter func(transport.Transport) source.Source
	body    func(was []byte, now model.RawResponse) (lines, notes []string)
}

var (
	ofENA = recorded{
		source: "the ENA", ending: ".tsv", body: sameTable,
		adapter: func(net transport.Transport) source.Source { return ena.New(ena.WithTransport(net)) },
	}
	ofGENCODE = recorded{
		source: "GENCODE", ending: ".MD5SUMS", body: sameBytes,
		adapter: func(net transport.Transport) source.Source {
			return gencode.New(gencode.WithTransport(net), gencode.WithAssets(gencode.KindGTF, gencode.KindFASTA, gencode.KindTranscripts))
		},
	}
	ofENCODE = recorded{
		source: "ENCODE", ending: ".json",
		adapter: func(net transport.Transport) source.Source { return encode.New(encode.WithTransport(net)) },
	}
	ofEnsembl = []recorded{
		listOfEnsembl("gtf", ensembl.KindGTF),
		listOfEnsembl("dna", ensembl.KindFASTA),
		listOfEnsembl("cdna", ensembl.KindTranscripts),
	}
	ofDfam = []recorded{sumOfDfam(".md5"), sumOfDfam(".md5sum")}
	ofPDB  = recorded{
		source: "the PDB", ending: ".entry.json", revised: true,
		adapter: func(net transport.Transport) source.Source { return pdb.New(pdb.WithTransport(net)) },
	}
)

func listOfEnsembl(folder, kind string) recorded {
	return recorded{
		source: "Ensembl", ending: "." + folder + ".CHECKSUMS", body: sameBytes,
		adapter: func(net transport.Transport) source.Source {
			return ensembl.New(ensembl.WithTransport(net), ensembl.WithAssets(kind))
		},
	}
}

func sumOfDfam(ending string) recorded {
	return recorded{
		source: "Dfam", ending: ending, body: sameBytes,
		adapter: func(net transport.Transport) source.Source { return dfam.New(dfam.WithTransport(net)) },
	}
}

func main() {
	fixtures := flag.String("fixtures", "source/ena/testdata", "directory with the recorded ENA responses")
	references := flag.String("gencode-fixtures", "source/gencode/testdata", "directory with the recorded GENCODE MD5SUMS")
	experiments := flag.String("encode-fixtures", "source/encode/testdata", "directory with the recorded searches of ENCODE")
	species := flag.String("ensembl-fixtures", "source/ensembl/testdata", "directory with the recorded CHECKSUMS of Ensembl")
	repeats := flag.String("dfam-fixtures", "source/dfam/testdata", "directory with the recorded MD5 of the files of Dfam")
	structures := flag.String("pdb-fixtures", "source/pdb/testdata", "directory with the recorded entries of the PDB")
	flag.Parse()
	client, err := transport.New(slices.Concat(ena.New().Hosts(), gencode.New().Hosts(), encode.New().Hosts(), ensembl.New().Hosts(), dfam.New().Hosts(), pdb.New().Hosts()))
	if err != nil {
		fmt.Fprintln(os.Stderr, "drift:", err)
		os.Exit(exitFailure)
	}
	codes := []int{
		ofENA.compare(*fixtures, client, os.Stdout, os.Stderr),
		ofGENCODE.compare(*references, client, os.Stdout, os.Stderr),
		ofENCODE.compare(*experiments, client, os.Stdout, os.Stderr),
		ofPDB.compare(*structures, client, os.Stdout, os.Stderr),
		knownRuns.ask(client, os.Stdout, os.Stderr),
		knownEntries.ask(client, os.Stdout, os.Stderr),
	}
	for _, list := range ofEnsembl {
		codes = append(codes, list.compare(*species, client, os.Stdout, os.Stderr))
	}
	for _, sum := range ofDfam {
		codes = append(codes, sum.compare(*repeats, client, os.Stdout, os.Stderr))
	}
	os.Exit(verdict(codes...))
}

func verdict(codes ...int) int {
	if slices.Contains(codes, exitDrift) {
		return exitDrift
	}
	return slices.Max(codes)
}

type withdrawals interface {
	Withdrawn(ctx context.Context, accessions []string) (map[string]string, []model.RawResponse, error)
}

type knownWords struct {
	what    string
	adapter func(transport.Transport) withdrawals
	said    []saidOf
}

type saidOf struct{ accession, word, about string }

var (
	knownRuns = knownWords{
		what:    "runs",
		adapter: func(net transport.Transport) withdrawals { return ena.New(ena.WithTransport(net)) },
		said: []saidOf{
			{"SRR3544617", "suppressed", "out of the public at the NCBI"},
			{"DRR000235", "suppressed", "out of the public at the NCBI and at the DDBJ"},
			{"DRR016182", "", "out of the public at the NCBI, public at the DDBJ"},
			{"ERR5693995", "", "out of the public at the NCBI, public at the ENA"},
			{"ERR0000001", "", "a number that no archive gave to a run"},
		},
	}
	knownEntries = knownWords{
		what:    "entries",
		adapter: func(net transport.Transport) withdrawals { return pdb.New(pdb.WithTransport(net)) },
		said: []saidOf{
			{"1HHB", "obsolete, replaced by 4HHB", "taken out of the PDB for another entry"},
			{"1DU8", "obsolete", "taken out of the PDB and not replaced"},
			{"2AOL", "transferred to another archive", "a model, which the PDB keeps no more"},
			{"4HHB", "", "in the PDB"},
		},
	}
)

func (k knownWords) ask(net transport.Transport, stdout, stderr io.Writer) int {
	live := k.adapter(net)
	drifted := 0
	for _, known := range k.said {
		words, _, err := live.Withdrawn(context.Background(), []string{known.accession})
		if drift.IsOutage(err) {
			fmt.Fprintf(stderr, "drift: %s: an archive did not answer properly, this is not drift: %v\n", known.accession, err)
			return exitFailure
		}
		lines := drift.DiffOutcome(drift.Outcome{Result: "ok"}, drift.Observe(source.Fetched{}, err))
		if word := words[known.accession]; err == nil && word != known.word {
			lines = append(lines, fmt.Sprintf("word of the archives: was %s, is now %s", cmp.Or(known.word, "none"), cmp.Or(word, "none")))
		}
		if report(stdout, known.accession+", "+known.about, lines, nil) {
			drifted++
		}
	}
	if drifted > 0 {
		fmt.Fprintf(stdout, "\n%d of %d known %s are no longer what the archives said of them.\n", drifted, len(k.said), k.what)
		return exitDrift
	}
	return exitClean
}

func report(w io.Writer, name string, lines, notes []string) (drifted bool) {
	state := "ok"
	if len(lines) > 0 {
		state = "DRIFT"
	}
	fmt.Fprintf(w, "%-6s %s\n", state, name)
	for _, line := range lines {
		fmt.Fprintf(w, "         %s\n", line)
	}
	for _, note := range notes {
		fmt.Fprintf(w, "         note: %s\n", note)
	}
	return len(lines) > 0
}

func (r recorded) compare(dir string, net transport.Transport, stdout, stderr io.Writer) int {
	fixtures, err := load(dir, r.ending)
	if err != nil {
		fmt.Fprintln(stderr, "drift:", err)
		return exitFailure
	}
	drifted := 0
	for _, f := range fixtures {
		wasFetched, wasErr := r.adapter(drift.Replay{Body: f.body}).Fetch(context.Background(), f.accession)
		nowFetched, nowErr := r.adapter(net).Fetch(context.Background(), f.accession)
		if drift.IsOutage(nowErr) {
			fmt.Fprintf(stderr, "drift: %s: the source did not answer properly, this is not drift: %v\n", f.name, nowErr)
			return exitFailure
		}
		was, now := drift.Observe(wasFetched, wasErr), drift.Observe(nowFetched, nowErr)
		lines := drift.DiffOutcome(was, now)
		var notes []string
		if r.body != nil && len(nowFetched.Raw) == 1 {
			bodyLines, bodyNotes := r.body(f.body, nowFetched.Raw[0])
			lines, notes = append(lines, bodyLines...), bodyNotes
		}
		if was.Result == now.Result && !r.revised {
			lines = append(lines, drift.DiffValues(wasFetched, nowFetched)...)
		}
		if report(stdout, f.name, lines, notes) {
			drifted++
		}
	}
	if drifted > 0 {
		fmt.Fprintf(stdout, "\n%d of %d recorded answers of %s are not what it gives today.\n", drifted, len(fixtures), r.source)
		return exitDrift
	}
	return exitClean
}

func sameTable(was []byte, now model.RawResponse) (lines, notes []string) {
	lines, notes = drift.Diff(drift.ShapeOf(was), drift.ShapeOf(now.Body))
	return append(drift.DiffEnvelope(now), lines...), notes
}

func sameBytes(was []byte, now model.RawResponse) (lines, notes []string) {
	if !bytes.Equal(was, now.Body) {
		lines = append(lines, fmt.Sprintf("body: the checksums of a published release changed (%d bytes recorded, %d today)", len(was), len(now.Body)))
	}
	return lines, nil
}

func load(dir, ending string) ([]fixture, error) {
	paths, err := filepath.Glob(filepath.Join(dir, "*"+ending+".meta.json"))
	if err != nil {
		return nil, err
	}
	if len(paths) == 0 {
		return nil, fmt.Errorf("no recorded response in %s", dir)
	}
	var fixtures []fixture
	for _, metaPath := range paths {
		f, err := loadOne(metaPath)
		if err != nil {
			return nil, err
		}
		fixtures = append(fixtures, f)
	}
	return fixtures, nil
}

func loadOne(metaPath string) (fixture, error) {
	name := filepath.Base(strings.TrimSuffix(metaPath, ".meta.json"))
	raw, err := os.ReadFile(metaPath)
	if err != nil {
		return fixture{}, err
	}
	var m meta
	if err := json.Unmarshal(raw, &m); err != nil {
		return fixture{}, fmt.Errorf("%s: %w", name, err)
	}
	parsed, err := url.Parse(m.URL)
	if err != nil {
		return fixture{}, fmt.Errorf("%s: the recorded url does not parse", name)
	}
	asked := parsed.Query()
	_, experiment, _ := strings.Cut(strings.Trim(asked.Get("dataset"), "/"), "/")
	accession := cmp.Or(asked.Get("accession"), experiment, m.Accession)
	if accession == "" {
		return fixture{}, fmt.Errorf("%s: neither the recorded url nor the meta file has an accession", name)
	}
	body, err := os.ReadFile(strings.TrimSuffix(metaPath, ".meta.json"))
	if err != nil {
		return fixture{}, err
	}
	sum := sha256.Sum256(body)
	if hex.EncodeToString(sum[:]) != m.SHA256 {
		return fixture{}, fmt.Errorf("%s: the recorded body does not match the sha256 in its meta file", name)
	}
	return fixture{name: name, accession: accession, body: body}, nil
}
