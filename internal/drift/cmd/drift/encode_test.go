package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/secret"
	"github.com/colligo-go/colligo/transport"
)

const experiments = "../../../../source/encode/testdata"

type portal map[string]func(body []byte) ([]byte, error)

func (p portal) Get(_ context.Context, endpoint secret.Endpoint, _ *transport.ByteRange) (*transport.Response, error) {
	target, err := url.Parse(endpoint.Reveal())
	if err != nil {
		return nil, err
	}
	accession := filepath.Base(target.Query().Get("dataset"))
	body, err := os.ReadFile(filepath.Join(experiments, accession+".json"))
	if err != nil {
		return nil, err
	}
	if change, listed := p[accession]; listed {
		if body, err = change(body); err != nil {
			return nil, err
		}
	}
	return &transport.Response{Status: 200, ContentType: "application/json", ContentLength: int64(len(body)), Body: io.NopCloser(bytes.NewReader(body))}, nil
}

func executeEncode(p portal) (int, string, string) {
	var out, errOut bytes.Buffer
	code := ofENCODE.compare(experiments, p, &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestUnchangedExperimentsAreClean(t *testing.T) {
	if code, out, errOut := executeEncode(portal{}); code != exitClean || strings.Count(out, "ok     ENCSR") != 12 {
		t.Fatalf("code %d\n%s\n%s", code, out, errOut)
	}
}

func TestWhatThePortalSaysOfAFileNowIsDrift(t *testing.T) {
	replace := func(was, is string) func([]byte) ([]byte, error) {
		return func(body []byte) ([]byte, error) {
			if !bytes.Contains(body, []byte(was)) {
				return nil, errors.New("the recording has no " + was)
			}
			return bytes.Replace(body, []byte(was), []byte(is), 1), nil
		}
	}
	gone := func([]byte) ([]byte, error) { return nil, &transport.NotFoundError{} }
	for name, c := range map[string]struct {
		experiment string
		change     func([]byte) ([]byte, error)
		says       []string
	}{
		"revoked":                         {"ENCSR957EIW", replace(`"status": "released"`, `"status": "revoked"`), []string{"it was taken, is now set aside", "status was public, is now revoked"}},
		"archived beside one that is not": {"ENCSR000EXI", replace(`"status": "released"`, `"status": "archived"`), []string{"status of ENCFF", "was public, is now archived"}},
		"one read released again":         {"ENCSR176BAH", replace(`"status": "revoked"`, `"status": "released"`), []string{"status of ENCFF408TVU_1.fastq.gz was revoked, is now public"}},
		"a field under another name":      {"ENCSR957EIW", replace(`"md5sum"`, `"md5"`), []string{"adapter: "}},
		"an experiment that is gone":      {"ENCSR000AEM", gone, []string{"adapter: result was ok, is now not_found"}},
		"a revoked one that is gone":      {"ENCSR176BAH", gone, []string{"no longer returned"}},
	} {
		code, out, errOut := executeEncode(portal{c.experiment: c.change})
		if code != exitDrift || !strings.Contains(out, "DRIFT  "+c.experiment+".json") || !strings.Contains(out, "1 of 12 recorded answers of ENCODE are not what it gives today") {
			t.Errorf("%s: code %d\n%s%s", name, code, out, errOut)
		}
		if strings.Contains(out, "adapter: result") && strings.Contains(out, "no longer returned") {
			t.Errorf("%s: another result, and each run that it lacks:\n%s", name, out)
		}
		for _, says := range c.says {
			if !strings.Contains(out, says) {
				t.Errorf("%s: missing %q:\n%s", name, says, out)
			}
		}
	}
}

func TestAnOutageOfThePortalIsNotDrift(t *testing.T) {
	down := func([]byte) ([]byte, error) {
		return nil, &transport.RetryExhaustedError{Attempts: 4, Err: errors.New("503")}
	}
	if code, out, errOut := executeEncode(portal{"ENCSR000AEM": down}); code != exitFailure || strings.Contains(out, "DRIFT") || !strings.Contains(errOut, "not drift") {
		t.Fatalf("code %d\n%s\n%s", code, out, errOut)
	}
}
