package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/secret"
	"github.com/colligo-go/colligo/transport"
)

const references = "../../../../source/gencode/testdata"

type release struct {
	mutate func(body []byte) []byte
	err    error
}

func (r release) Get(_ context.Context, endpoint secret.Endpoint, _ *transport.ByteRange) (*transport.Response, error) {
	if r.err != nil {
		return nil, r.err
	}
	url := endpoint.String()
	name := map[string]string{"release_19": "human_19", "release_44": "human_44", "release_M33": "mouse_M33"}[path.Base(path.Dir(url))]
	body, err := os.ReadFile(filepath.Join(references, name+".MD5SUMS"))
	if err != nil {
		return nil, err
	}
	if r.mutate != nil {
		body = r.mutate(body)
	}
	return &transport.Response{Status: 200, ContentLength: int64(len(body)), Body: io.NopCloser(bytes.NewReader(body))}, nil
}

func executeGencode(t *testing.T, dir string, source transport.Transport) (int, string, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := ofGENCODE.compare(dir, source, &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestUnchangedReleasesAreClean(t *testing.T) {
	code, out, errOut := executeGencode(t, references, release{})
	if code != exitClean || strings.Count(out, "ok     ") != 3 {
		t.Fatalf("code %d\n%s\n%s", code, out, errOut)
	}
}

func TestAChangedChecksumOfAPublishedReleaseIsDrift(t *testing.T) {
	code, out, _ := executeGencode(t, references, release{mutate: func(b []byte) []byte {
		return bytes.Replace(b, []byte("ee330cfe6d0654ba9b9cf434d5c1bfb1"), []byte("00000000000000000000000000000000"), 1)
	}})
	if code != exitDrift || !strings.Contains(out, "DRIFT  human_44.MD5SUMS") || !strings.Contains(out, "md5 of gencode.v44.annotation.gtf.gz") || !strings.Contains(out, "body: the checksums of a published release changed") {
		t.Fatalf("code %d\n%s", code, out)
	}
}

func TestARemovedFileIsDrift(t *testing.T) {
	code, out, _ := executeGencode(t, references, release{mutate: func(b []byte) []byte {
		var kept []string
		for _, line := range strings.Split(string(b), "\n") {
			if !strings.Contains(line, "transcripts.fa.gz") || strings.Contains(line, "_transcripts") {
				kept = append(kept, line)
			}
		}
		return []byte(strings.Join(kept, "\n"))
	}})
	if code != exitDrift || !strings.Contains(out, "error:") {
		t.Fatalf("code %d\n%s", code, out)
	}
}

func TestAnOutageOfGencodeIsNotDrift(t *testing.T) {
	code, _, errOut := executeGencode(t, references, release{err: errors.New("connection refused")})
	if code != exitFailure || !strings.Contains(errOut, "not drift") {
		t.Fatalf("code %d\n%s", code, errOut)
	}
}

func TestATamperedOrMissingMD5SUMSStopsTheJob(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"human_44.MD5SUMS", "human_44.MD5SUMS.meta.json"} {
		body, err := os.ReadFile(filepath.Join(references, name))
		if err != nil {
			t.Fatal(err)
		}
		if name == "human_44.MD5SUMS" {
			body = append(body, '\n')
		}
		if err := os.WriteFile(filepath.Join(dir, name), body, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if code, _, errOut := executeGencode(t, dir, release{}); code != exitFailure || !strings.Contains(errOut, "sha256") {
		t.Fatalf("code %d\n%s", code, errOut)
	}
	if code, _, _ := executeGencode(t, t.TempDir(), release{}); code != exitFailure {
		t.Fatalf("an empty directory gave %d", code)
	}
}
