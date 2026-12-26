package main

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/secret"
	"github.com/colligo-go/colligo/transport"
)

const repeats = "../../../../source/dfam/testdata"

type releases func(body []byte) []byte

func (r releases) Get(_ context.Context, endpoint secret.Endpoint, _ *transport.ByteRange) (*transport.Response, error) {
	release, file, _ := strings.Cut(strings.TrimPrefix(endpoint.String(), "https://www.dfam.org/releases/Dfam_"), "/families/")
	body, err := os.ReadFile(filepath.Join(repeats, release+"_"+file))
	if err != nil {
		return nil, err
	}
	body = r(body)
	return &transport.Response{Status: 200, ContentLength: int64(len(body)), Body: io.NopCloser(bytes.NewReader(body))}, nil
}

func executeDfam(net transport.Transport) (code int, out string) {
	var printed bytes.Buffer
	var codes []int
	for _, sum := range ofDfam {
		codes = append(codes, sum.compare(repeats, net, &printed, &printed))
	}
	return verdict(codes...), printed.String()
}

func TestTheRecordedMD5OfEachFileOfDfamIsCompared(t *testing.T) {
	code, out := executeDfam(releases(func(body []byte) []byte { return body }))
	if code != exitClean || strings.Count(out, "ok     ") != 4 {
		t.Fatalf("code %d\n%s", code, out)
	}
	code, out = executeDfam(releases(func(body []byte) []byte {
		return bytes.Replace(body, []byte("8095b88e"), []byte("0095b88e"), 1)
	}))
	if code != exitDrift || strings.Count(out, "DRIFT ") != 1 || !strings.Contains(out, "md5 of Dfam-RepeatMasker.lib.gz was 8095b88e8bb837b310f65d4114a3f91d, is now 0095b88e8bb837b310f65d4114a3f91d") {
		t.Fatalf("code %d\n%s", code, out)
	}
}
