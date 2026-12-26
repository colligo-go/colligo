package encode

import (
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTheRecordedAnswersAreOfTheRequestThatTheAdapterMakes(t *testing.T) {
	metas, err := filepath.Glob(filepath.Join("testdata", "*.meta.json"))
	if err != nil || len(metas) != 12 {
		t.Fatalf("%d recorded answers, %v", len(metas), err)
	}
	for _, path := range metas {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var recorded struct{ URL string }
		if err := json.Unmarshal(raw, &recorded); err != nil {
			t.Fatal(err)
		}
		asked, err := url.Parse(recorded.URL)
		if err != nil {
			t.Fatal(err)
		}
		accession := strings.TrimSuffix(filepath.Base(path), ".json.meta.json")
		if query := searchFor(accession).Encode(); asked.Path != "/search/" || query != asked.RawQuery {
			t.Errorf("%s: the adapter asks for %s, and the answer is of %s", accession, query, asked.RawQuery)
		}
	}
}
