package main

import (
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
	"sort"
	"strings"

	"github.com/colligo-go/colligo/internal/drift"
	"github.com/colligo-go/colligo/source"
	"github.com/colligo-go/colligo/source/ena"
	"github.com/colligo-go/colligo/source/gencode"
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

func main() {
	fixtures := flag.String("fixtures", "source/ena/testdata", "directory with the recorded ENA responses")
	references := flag.String("gencode-fixtures", "source/gencode/testdata", "directory with the recorded GENCODE MD5SUMS")
	flag.Parse()
	client, err := transport.New(append(ena.New().Hosts(), gencode.New().Hosts()...))
	if err != nil {
		fmt.Fprintln(os.Stderr, "drift:", err)
		os.Exit(exitFailure)
	}
	os.Exit(verdict(run(*fixtures, client, os.Stdout, os.Stderr), runGencode(*references, client, os.Stdout, os.Stderr), runWithdrawn(client, os.Stdout, os.Stderr)))
}

func verdict(codes ...int) int {
	if slices.Contains(codes, exitDrift) {
		return exitDrift
	}
	return slices.Max(codes)
}

var knownRuns = []struct{ accession, word, about string }{
	{"SRR3544617", "suppressed", "out of the public at the NCBI"},
	{"DRR000235", "suppressed", "out of the public at the NCBI and at the DDBJ"},
	{"DRR016182", "", "out of the public at the NCBI, public at the DDBJ"},
	{"ERR5693995", "", "out of the public at the NCBI, public at the ENA"},
	{"ERR0000001", "", "a number that no archive gave to a run"},
}

func runWithdrawn(archives transport.Transport, stdout, stderr io.Writer) int {
	live := ena.New(ena.WithTransport(archives))
	drifted := 0
	for _, known := range knownRuns {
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
		fmt.Fprintf(stdout, "\n%d of %d known runs are no longer what the archives said of them.\n", drifted, len(knownRuns))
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

func runGencode(dir string, source transport.Transport, stdout, stderr io.Writer) int {
	recorded, err := loadGencode(dir)
	if err != nil {
		fmt.Fprintln(stderr, "drift:", err)
		return exitFailure
	}
	assets := gencode.WithAssets(gencode.KindGTF, gencode.KindFASTA, gencode.KindTranscripts)
	live := gencode.New(gencode.WithTransport(source), assets)
	drifted := 0
	for _, f := range recorded {
		baselineFetched, baselineErr := gencode.New(gencode.WithTransport(drift.Replay{Body: f.body}), assets).Fetch(context.Background(), f.accession)
		liveFetched, liveErr := live.Fetch(context.Background(), f.accession)
		if drift.IsOutage(liveErr) {
			fmt.Fprintf(stderr, "drift: %s: the source did not answer properly, this is not drift: %v\n", f.name, liveErr)
			return exitFailure
		}
		lines := drift.DiffOutcome(drift.Observe(baselineFetched, baselineErr), drift.Observe(liveFetched, liveErr))
		if len(liveFetched.Raw) == 1 {
			sum := sha256.Sum256(liveFetched.Raw[0].Body)
			was := sha256.Sum256(f.body)
			if sum != was {
				lines = append(lines, fmt.Sprintf("body: the MD5SUMS of a published release changed (%d bytes recorded, %d today)", len(f.body), len(liveFetched.Raw[0].Body)))
			}
		}
		if baselineErr == nil && liveErr == nil {
			lines = append(lines, drift.DiffValues(baselineFetched, liveFetched)...)
		}
		if report(stdout, f.name, lines, nil) {
			drifted++
		}
	}
	if drifted > 0 {
		fmt.Fprintf(stdout, "\n%d of %d recorded MD5SUMS no longer match what GENCODE serves today.\n", drifted, len(recorded))
		return exitDrift
	}
	return exitClean
}

func loadGencode(dir string) ([]fixture, error) {
	paths, err := filepath.Glob(filepath.Join(dir, "*.MD5SUMS.meta.json"))
	if err != nil {
		return nil, err
	}
	if len(paths) == 0 {
		return nil, fmt.Errorf("no recorded MD5SUMS in %s", dir)
	}
	sort.Strings(paths)
	var fixtures []fixture
	for _, metaPath := range paths {
		m, body, err := readRecorded(metaPath)
		if err != nil {
			return nil, err
		}
		if m.Accession == "" {
			return nil, fmt.Errorf("%s: the meta file names no release", filepath.Base(metaPath))
		}
		fixtures = append(fixtures, fixture{name: filepath.Base(strings.TrimSuffix(metaPath, ".meta.json")), accession: m.Accession, body: body})
	}
	return fixtures, nil
}

func readRecorded(metaPath string) (meta, []byte, error) {
	name := filepath.Base(strings.TrimSuffix(metaPath, ".meta.json"))
	raw, err := os.ReadFile(metaPath)
	if err != nil {
		return meta{}, nil, err
	}
	var m meta
	if err := json.Unmarshal(raw, &m); err != nil {
		return meta{}, nil, fmt.Errorf("%s: %w", name, err)
	}
	body, err := os.ReadFile(strings.TrimSuffix(metaPath, ".meta.json"))
	if err != nil {
		return meta{}, nil, err
	}
	sum := sha256.Sum256(body)
	if hex.EncodeToString(sum[:]) != m.SHA256 {
		return meta{}, nil, fmt.Errorf("%s: the recorded body does not match the sha256 in its meta file", name)
	}
	return m, body, nil
}

func run(dir string, source transport.Transport, stdout, stderr io.Writer) int {
	recorded, err := load(dir)
	if err != nil {
		fmt.Fprintln(stderr, "drift:", err)
		return exitFailure
	}
	live := ena.New(ena.WithTransport(source))

	drifted := 0
	for _, f := range recorded {
		baselineFetched, baselineErr := ena.New(ena.WithTransport(drift.Replay{Body: f.body})).Fetch(context.Background(), f.accession)
		liveFetched, liveErr := live.Fetch(context.Background(), f.accession)
		if drift.IsOutage(liveErr) {
			fmt.Fprintf(stderr, "drift: %s: the source did not answer properly, this is not drift: %v\n", f.name, liveErr)
			return exitFailure
		}

		lines := drift.DiffOutcome(drift.Observe(baselineFetched, baselineErr), drift.Observe(liveFetched, liveErr))
		var notes []string
		if len(liveFetched.Raw) == 1 {
			raw := liveFetched.Raw[0]
			lines = append(lines, drift.DiffEnvelope(raw)...)
			shapeDrift, shapeNotes := drift.Diff(drift.ShapeOf(f.body), drift.ShapeOf(raw.Body))
			lines, notes = append(lines, shapeDrift...), shapeNotes
		}
		if baselineErr == nil && liveErr == nil {
			lines = append(lines, drift.DiffValues(baselineFetched, liveFetched)...)
		}
		if report(stdout, f.name, lines, notes) {
			drifted++
		}
	}
	if drifted > 0 {
		fmt.Fprintf(stdout, "\n%d of %d recorded responses no longer match what the source gives today.\n", drifted, len(recorded))
		return exitDrift
	}
	return exitClean
}

func load(dir string) ([]fixture, error) {
	paths, err := filepath.Glob(filepath.Join(dir, "*.tsv.meta.json"))
	if err != nil {
		return nil, err
	}
	if len(paths) == 0 {
		return nil, fmt.Errorf("no recorded response in %s", dir)
	}
	sort.Strings(paths)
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
	accession := cmp.Or(parsed.Query().Get("accession"), m.Accession)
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
