package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/colligo-go/colligo/internal/acquire"
	"github.com/colligo-go/colligo/internal/downloader"
	"github.com/colligo-go/colligo/internal/enafake"
	"github.com/colligo-go/colligo/internal/facts"
	"github.com/colligo-go/colligo/internal/request"
	"github.com/colligo-go/colligo/internal/verifier"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
	"github.com/colligo-go/colligo/source/ena"
	"github.com/colligo-go/colligo/transport"
)

func enaStudy(t *testing.T) (*enafake.Server, transport.Transport) {
	t.Helper()
	server := enafake.New(t)
	server.AddRun("PRJEB0001", "SRR0000001", "PAIRED",
		enafake.File{Base: "SRR0000001_1.fastq.gz", Data: enafake.Gzip(t, enafake.FASTQ("SRR0000001", 30, 50, 'A'))},
		enafake.File{Base: "SRR0000001_2.fastq.gz", Data: enafake.Gzip(t, enafake.FASTQ("SRR0000001", 30, 50, 'C'))})
	server.AddRun("PRJEB0001", "SRR0000002", "SINGLE",
		enafake.File{Base: "SRR0000002.fastq.gz", Data: enafake.Gzip(t, enafake.FASTQ("SRR0000002", 12, 70, 'G'))})
	net, err := transport.New(ena.New().Hosts(),
		transport.WithHTTPClient(server.HTTPClient()),
		transport.WithDefaultRate(1000),
		transport.WithRate("ebi.ac.uk", 1000),
		transport.WithRate("ncbi.nlm.nih.gov", 1000),
		transport.WithMaxAttempts(1),
		transport.WithJitter(func(time.Duration) time.Duration { return 0 }),
	)
	if err != nil {
		t.Fatal(err)
	}
	return server, net
}

func get(t *testing.T, net transport.Transport, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	code := runGet(args, &out, &errb, net)
	return code, out.String(), errb.String()
}

func TestGetWritesASamplesheetThatCheckAcceptsAgainstTheSource(t *testing.T) {
	server, net := enaStudy(t)
	dir := t.TempDir()
	code, out, errs := get(t, net, "--dir", dir, "--color", "never", "PRJEB0001")
	if code != verifier.ExitOK {
		t.Fatalf("exit %d\n%s\n%s", code, out, errs)
	}
	if !strings.Contains(out, "colligo get PRJEB0001: 3 of 3 files done") || !strings.Contains(out, "VERIFIED") {
		t.Fatalf("report:\n%s", out)
	}
	sheet := filepath.Join(dir, "samplesheet.csv")
	data, err := os.ReadFile(sheet)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(data), "sample,fastq_1,fastq_2,strandedness\nSRR0000001,"+filepath.Join(dir, "SRR0000001_1.fastq.gz")+",") {
		t.Fatalf("samplesheet:\n%s", data)
	}
	if _, err := os.Stat(filepath.Join(dir, "colligo.lock")); err != nil {
		t.Fatal(err)
	}
	for _, leftover := range []string{"SRR0000002.fastq.gz.part", "samplesheet.csv.tmp"} {
		if _, err := os.Stat(filepath.Join(dir, leftover)); err == nil {
			t.Fatalf("%s left behind", leftover)
		}
	}

	var checkOut, checkErr bytes.Buffer
	if code := runCheck([]string{"--samplesheet", sheet, "--source", "ena:PRJEB0001", "--color", "never"}, &checkOut, &checkErr, false, net); code != verifier.ExitOK {
		t.Fatalf("check of the samplesheet get wrote: exit %d\n%s\n%s", code, checkOut.String(), checkErr.String())
	}

	before := len(server.Requests())
	if code, out, _ := get(t, net, "--dir", dir, "PRJEB0001"); code != verifier.ExitOK || len(server.Requests()) != before {
		t.Fatalf("second get: exit %d, %d new requests\n%s", code, len(server.Requests())-before, out)
	}
}

