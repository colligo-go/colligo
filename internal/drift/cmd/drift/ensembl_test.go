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

const species = "../../../../source/ensembl/testdata"

type archive func(body []byte) []byte

func (a archive) Get(_ context.Context, endpoint secret.Endpoint, _ *transport.ByteRange) (*transport.Response, error) {
	at := strings.Split(strings.TrimPrefix(endpoint.String(), "https://ftp.ensembl.org/pub/release-"), "/")
	what := "gtf"
	if at[1] == "fasta" {
		what = at[3]
	}
	body, err := os.ReadFile(filepath.Join(species, at[2]+"_"+at[0]+"."+what+".CHECKSUMS"))
	if err != nil {
		return nil, err
	}
	body = a(body)
	return &transport.Response{Status: 200, ContentLength: int64(len(body)), Body: io.NopCloser(bytes.NewReader(body))}, nil
}

func executeEnsembl(net transport.Transport) (code int, out string) {
	var printed bytes.Buffer
	var codes []int
	for _, list := range ofEnsembl {
		codes = append(codes, list.compare(species, net, &printed, &printed))
	}
	return verdict(codes...), printed.String()
}

func TestTheRecordedListsOfEnsemblAreComparedOneByOne(t *testing.T) {
	code, out := executeEnsembl(archive(func(body []byte) []byte { return body }))
	if code != exitClean || strings.Count(out, "ok     ") != 7 {
		t.Fatalf("code %d\n%s", code, out)
	}
	code, out = executeEnsembl(archive(func(body []byte) []byte {
		return bytes.Replace(body, []byte("49151 137815"), []byte("49152 137815"), 1)
	}))
	if code != exitDrift || strings.Count(out, "DRIFT ") != 1 || !strings.Contains(out, "sum of Homo_sapiens.GRCh38.116.gtf.gz was 49151 137815, is now 49152 137815") {
		t.Fatalf("code %d\n%s", code, out)
	}
}
