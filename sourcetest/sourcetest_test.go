package sourcetest_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
	"github.com/colligo-go/colligo/source"
	"github.com/colligo-go/colligo/sourcetest"
	"github.com/colligo-go/colligo/transport"
)

var instances atomic.Int64

type lines struct {
	net      transport.Transport
	broken   string
	instance int64
	calls    atomic.Int64
}

func (l *lines) ID() string { return "lines" }

func (l *lines) Hosts() []string {
	if l.broken == "declares no host" {
		return nil
	}
	return []string{"lines.example"}
}

func (l *lines) Key() source.Key {
	if l.broken == "sends its key to a host it does not declare" {
		return source.Key{Host: "elsewhere.example", Header: "X-Api-Key", Rate: 10}
	}
	return source.Key{Host: "lines.example", Header: "X-Api-Key", Rate: 10}
}

func (l *lines) Resolve(ctx context.Context, s model.Sample) ([]model.Artifact, error) {
	fetched, err := l.Fetch(ctx, "ACC1")
	if err != nil || l.broken == "resolves no file" {
		return nil, err
	}
	for _, listed := range slices.Concat(fetched.Samples, fetched.SetAside) {
		if listed.Accession == s.Accession {
			return listed.Artifacts, nil
		}
	}
	return nil, &model.NotFoundError{Source: "lines", Accession: s.Accession}
}

func (l *lines) Fetch(ctx context.Context, accession string) (source.Fetched, error) {
	out := source.Fetched{Experiment: model.Experiment{ID: accession, Source: "lines"}}
	switch l.broken {
	case "goes on when it is cancelled":
		ctx = context.WithoutCancel(ctx)
	case "reaches the network by itself":
		if resp, err := http.Get("https://lines.example/ACC1"); err == nil {
			resp.Body.Close()
		}
	case "writes in the working folder":
		if err := os.WriteFile("answer.cache", nil, 0o600); err != nil {
			return out, err
		}
	case "writes in the temporary folder":
		if _, err := os.CreateTemp("", "answer"); err != nil {
			return out, err
		}
	case "leaves a goroutine":
		go func() { select {} }()
	}
	host := "lines.example"
	if l.broken == "asks a host it does not declare" {
		host = "elsewhere.example"
	}
	endpoint, err := secret.NewEndpoint("https://" + host + "/" + accession)
	if err != nil {
		return out, err
	}
	if l.broken == "asks no transport" {
		listed, err := l.file("S1.fastq.gz")
		if err != nil {
			return out, err
		}
		out.Samples = []model.Sample{{Accession: "S1", Artifacts: []model.Artifact{listed}}}
		out.Raw = []model.RawResponse{{Source: "lines", URL: endpoint, Body: []byte("S1\tS1.fastq.gz\tJane Roe\nS2\tS2.fastq.gz\tJohn Roe\n")}}
		return out, nil
	}
	resp, err := l.net.Get(ctx, endpoint, nil)
	var missing *transport.NotFoundError
	if errors.As(err, &missing) && l.broken == "answers 404" {
		return out, &model.NotFoundError{Source: "lines", Accession: accession}
	}
	if err != nil {
		switch l.broken {
		case "ignores a failed transport":
			return out, nil
		case "returns the transport error as it is":
			return out, err
		case "hides why the transport failed":
			return out, &model.SourceError{Source: "lines", Kind: model.SourceUnavailable, Detail: "the transport failed"}
		case "declares samples without a response":
			out.Samples = []model.Sample{{Accession: "S1"}}
		}
		return out, &model.SourceError{Source: "lines", Kind: model.SourceUnavailable, Detail: "the transport failed", Err: err}
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return out, &model.SourceError{Source: "lines", Kind: model.SourceUnavailable, Detail: "the body could not be read", Err: err}
	}
	raw := model.RawResponse{Source: "lines", URL: endpoint, StatusCode: resp.Status, ContentType: resp.ContentType, FetchedAt: time.Now(), Body: body}
	switch {
	case bytes.HasPrefix(body, []byte("<!DOCTYPE")) && l.broken != "accepts an HTML page":
		if l.broken != "drops an HTML page" {
			out.Raw = append(out.Raw, raw)
		}
		return out, &model.SourceError{Source: "lines", Kind: model.SourceUnexpectedStatus, Detail: "an HTML page"}
	case len(bytes.TrimSpace(body)) == 0:
		if l.broken != "drops the answer that found nothing" {
			out.Raw = append(out.Raw, raw)
		}
		if l.broken == "finds nothing without saying so" {
			return out, errors.New("nothing")
		}
		return out, &model.NotFoundError{Source: "lines", Accession: accession}
	}
	if l.broken != "drops the response" {
		out.Raw = append(out.Raw, raw)
	}
	for _, line := range strings.Split(strings.TrimRight(string(body), "\n"), "\n") {
		run, file, _ := strings.Cut(line, "\t")
		file, _, _ = strings.Cut(file, "\t")
		if file == "" {
			file = run + ".fastq.gz"
		}
		if l.broken == "panics at a strange name" && strings.HasPrefix(file, "-") {
			panic("a flag")
		}
		listed, err := l.file(file)
		if err != nil {
			return out, &model.SourceError{Source: "lines", Kind: model.SourceNoUsableRuns, Detail: "a file has no usable name"}
		}
		out.Samples = append(out.Samples, model.Sample{Accession: run, Artifacts: []model.Artifact{listed}})
	}
	first := &out.Samples[0]
	switch l.broken {
	case "keeps the name of a patient":
		first.LibrarySource = "Jane Roe"
	case "lists a file on a host it does not declare":
		if first.Artifacts[0].URL, err = secret.NewEndpoint("https://elsewhere.example/S1.fastq.gz"); err != nil {
			return out, err
		}
	case "asks for a file it lists":
		if _, err := l.net.Get(ctx, first.Artifacts[0].URL, nil); err != nil {
			return out, err
		}
	case "lists a format that Colligo does not know":
		first.Artifacts[0].Format = "docx"
	case "lists a file that Colligo does not read":
		first.Artifacts[0].Format = "hmm"
	case "says nothing of the format of a file":
		first.Artifacts[0].Format = ""
	case "declares a count below zero":
		first.Declared.ReadCount = count(-1)
	case "declares fewer bases than reads":
		first.Declared = model.RunCounts{ReadCount: count(10), BaseCount: count(9)}
	case "sets a run aside without a reason":
		out.SetAside = []model.Sample{{Accession: "S3", SourceStatus: "public", Artifacts: first.Artifacts}}
	case "sets aside a file on a host it does not declare":
		elsewhere, err := secret.NewEndpoint("https://elsewhere.example/S3.fastq.gz")
		if err != nil {
			return out, err
		}
		out.SetAside = []model.Sample{{Accession: "S3", SourceStatus: "revoked", Artifacts: []model.Artifact{{URL: elsewhere, Name: secret.NewName("S3.fastq.gz"), Format: "fastq"}}}}
	case "gives a run twice":
		out.SetAside = []model.Sample{{Accession: "S1", SourceStatus: "revoked"}}
	case "leaves out the run that replaced another":
		out.SetAside = []model.Sample{{Accession: "S3", SourceStatus: "archived", ReplacedBy: "S4"}}
		out.Issues = []model.ValidationIssue{{Severity: model.Blocking, Code: "bad_md5", Subject: "S4", Message: "the MD5 is not 32 hex digits"}}
	case "says that a run it does not have replaced another":
		out.SetAside = []model.Sample{{Accession: "S3", SourceStatus: "archived", ReplacedBy: "S4"}}
	case "lists no file":
		for i := range out.Samples {
			out.Samples[i].Artifacts = nil
		}
	case "fails on a good answer":
		return out, errors.New("broken")
	case "declares no sample":
		out.Samples = nil
	case "names another source":
		out.Experiment.Source = "other"
	case "prints a URL with its query":
		out.Issues = []model.ValidationIssue{{Message: "see https://lines.example/x?token=abc"}}
	case "answers differently each call":
		out.Samples[0].Layout = strconv.FormatInt(l.calls.Add(1), 10)
	case "keeps state per adapter":
		out.Samples[0].Layout = strconv.FormatInt(l.instance, 10)
	}
	return out, nil
}

