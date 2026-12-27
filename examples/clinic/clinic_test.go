package main

import (
	"bytes"
	"compress/gzip"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/cmd/colligo/study"
	"github.com/colligo-go/colligo/source"
	"github.com/colligo-go/colligo/sourcetest"
	"github.com/colligo-go/colligo/transport"
)

const (
	host    = "data.clinic.example"
	patient = "COLLIGO_CANARY_PATIENT"
	key     = "COLLIGO_CANARY_KEY"
)

func reads(t *testing.T, base string) []byte {
	t.Helper()
	var out bytes.Buffer
	z := gzip.NewWriter(&out)
	for i := range 20 {
		fmt.Fprintf(z, "@read%d\n%s\n+\n%s\n", i, strings.Repeat(base, 50), strings.Repeat("F", 50))
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

type service struct {
	files map[string][]byte
	list  []byte
	asked map[string]bool
}

func newService(t *testing.T, ids ...string) *service {
	t.Helper()
	s := &service{files: map[string][]byte{}, asked: map[string]bool{}}
	var samples []any
	for _, id := range append([]string{"S01"}, ids...) {
		var files []map[string]any
		for mate, base := range map[string]string{"1": "A", "2": "C"} {
			name, data := "/files/"+id+"_R"+mate+".fastq.gz", reads(t, base)
			sum := md5.Sum(data)
			s.files[name] = data
			files = append(files, map[string]any{"url": "https://" + host + name, "md5": hex.EncodeToString(sum[:]), "size": len(data)})
		}
		samples = append(samples, map[string]any{"id": id, "patient": patient, "files": files})
	}
	var err error
	s.list, err = json.Marshal(map[string]any{"samples": samples})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func (s *service) RoundTrip(r *http.Request) (*http.Response, error) {
	s.asked[r.URL.Host] = true
	answer := func(status int, kind string, body []byte) (*http.Response, error) {
		return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {kind}}, Body: io.NopCloser(bytes.NewReader(body)), ContentLength: int64(len(body)), Request: r}, nil
	}
	data, listed := s.files[r.URL.Path]
	switch {
	case r.Header.Get("X-Clinic-Key") != key:
		return answer(http.StatusForbidden, "text/plain", []byte("who are you?"))
	case r.URL.Path == "/cohorts/C0001":
		return answer(http.StatusOK, "application/json", s.list)
	case listed:
		return answer(http.StatusOK, "application/gzip", data)
	}
	return answer(http.StatusNotFound, "text/plain", nil)
}

func TestConformance(t *testing.T) {
	sourcetest.Run(t, sourcetest.Case{
		New: Clinic(host), Found: "C0001", FoundBody: newService(t).list, NotFound: "C0404", ContentType: "application/json", Sentinel: patient,
	})
}

func (s *service) study(t *testing.T, experiments string) (folder, conf string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("a restricted study is refused on native Windows")
	}
	network := http.DefaultTransport
	http.DefaultTransport = s
	t.Cleanup(func() { http.DefaultTransport = network })
	folder = t.TempDir()
	if err := os.Chmod(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLINIC_KEY", key)
	conf = filepath.Join(folder, "colligo.toml")
	if err := os.WriteFile(conf, []byte("[study]\nname = \"trial\"\ndb = \"study.db\"\n\n[sources.clinic]\nclassification = \"restricted\"\ncredential_env = \"CLINIC_KEY\"\n"+experiments), 0o600); err != nil {
		t.Fatal(err)
	}
	return folder, conf
}

func TestASampleOfTheClinicIsLeftOutByTheIDThatTheClinicGivesIt(t *testing.T) {
	s := newService(t, "S02", "S03.T")
	folder, conf := s.study(t, "\n[experiments.C0001]\nleft_out = [\"S02: no consent\", \"S03.T: no consent\"]\n")
	for range 2 {
		var said bytes.Buffer
		if code := study.Run([]string{"fetch", "--config", conf, "clinic:C0001"}, &said, &said, Clinic(host)); code != 0 || !strings.Contains(said.String(), "2 of 2 files done") || !strings.Contains(said.String(), "the configuration leaves out 2 runs") {
			t.Fatalf("exit %d\n%s", code, said.String())
		}
	}
	held, err := os.ReadDir(filepath.Join(folder, "clinic", "C0001"))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range held {
		if strings.HasPrefix(f.Name(), "S02") || strings.HasPrefix(f.Name(), "S03") {
			t.Errorf("%s was downloaded", f.Name())
		}
	}
	var said bytes.Buffer
	if code := study.Run([]string{"status", "--config", conf, "--require-complete"}, &said, &said, Clinic(host)); code != 0 {
		t.Errorf("exit %d\n%s", code, said.String())
	}
}

func TestARestrictedStudyOfTheClinic(t *testing.T) {
	s := newService(t)
	folder, conf := s.study(t, "")
	var said bytes.Buffer
	for _, args := range [][]string{
		{"fetch", "--config", conf, "clinic:C0001"},
		{"status", "--config", conf, "--json"},
		{"verify", "--config", conf, "--deep"},
		{"recheck", "--config", conf, "--upstream"},
		{"manifest", "export", "--config", conf, "--out", filepath.Join(folder, "manifest.json")},
	} {
		if code := study.Run(args, &said, &said, Clinic(host)); code != 0 {
			t.Fatalf("%s: exit %d\n%s", args[0], code, said.String())
		}
	}
	if _, err := os.Stat(filepath.Join(folder, "clinic", "C0001", "S01_R2.fastq.gz")); err != nil {
		t.Error(err)
	}
	exported, err := os.ReadFile(filepath.Join(folder, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, hidden := range []string{patient, key, "C0001", "S01", folder} {
		if strings.Contains(said.String()+string(exported), hidden) {
			t.Errorf("%s is shown:\n%s%s", hidden, said.String(), exported)
		}
	}
	if len(s.asked) != 1 || !s.asked[host] {
		t.Errorf("asked %v", s.asked)
	}
}

func TestOnlyACommandOfAStudyRuns(t *testing.T) {
	for _, args := range [][]string{nil, {"check", "a.fastq"}} {
		var said bytes.Buffer
		if code := study.Run(args, &said, &said, Clinic(host)); code != 1 || !strings.Contains(said.String(), "fetch, adopt, verify") {
			t.Errorf("%q: exit %d\n%s", args, code, said.String())
		}
	}
	var said bytes.Buffer
	if code := study.Run([]string{"status"}, &said, &said, Clinic(host), Clinic(host)); code != 1 || !strings.Contains(said.String(), "already that of another") {
		t.Errorf("one adapter twice: exit %d\n%s", code, said.String())
	}
	said.Reset()
	unnamed := func(net transport.Transport) source.Source { return renamed{Clinic(host)(net)} }
	if code := study.Run([]string{"status"}, &said, &said, unnamed); code != 1 || !strings.Contains(said.String(), "is not in lower-case letters") {
		t.Errorf("an id that is none: exit %d\n%s", code, said.String())
	}
}

type renamed struct{ source.Source }

func (renamed) ID() string { return "The Clinic" }