func seriesOfGEO(t *testing.T) (*enafake.Server, transport.Transport) {
	t.Helper()
	server, net := enaStudy(t)
	for _, run := range []string{"SRR0000013", "SRR0000011", "SRR0000012"} {
		server.AddRun("GSE100", run, "SINGLE", enafake.File{Base: run + ".fastq.gz", Data: enafake.Gzip(t, enafake.FASTQ(run, 10, 40, 'G'))})
	}
	server.Declare("SRR0000011", "experiment_alias", "GSM2_r1")
	server.Declare("SRR0000012", "experiment_alias", "GSM1")
	server.Declare("SRR0000013", "experiment_alias", "GSM2_r1")
	return server, net
}

func TestGetAndCheckTakeTheNumberOfASeriesOrOfASampleOfGEO(t *testing.T) {
	for accession, files := range map[string]string{"GSE100": "3 of 3 files", "gsm2": "2 of 2 files", "ena:GSM1": "1 of 1 file"} {
		_, net := seriesOfGEO(t)
		dir := t.TempDir()
		number := strings.ToUpper(strings.TrimPrefix(accession, "ena:"))
		if code, out, errs := get(t, net, "--dir", dir, "--color", "never", accession); code != verifier.ExitOK || !strings.Contains(out, "colligo get "+number+": "+files+" done") {
			t.Errorf("get %s: exit %d\n%s\n%s", accession, code, out, errs)
		}
		var out, errs bytes.Buffer
		if code := runCheck([]string{"--source", "ena:" + number, "--color", "never", dir}, &out, &errs, false, net); code != verifier.ExitOK || !strings.Contains(out.String(), "VERIFIED") {
			t.Errorf("check %s: exit %d\n%s\n%s", number, code, out.String(), errs.String())
		}
	}
}

func TestTheSamplesheetOfASeriesNamesItsSamplesAndOfARunTheRun(t *testing.T) {
	for accession, want := range map[string]struct {
		samples string
		counted string
	}{
		"GSE100":     {"GSM1,SRR0000012 GSM2,SRR0000011 GSM2,SRR0000013", "samplesheet.csv (3 runs of 2 samples)"},
		"GSM2":       {"GSM2,SRR0000011 GSM2,SRR0000013", "samplesheet.csv (2 runs of 1 sample)"},
		"GSM1":       {"GSM1,SRR0000012", "samplesheet.csv (1 run)"},
		"SRR0000011": {"SRR0000011,SRR0000011", "samplesheet.csv (1 run)"},
	} {
		_, net := seriesOfGEO(t)
		dir := t.TempDir()
		code, out, errs := get(t, net, "--dir", dir, "--color", "never", accession)
		if code != verifier.ExitOK || !strings.Contains(out, want.counted) {
			t.Errorf("get %s: exit %d\n%s\n%s", accession, code, out, errs)
			continue
		}
		sheet := filepath.Join(dir, "samplesheet.csv")
		data, err := os.ReadFile(sheet)
		if err != nil {
			t.Fatal(err)
		}
		var samples []string
		for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n")[1:] {
			field := strings.Split(line, ",")
			samples = append(samples, field[0]+","+strings.TrimSuffix(filepath.Base(field[1]), ".fastq.gz"))
		}
		if got := strings.Join(samples, " "); got != want.samples {
			t.Errorf("%s: samples and runs %q, want %q", accession, got, want.samples)
		}
		var checked, errb bytes.Buffer
		if code := runCheck([]string{"--samplesheet", sheet, "--source", "ena:" + accession, "--color", "never"}, &checked, &errb, false, net); code != verifier.ExitOK {
			t.Errorf("check of the samplesheet of %s: exit %d\n%s\n%s", accession, code, checked.String(), errb.String())
		}
	}
}