func (l *lines) file(listed string) (model.Artifact, error) {
	endpoint, err := secret.NewEndpoint("https://lines.example/" + strings.ReplaceAll(listed, "%", "%25"))
	if err != nil {
		return model.Artifact{}, err
	}
	base := path.Base(listed)
	if strings.HasSuffix(l.broken, "a name that leaves the folder") {
		base = listed
	}
	return model.Artifact{URL: endpoint, Name: secret.NewName(base), Format: "fastq"}, nil
}

func count(n int64) *int64 { return &n }

func linesCase(broken string) sourcetest.Case {
	body := []byte("S1\tS1.fastq.gz\tJane Roe\nS2\tS2.fastq.gz\tJohn Roe\n")
	c := sourcetest.Case{
		New: func(net transport.Transport) source.Source {
			return &lines{net: net, broken: broken, instance: instances.Add(1)}
		},
		Found:        "ACC1",
		FoundBody:    body,
		NotFound:     "ACC2",
		NotFoundBody: []byte("\n"),
		ContentType:  "text/plain",
		Sentinel:     "Jane Roe",
	}
	if broken == "has no sentinel in its answer" {
		c.Sentinel = "Mary Roe"
	}
	if broken == "lists a file that Colligo does not read" {
		c.FoundBody = []byte("S1\tS1.hmm.gz\tJane Roe\n")
	}
	if strings.HasPrefix(broken, "makes") {
		c.FoundBody = []byte("S1\t\tJane Roe\nS2\t\tJohn Roe\n")
		c.MadeFrom = "S1"
	}
	if strings.HasSuffix(broken, "does not say from what") {
		c.MadeFrom = ""
	}
	if strings.Contains(broken, "404") {
		c.NotFoundBody = nil
	}
	return c
}

func TestAConformingAdapterPassesTheSuite(t *testing.T) {
	sourcetest.Run(t, linesCase(""))
}

