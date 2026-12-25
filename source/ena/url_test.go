package ena

import (
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTheRecordedAnswersAreOfTheRequestsThatTheAdapterMakes(t *testing.T) {
	metas, err := filepath.Glob(filepath.Join("testdata", "*.meta.json"))
	if err != nil || len(metas) != 9 {
		t.Fatalf("%d recorded answers, %v", len(metas), err)
	}
	for _, path := range metas {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var recorded struct{ URL, Accession string }
		if err := json.Unmarshal(raw, &recorded); err != nil {
			t.Fatal(err)
		}
		asked, err := url.Parse(recorded.URL)
		if err != nil {
			t.Fatal(err)
		}
		accession := asked.Query().Get("accession") + recorded.Accession
		name, _, _ := strings.Cut(strings.TrimSuffix(filepath.Base(path), ".tsv.meta.json"), "-")
		endpoint, query := reportRequest(accession)
		if accession != name || asked.Path != "/ena/portal/api/"+endpoint || query.Encode() != asked.Query().Encode() {
			t.Errorf("%s of %s: the adapter asks %s?%s, and the answer is of %s?%s", filepath.Base(path), accession, endpoint, query.Encode(), asked.Path, asked.Query().Encode())
		}
	}
}