func TestASampleOfGEOWithoutOneOfItsRunsIsSaidToBeIncomplete(t *testing.T) {
	server, net := seriesOfGEO(t)
	server.AddRun("GSE100", "SRR0000014", "SINGLE")
	server.Declare("SRR0000014", "experiment_alias", "GSM1")
	server.Fail("SRR0000013", "SRR0000013.fastq.gz", http.StatusNotFound)
	dir := t.TempDir()
	code, out, errs := get(t, net, "--dir", dir, "--color", "never", "--permissive", "GSE100")
	if code != verifier.ExitOK {
		t.Fatalf("exit %d\n%s\n%s", code, out, errs)
	}
	for _, want := range []string{
		"samplesheet.csv (2 runs)",
		"SRR0000013 not in the samplesheet: SRR0000013.fastq.gz is not done; without it the sample GSM2 is incomplete\n",
		"SRR0000014 not in the samplesheet: the source lists no FASTQ file to download; without it the sample GSM1 is incomplete\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}

	if code, out, _ := get(t, net, "--dir", t.TempDir(), "--color", "never", "--permissive", "SRR0000013"); code != verifier.ExitOK || strings.Contains(out, "without it the sample") {
		t.Errorf("a run asked for by its own number: exit %d\n%s", code, out)
	}
}

func TestASeriesOfGEOWithoutRunsSaysWhatItMayBe(t *testing.T) {
	_, net := seriesOfGEO(t)
	dir := t.TempDir()
	code, out, errs := get(t, net, "--dir", dir, "GSE47792")
	if code != verifier.ExitFatal || out != "" || !strings.HasPrefix(errs, "colligo get: source ena: accession GSE47792 not found: the number may be mistyped, or be that of a SuperSeries") || !strings.HasSuffix(errs, "\nnothing was downloaded\n") {
		t.Errorf("exit %d\n%s\n%s", code, out, errs)
	}
}

type network func(*http.Request) (*http.Response, error)

func (n network) RoundTrip(r *http.Request) (*http.Response, error) { return n(r) }

func TestGetAsksNothingOfAHostThatTheSourceDoesNotDeclare(t *testing.T) {
	server, _ := enaStudy(t)
	inner := server.HTTPClient().Transport
	var asked atomic.Int32
	net, err := transport.New(ena.New().Hosts(), transport.WithRate("ebi.ac.uk", 1000), transport.WithHTTPClient(&http.Client{Transport: network(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == "elsewhere.example" {
			asked.Add(1)
		}
		resp, err := inner.RoundTrip(r)
		if err != nil || !strings.HasSuffix(r.URL.Path, "/filereport") {
			return resp, err
		}
		defer resp.Body.Close()
		report, err := io.ReadAll(resp.Body)
		if err != nil {
			return nil, err
		}
		report = bytes.ReplaceAll(report, []byte("ftp.sra.ebi.ac.uk/vol1/fastq/SRR000/SRR0000002/"), []byte("elsewhere.example/vol1/fastq/SRR000/SRR0000002/"))
		resp.Body, resp.ContentLength = io.NopCloser(bytes.NewReader(report)), int64(len(report))
		return resp, nil
	})}))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	code, out, errs := get(t, net, "--dir", dir, "--color", "never", "PRJEB0001")
	if code != verifier.ExitIncomplete || !strings.Contains(out, "2 of 3 files done") || !strings.Contains(out, `leads to "elsewhere.example", which is not a host that its source declares`) {
		t.Errorf("exit %d\n%s\n%s", code, out, errs)
	}
	if asked.Load() != 0 {
		t.Errorf("%d requests left for the other host", asked.Load())
	}
}