func TestASourceThatAnswers404ForWhatItDoesNotHavePassesTheSuite(t *testing.T) {
	sourcetest.Run(t, linesCase("answers 404"))
}

func TestAnAdapterMayMakeTheNamesOfItsFiles(t *testing.T) {
	sourcetest.Run(t, linesCase("makes the names of its files"))
}

func TestASourceMayListAFileThatColligoDoesNotRead(t *testing.T) {
	sourcetest.Run(t, linesCase("lists a file that Colligo does not read"))
}

func TestARunMayBeReplacedByOneWithARecordThatCannotBeUsed(t *testing.T) {
	sourcetest.Run(t, linesCase("leaves out the run that replaced another"))
}

func TestBrokenAdapterChild(t *testing.T) {
	broken := os.Getenv("SOURCETEST_BROKEN")
	if broken == "" {
		t.Skip("run by TestEachRuleFailsAnAdapterThatBreaksIt")
	}
	sourcetest.Run(t, linesCase(broken))
}

func TestEachRuleFailsAnAdapterThatBreaksIt(t *testing.T) {
	rules := map[string]string{
		"fails on a good answer":                            "Fetch(ACC1): broken",
		"keeps the name of a patient":                       "the sentinel is in what the adapter returns",
		"has no sentinel in its answer":                     "does not have the sentinel",
		"declares no sample":                                "declared no sample",
		"drops the response":                                "the response read is not in Raw",
		"asks no transport":                                 "without asking its transport",
		"names another source":                              `experiment source "other"`,
		"prints a URL with its query":                       "a URL with its query appears",
		"answers differently each call":                     "the same responses gave another result",
		"keeps state per adapter":                           "a second adapter gave another result",
		"finds nothing without saying so":                   "gave nothing, want model.NotFoundError",
		"drops the answer that found nothing":               "the response that found nothing is not in Raw",
		"accepts an HTML page":                              "an HTML page in place of the metadata was accepted",
		"drops an HTML page":                                "the response that failed is not in Raw",
		"ignores a failed transport":                        "a transport that failed gave no error",
		"returns the transport error as it is":              "want model.SourceError",
		"declares samples without a response":               "samples were declared without a response",
		"declares no host":                                  "the adapter declares no host",
		"asks a host it does not declare":                   "https://elsewhere.example/ACC1 is not on a host that the adapter declares",
		"sends its key to a host it does not declare":       `the key for "elsewhere.example" goes to a host that the client does not contact`,
		"lists a file on a host it does not declare":        "https://elsewhere.example/S1.fastq.gz is not on a host that the adapter declares",
		"goes on when it is cancelled":                      "a cancelled Fetch gave",
		"hides why the transport failed":                    "the refusal of the transport is lost: *transport.AuthError",
		"takes a 404 for a failure of the source":           "an accession that the source does not have gave",
		"reaches the network by itself":                     "asked lines.example by http.DefaultTransport",
		"writes in the working folder":                      "left answer.cache in the folder",
		"writes in the temporary folder":                    "in the folder",
		"leaves a goroutine":                                "found unexpected goroutines",
		"asks for a file it lists":                          "https://lines.example/S1.fastq.gz is a file, and Fetch asked for it",
		"lists a format that Colligo does not know":         `S1.fastq.gz is of the format "docx"`,
		"says nothing of the format of a file":              `S1.fastq.gz is of the format ""`,
		"declares a count below zero":                       "S1 declares -1 reads",
		"declares fewer bases than reads":                   "S1 declares 10 reads and 9 bases",
		"resolves no file":                                  "Resolve(S1) gave",
		"lists no file":                                     "declared no file",
		"sets a run aside without a reason":                 "S3 is set aside, and neither its status nor the one of a file says why",
		"says that a run it does not have replaced another": "S3 says that S4 replaced it, and neither Samples nor an issue has that run",
		"sets aside a file on a host it does not declare":   "https://elsewhere.example/S3.fastq.gz is not on a host that the adapter declares",
		"gives a run twice":                                 "S1 is given twice",
		"panics at a strange name":                          `made the adapter panic: a flag`,
		"gives a name that leaves the folder":               `the file name "../../etc/passwd" is one in another folder`,
		"makes a name that leaves the folder":               `the file name "../../etc/passwd.fastq.gz" is one in another folder`,
		"makes a name and does not say from what":           "the answer for ACC1 does not have S1.fastq.gz, which names a file that it lists",
	}
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for broken, want := range rules {
		t.Run(broken, func(t *testing.T) {
			t.Parallel()
			folder := t.TempDir()
			cmd := exec.Command(program, "-test.run=^TestBrokenAdapterChild$", "-test.count=1")
			cmd.Dir = folder
			cmd.Env = append(os.Environ(), "SOURCETEST_BROKEN="+broken, "TMPDIR="+folder)
			out, err := cmd.CombinedOutput()
			var exit *exec.ExitError
			if !errors.As(err, &exit) {
				t.Fatalf("the suite passed an adapter that %s (%v):\n%s", broken, err, out)
			}
			if !strings.Contains(string(out), want) {
				t.Fatalf("an adapter that %s failed, but not with %q:\n%s", broken, want, out)
			}
		})
	}
}
