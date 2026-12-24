package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/internal/verifier"
)

const canary = "COLLIGO_CANARY_7f3a"

type answeringNetwork struct {
	body  []byte
	asked []string
}

func (a *answeringNetwork) RoundTrip(req *http.Request) (*http.Response, error) {
	a.asked = append(a.asked, req.URL.String())
	header := http.Header{}
	header.Set("Content-Type", "text/plain")
	header.Set("Set-Cookie", "session="+canary)
	header.Set("Retry-After", "0")
	return &http.Response{
		StatusCode:    http.StatusOK,
		Header:        header,
		ContentLength: int64(len(a.body)),
		Body:          io.NopCloser(bytes.NewReader(a.body)),
		Request:       req,
	}, nil
}

func answerEveryRequest(t *testing.T, body []byte) *answeringNetwork {
	t.Helper()
	network := &answeringNetwork{body: body}
	saved := http.DefaultTransport
	http.DefaultTransport = network
	t.Cleanup(func() { http.DefaultTransport = saved })
	return network
}

func withCanaryColumn(body []byte) []byte {
	lines := strings.Split(strings.TrimRight(string(body), "\n"), "\n")
	lines[0] += "\tcomment"
	for i := 1; i < len(lines); i++ {
		lines[i] += "\t" + canary + " in the body"
	}
	return []byte(strings.Join(lines, "\n") + "\n")
}

func canaryFolder(t *testing.T) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), canary)
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeDecompressed(t, dir, syntheticRun(specOf(t, "DRR021374")))
	t.Chdir(dir)
}

func TestDebugLogsEachMetadataRequestAndLeaksNoPathURLCredentialOrBody(t *testing.T) {
	network := answerEveryRequest(t, withCanaryColumn(recorded(t, "DRR021374")))
	canaryFolder(t)
	address := "https://reader:" + canary + "@www.ebi.ac.uk/ena/browser/view/DRR021374?token=" + canary + "#" + canary
	var out, errb bytes.Buffer
	code := run([]string{"--debug", "check", "--json", "--source", address, "DRR021374_1.fastq", "DRR021374_2.fastq"}, &out, &errb)
	if code != verifier.ExitOK {
		t.Fatalf("exit %d\n%s\n%s", code, out.String(), errb.String())
	}
	if len(network.asked) != 1 {
		t.Fatalf("%d requests: %v", len(network.asked), network.asked)
	}
	for where, text := range map[string]string{"--debug stderr": errb.String(), "--json stdout": out.String(), "the request": network.asked[0]} {
		if strings.Contains(text, canary) {
			t.Errorf("%s holds the canary:\n%s", where, text)
		}
	}
	var doc map[string]any
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
		t.Fatalf("with --debug, stdout must stay one JSON document: %v\n%s", err, out.String())
	}
	for _, want := range []string{
		"msg=\"http request\"", "url=https://www.ebi.ac.uk/ena/portal/api/filereport", "range=none", "attempt=1",
		"msg=\"http response\"", "status=200", "elapsed=", "content_type=text/plain", "retry_after=0s",
		"msg=\"source response body\"", "size=", "blake3=",
		"msg=\"source response parsed\"", "runs=1",
	} {
		if !strings.Contains(errb.String(), want) {
			t.Errorf("the debug log lacks %q:\n%s", want, errb.String())
		}
	}
}

func TestDebugIsOffByDefaultAndTakenByEveryCommand(t *testing.T) {
	answerEveryRequest(t, recorded(t, "DRR021374"))
	canaryFolder(t)
	if code, _, errText := invoke("check", "--source", "ena", "DRR021374_1.fastq", "DRR021374_2.fastq"); code != verifier.ExitOK || errText != "" {
		t.Errorf("without --debug: exit %d, stderr %q", code, errText)
	}
	if _, _, errText := invoke("check", "--debug", "--source", "ena", "DRR021374_1.fastq", "DRR021374_2.fastq"); !strings.Contains(errText, "level=DEBUG") {
		t.Errorf("--debug after the command logged nothing: %q", errText)
	}
	for _, args := range [][]string{
		{"validate", "--debug", "DRR021374_1.fastq"},
		{"identify", "--debug", "DRR021374_1.fastq"},
		{"--debug", "validate", "DRR021374_1.fastq"},
	} {
		if code, _, errText := invoke(args...); code == verifier.ExitUsage {
			t.Errorf("%v: usage error %q", args, errText)
		}
	}
}

func TestDebugLogsAnUnusableResponseWithoutItsBody(t *testing.T) {
	canaryFolder(t)
	answerEveryRequest(t, []byte("not a table "+canary+"\n"))
	code, _, errText := invoke("--debug", "check", "--source", "ena:DRR021374", "DRR021374_1.fastq", "DRR021374_2.fastq")
	if code != verifier.ExitFatal {
		t.Fatalf("exit %d\n%s", code, errText)
	}
	if !strings.Contains(errText, "msg=\"source response unusable\"") || !strings.Contains(errText, "size=") {
		t.Errorf("the parse error is not logged:\n%s", errText)
	}
	if strings.Contains(errText, canary) {
		t.Errorf("the body reached stderr:\n%s", errText)
	}
}