func TestASecondGetInTheSameDirectoryDownloadsNothingAndSaysWhy(t *testing.T) {
	server, net := enaStudy(t)
	dir := t.TempDir()
	reached, resume := server.Pause("SRR0000001", "SRR0000001_1.fastq.gz", 0)
	defer resume()
	type ended struct {
		code int
		out  string
	}
	first := make(chan ended, 1)
	go func() {
		var out, errb bytes.Buffer
		code := runGet([]string{"--dir", dir, "--color", "never", "PRJEB0001"}, &out, &errb, net)
		first <- ended{code, out.String() + errb.String()}
	}()
	<-reached
	code, _, errs := get(t, net, "--dir", dir, "PRJEB0001")
	resume()
	if code != verifier.ExitUsage || !strings.Contains(errs, "another colligo process is writing in "+dir) || !strings.Contains(errs, "nothing was downloaded") {
		t.Errorf("a second get in the same directory: exit %d\n%s", code, errs)
	}
	if got := <-first; got.code != verifier.ExitOK || !strings.Contains(got.out, "3 of 3 files done") {
		t.Errorf("the first get: exit %d\n%s", got.code, got.out)
	}
}

func TestGetNeverTouchesASamplesheetItDidNotWrite(t *testing.T) {
	const mine = "sample,fastq_1,fastq_2,strandedness\nWT_REP1,/lab/wt_1.fastq.gz,/lab/wt_2.fastq.gz,reverse\n"
	read := func(path string) string {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	server, net := enaStudy(t)
	dir := t.TempDir()
	sheet := put(t, dir, "samplesheet.csv", []byte(mine))
	code, out, _ := get(t, net, "--dir", dir, "--color", "never", "PRJEB0001")
	if code != verifier.ExitIncomplete || read(sheet) != mine || !strings.Contains(out, sheet+" was not written: the file there now is not one colligo wrote") || !strings.Contains(out, "exit 3 (for what is marked ✗ above)") {
		t.Errorf("a complete study over a samplesheet of the user: exit %d, kept %v\n%s", code, read(sheet) == mine, out)
	}
	if code, _, _ := get(t, net, "--dir", dir, "--permissive", "PRJEB0001"); code != verifier.ExitOK || read(sheet) != mine {
		t.Errorf("--permissive: exit %d, kept %v", code, read(sheet) == mine)
	}
	code, out, _ = get(t, net, "--dir", dir, "--json", "PRJEB0001")
	var doc struct {
		Complete    bool    `json:"complete"`
		Samplesheet *string `json:"samplesheet"`
		Lock        *string `json:"lock"`
		Kept        []struct {
			Name   string `json:"name"`
			Edited bool   `json:"edited"`
		} `json:"kept"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatal(err)
	}
	if code != verifier.ExitIncomplete || !doc.Complete || doc.Samplesheet != nil || doc.Lock == nil || len(doc.Kept) != 1 || doc.Kept[0].Name != sheet || doc.Kept[0].Edited {
		t.Errorf("--json: exit %d, %+v", code, doc)
	}

	if err := os.Remove(sheet); err != nil {
		t.Fatal(err)
	}
	if code, out, _ := get(t, net, "--dir", dir, "PRJEB0001"); code != verifier.ExitOK || !strings.Contains(read(sheet), ",auto") {
		t.Fatalf("exit %d\n%s", code, out)
	}
	edited := strings.ReplaceAll(read(sheet), ",auto", ",reverse")
	put(t, dir, "samplesheet.csv", []byte(edited))
	code, out, _ = get(t, net, "--dir", dir, "--color", "never", "PRJEB0001")
	if code != verifier.ExitOK || read(sheet) != edited || !strings.Contains(out, "it was edited after colligo wrote it") {
		t.Errorf("a samplesheet edited after get wrote it: exit %d, kept %v\n%s", code, read(sheet) == edited, out)
	}

	server.Fail("SRR0000002", "SRR0000002.fastq.gz", 404)
	other := t.TempDir()
	sheet = put(t, other, "samplesheet.csv", []byte(mine))
	code, out, _ = get(t, net, "--dir", other, "--color", "never", "PRJEB0001")
	if code != verifier.ExitIncomplete || read(sheet) != mine || !strings.Contains(out, "kept "+sheet) {
		t.Errorf("an incomplete study over a samplesheet of the user: exit %d, kept %v\n%s", code, read(sheet) == mine, out)
	}
}

func TestGetSaysHowToGoOnWhenAPartialFileIsNotItsOwn(t *testing.T) {
	_, net := enaStudy(t)
	dir := t.TempDir()
	part := put(t, dir, "SRR0000002.fastq.gz.part", []byte("half of a wget"))
	code, out, _ := get(t, net, "--dir", dir, "--color", "never", "PRJEB0001")
	if code != verifier.ExitIncomplete || !strings.Contains(out, part+": a partial file colligo did not write is already there; move it away") || strings.Contains(out, "run colligo get again to resume") {
		t.Errorf("exit %d\n%s", code, out)
	}
	if data, err := os.ReadFile(part); err != nil || string(data) != "half of a wget" {
		t.Errorf("the partial file holds %q (%v)", data, err)
	}
}

func TestGetShowsItsWarningsWithoutDebugAndNoneWithQuiet(t *testing.T) {
	_, net := enaStudy(t)
	dir := t.TempDir()
	if code, out, stderr := get(t, net, "--dir", dir, "PRJEB0001"); code != verifier.ExitOK || stderr != "" {
		t.Fatalf("exit %d, stderr %q\n%s", code, stderr, out)
	}
	for flag, want := range map[string]bool{"--color=never": true, "--quiet": false} {
		if err := os.Remove(filepath.Join(dir, "SRR0000002.fastq.gz")); err != nil {
			t.Fatal(err)
		}
		code, out, stderr := get(t, net, "--dir", dir, flag, "PRJEB0001")
		if code != verifier.ExitOK || strings.Contains(stderr, "file recorded as done is gone") != want || strings.Contains(stderr, "level=DEBUG") {
			t.Errorf("%s: exit %d, stderr %q\n%s", flag, code, stderr, out)
		}
	}
}

func TestGetFailsClosedAndTellsTheWayOut(t *testing.T) {
	server, net := enaStudy(t)
	server.Replace("SRR0000002", "SRR0000002.fastq.gz", enafake.Gzip(t, enafake.FASTQ("SRR0000002", 13, 70, 'G')))
	dir := t.TempDir()
	code, out, _ := get(t, net, "--dir", dir, "--color", "never", "PRJEB0001")
	if code != verifier.ExitIncomplete {
		t.Fatalf("exit %d\n%s", code, out)
	}
	for _, want := range []string{"2 of 3 files done", "the source declares", "run colligo get again: it asks the source again what it declares", "no samplesheet.csv or colligo.lock was written"} {
		if !strings.Contains(out, want) {
			t.Fatalf("no %q in:\n%s", want, out)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "samplesheet.csv")); err == nil {
		t.Fatal("a samplesheet was written for an incomplete study")
	}

	code, out, _ = get(t, net, "--dir", dir, "--json", "--permissive", "PRJEB0001")
	var doc struct {
		Complete    bool    `json:"complete"`
		Samplesheet *string `json:"samplesheet"`
		Downloads   []struct {
			Status string `json:"status"`
			Action string `json:"action"`
		} `json:"downloads"`
		ExitCode int `json:"exit_code"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if code != verifier.ExitOK || doc.Complete || doc.Samplesheet == nil || doc.ExitCode != 0 || doc.Downloads[2].Status != "failed" || doc.Downloads[2].Action == "" {
		t.Fatalf("exit %d, %+v", code, doc)
	}
	data, _ := os.ReadFile(*doc.Samplesheet)
	if strings.Contains(string(data), "SRR0000002") || !strings.Contains(string(data), "SRR0000001") {
		t.Fatalf("permissive samplesheet:\n%s", data)
	}
}

func TestGetServerThatIgnoresRangesEndsAbandonedAndNeverCutsThePart(t *testing.T) {
	server, net := enaStudy(t)
	big := enafake.Large(t, "SRR0000003", 2)
	server.AddRun("PRJEB0002", "SRR0000003", "SINGLE", enafake.File{Base: "SRR0000003.fastq.gz", Data: big})
	server.CutOnce("SRR0000003", "SRR0000003.fastq.gz", facts.GroupSize+4096)
	server.IgnoreRanges("SRR0000003", "SRR0000003.fastq.gz")
	dir := t.TempDir()
	part := filepath.Join(dir, "SRR0000003.fastq.gz.part")

	for run := 1; run <= 2; run++ {
		code, out, _ := get(t, net, "--dir", dir, "--color", "never", "PRJEB0002")
		if code != verifier.ExitIncomplete {
			t.Fatalf("run %d: exit %d\n%s", run, code, out)
		}
		for _, want := range []string{"abandoned", "the server does not resume downloads", "remove " + part + " and " + part[:len(part)-len(".part")] + ".colligo.json"} {
			if !strings.Contains(out, want) {
				t.Fatalf("run %d: no %q in:\n%s", run, want, out)
			}
		}
		info, err := os.Stat(part)
		if err != nil || info.Size() < facts.GroupSize {
			t.Fatalf("run %d: the .part lost the verified group: %v %v", run, info, err)
		}
	}
}

func TestGetInvalidFileSaysWhyAndThatARunAgainWillNotHelp(t *testing.T) {
	server, net := enaStudy(t)
	plain := enafake.FASTQ("SRR0000003", 20, 50, 'A')
	server.AddRun("PRJEB0003", "SRR0000003", "SINGLE", enafake.File{Base: "SRR0000003.fastq.gz", Data: enafake.Gzip(t, plain[:len(plain)-30])})
	dir := t.TempDir()
	part := filepath.Join(dir, "SRR0000003.fastq.gz.part")
	for run := 1; run <= 2; run++ {
		code, out, _ := get(t, net, "--dir", dir, "--color", "never", "PRJEB0003")
		if code != verifier.ExitIncomplete {
			t.Fatalf("run %d: exit %d\n%s", run, code, out)
		}
		for _, want := range []string{"structure_invalid", "fails its checks", "remove " + part, "running colligo get again will not change that"} {
			if !strings.Contains(out, want) {
				t.Fatalf("run %d: no %q in:\n%s", run, want, out)
			}
		}
		for _, unwanted := range []string{"source_file_missing", "again to resume"} {
			if strings.Contains(out, unwanted) {
				t.Fatalf("run %d: %q in:\n%s", run, unwanted, out)
			}
		}
	}
	server.Fail("SRR0000001", "SRR0000001_1.fastq.gz", 404)
	if code, out, _ := get(t, net, "--dir", t.TempDir(), "--color", "never", "PRJEB0001"); code != verifier.ExitIncomplete || !strings.Contains(out, "run colligo get again to resume") {
		t.Fatalf("a file the server failed: exit %d\n%s", code, out)
	}
}

func TestGetTakesALargeFileOverSeveralConnections(t *testing.T) {
	server, net := enaStudy(t)
	data := enafake.Large(t, "SRR0000009", 4)
	server.AddRun("PRJEB0009", "SRR0000009", "SINGLE", enafake.File{Base: "SRR0000009.fastq.gz", Data: data})
	dir := t.TempDir()
	if code, out, errs := get(t, net, "--dir", dir, "--connections", "3", "PRJEB0009"); code != verifier.ExitOK {
		t.Fatalf("exit %d\n%s\n%s", code, out, errs)
	}
	ends := map[int]int{}
	for _, r := range server.Ranges() {
		var start, end int
		if _, err := fmt.Sscanf(r, "bytes=%d-%d", &start, &end); err != nil || start%facts.GroupSize != 0 {
			t.Fatalf("range %q is not a slice of whole groups (%v)", r, err)
		}
		ends[start] = end + 1
	}
	at := 0
	for range ends {
		at = ends[at]
	}
	if at != len(data) || ends[0] != facts.GroupSize || len(ends) != len(server.Ranges()) {
		t.Fatalf("ranges %v do not cover the %d bytes of the file once", server.Ranges(), len(data))
	}
	if got, err := os.ReadFile(filepath.Join(dir, "SRR0000009.fastq.gz")); err != nil || !bytes.Equal(got, data) {
		t.Fatalf("%d bytes on disk, want the %d of the source (%v)", len(got), len(data), err)
	}
}

func TestGetRefusesWhatIsNotOneAccession(t *testing.T) {
	_, net := enaStudy(t)
	for _, args := range [][]string{{}, {"a", "b"}, {"ena"}, {"geo:GSE1"}, {"--jobs", "0", "PRJEB0001"}, {"--connections", "0", "PRJEB0001"}} {
		if code, _, errs := get(t, net, args...); code != verifier.ExitUsage || errs == "" {
			t.Errorf("%q: exit %d, %q", args, code, errs)
		}
	}
	dir := filepath.Join(t.TempDir(), "never")
	if code, _, errs := get(t, net, "--dir", dir, "NOTANACCESSION"); code != verifier.ExitUsage || errs != "colligo get: \"NOTANACCESSION\": the accession does not look like an ENA accession\n" {
		t.Errorf("exit %d, %q", code, errs)
	}
	if _, err := os.Stat(dir); err == nil {
		t.Error("a misspelled accession left a directory behind")
	}
}

func TestEveryWayOutNamesWhatToRemoveOrToDo(t *testing.T) {
	name := secret.NewName("/study/r.fastq.gz")
	cases := []struct {
		file acquire.File
		want string
	}{
		{acquire.File{Name: name, Status: model.StatusValidating, Err: &downloader.StateError{Name: name}}, "remove /study/r.fastq.gz.colligo.json"},
		{acquire.File{Name: name, Status: model.StatusDone, Err: &downloader.RecheckError{Name: name}}, "remove /study/r.fastq.gz and /study/r.fastq.gz.colligo.json"},
		{acquire.File{Name: name, Status: model.StatusDownloading, Err: &downloader.DiskSpaceError{Name: name}}, "free some space"},
		{acquire.File{Name: name, Status: model.StatusAbandoned, Err: &downloader.AbandonedError{Name: name, Attempts: 3}}, "run colligo get again"},
		{acquire.File{Name: name, Status: model.StatusSuperseded}, "kept in /study/r.fastq.gz.part"},
		{acquire.File{Name: name, Status: model.StatusInvalid}, "remove /study/r.fastq.gz.part and /study/r.fastq.gz.colligo.json"},
	}
	for _, c := range cases {
		if got := actionFor(c.file); !strings.Contains(got, c.want) {
			t.Errorf("%s %v: %q", c.file.Status, c.file.Err, got)
		}
	}
	if got := actionFor(acquire.File{Name: name, Status: model.StatusFailed, Err: errors.New("x")}); got != "" {
		t.Errorf("an error with no way out got %q", got)
	}
}

func TestFailuresBeforeAnyFileSayWhatWasNotDone(t *testing.T) {
	var errb bytes.Buffer
	if code := getFailed(&downloader.LowSpaceError{Name: secret.NewName("/study"), Free: 1, Need: 2}, &errb); code != verifier.ExitFatal || !strings.Contains(errb.String(), "nothing was downloaded") {
		t.Errorf("low space: exit %d, %q", code, errb.String())
	}
	errb.Reset()
	if code := getFailed(context.Canceled, &errb); code != verifier.ExitInterrupted || !strings.Contains(errb.String(), "resumes") {
		t.Errorf("interrupted: exit %d, %q", code, errb.String())
	}
	errb.Reset()
	if code := getSourceFailed(request.SourceRef{ID: "ena", Accession: "PRJEB1"}, context.Canceled, &errb); code != verifier.ExitInterrupted {
		t.Errorf("interrupted before the source answered: exit %d", code)
	}
	errb.Reset()
	if code := getSourceFailed(request.SourceRef{ID: "ena", Accession: "PRJEB1"}, errors.New("down"), &errb); code != verifier.ExitFatal || !strings.Contains(errb.String(), "nothing was downloaded") {
		t.Errorf("source down: exit %d, %q", code, errb.String())
	}
}

func TestGetHelpAndBadFlagsRequestNothing(t *testing.T) {
	server, net := enaStudy(t)
	if code, _, errs := get(t, net, "--help"); code != verifier.ExitOK || !strings.Contains(errs, "--permissive") {
		t.Errorf("--help: exit %d, %q", code, errs)
	}
	if code, _, errs := get(t, net, "--color", "sometimes", "PRJEB0001"); code != verifier.ExitUsage || errs == "" {
		t.Errorf("--color sometimes: exit %d, %q", code, errs)
	}
	if n := len(server.Requests()); n != 0 {
		t.Fatalf("%d requests before any accession was accepted", n)
	}
}

func TestGetIntoADirectoryThatCannotExistDownloadsNothing(t *testing.T) {
	server, net := enaStudy(t)
	blocker := filepath.Join(t.TempDir(), "a-file")
	if err := os.WriteFile(blocker, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	code, _, errs := get(t, net, "--dir", filepath.Join(blocker, "study"), "PRJEB0001")
	if code != verifier.ExitFatal || !strings.Contains(errs, "nothing was downloaded") {
		t.Fatalf("exit %d, %q", code, errs)
	}
	for _, r := range server.Requests() {
		if strings.Contains(r, ".fastq.gz") {
			t.Fatalf("a file was requested: %s", r)
		}
	}
}

func TestGetDebugLogsEachDownloadAndNoBody(t *testing.T) {
	_, net := enaStudy(t)
	code, _, errs := get(t, net, "--debug", "--dir", t.TempDir(), "PRJEB0001")
	if code != verifier.ExitOK {
		t.Fatalf("exit %d, %q", code, errs)
	}
	if !strings.Contains(errs, "SRR0000002.fastq.gz") || strings.Contains(errs, "@SRR0000002") {
		t.Fatalf("debug log: %q", errs)
	}
}

func TestGetNamesARunWithoutFilesAndPromisesItNoResume(t *testing.T) {
	server, net := enaStudy(t)
	server.AddRun("PRJEB0001", "ERR0000009", "SINGLE")
	dir := t.TempDir()
	code, out, _ := get(t, net, "--dir", dir, "--color", "never", "PRJEB0001")
	if code != verifier.ExitIncomplete {
		t.Fatalf("exit %d\n%s", code, out)
	}
	for _, want := range []string{"3 of 3 files done", "ERR0000009  the source lists no FASTQ file to download", "running colligo get again will not change that"} {
		if !strings.Contains(out, want) {
			t.Fatalf("no %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "to resume") {
		t.Fatalf("a resume promised for a run nothing can download:\n%s", out)
	}
	if !strings.Contains(out, "2 of 3 runs of PRJEB0001 match ENA; 1 lists no file") || !strings.Contains(out, "3 runs: 2 match, 1 without a file listed") {
		t.Fatalf("the comparison counts a run without files as a match:\n%s", out)
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "ERR0000009") && strings.Contains(line, "matches") {
			t.Fatalf("a run without files reads as a match: %q", line)
		}
	}
	code, out, _ = get(t, net, "--dir", dir, "--json", "--permissive", "PRJEB0001")
	var doc struct {
		Excluded []struct {
			Run    string `json:"run"`
			Reason string `json:"reason"`
		} `json:"excluded"`
		Samplesheet *string `json:"samplesheet"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if code != verifier.ExitOK || doc.Samplesheet == nil || len(doc.Excluded) != 1 || doc.Excluded[0].Run != "ERR0000009" || doc.Excluded[0].Reason != acquire.NoFileListed {
		t.Fatalf("exit %d, %+v", code, doc)
	}
}
