package facts

import (
	"bytes"
	"context"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/colligo-go/colligo/model"
)

func TestAReadWithoutExtractorsCompletedFromTheStoreIsTheFullRead(t *testing.T) {
	for name, data := range map[string][]byte{"plain": makeFastq(500), "gzip": gz(t, makeFastq(500)), "bgzf": bgzf(t, makeFastq(500), true)} {
		t.Run(name, func(t *testing.T) {
			full, err := Compute(context.Background(), bytes.NewReader(data), Options{Hashes: true})
			if err != nil {
				t.Fatal(err)
			}
			if !Reusable(full.Facts) {
				t.Fatalf("facts of the current extractors are not reusable: %+v", full.Facts)
			}
			bare, err := Compute(context.Background(), bytes.NewReader(data), Options{Hashes: true, SkipExtractors: true})
			if err != nil {
				t.Fatal(err)
			}
			for _, f := range bare.Facts {
				if f.Kind != "digests" {
					t.Fatalf("a read without extractors took the fact %s", f.Kind)
				}
			}
			if bare.Root != full.Root || bare.MD5 != full.MD5 || bare.Size != full.Size {
				t.Fatal("a read without extractors computed other hashes")
			}
			got := WithStored(bare, full.Facts)
			if got.Content != full.Content || got.Container != full.Container || !reflect.DeepEqual(got.Facts, full.Facts) {
				t.Fatalf("completed read %s/%s %+v\nfull read %s/%s %+v", got.Container, got.Content, got.Facts, full.Container, full.Content, full.Facts)
			}
		})
	}
}

func TestFactsOfAnOlderExtractorAreNotReusable(t *testing.T) {
	full, err := Compute(context.Background(), bytes.NewReader(gz(t, makeFastq(50))), Options{Hashes: true})
	if err != nil {
		t.Fatal(err)
	}
	older := func(label string) []model.Fact {
		var out []model.Fact
		for _, f := range full.Facts {
			var v structureLabel
			if f.Kind == "structure" && json.Unmarshal(f.Value, &v) == nil && v.Format == label {
				f.ExtractorVersion = label + "-0"
			}
			out = append(out, f)
		}
		return out
	}
	for _, label := range []string{"gzip", "fastq"} {
		if Reusable(older(label)) {
			t.Errorf("facts whose %s extractor is older are reusable", label)
		}
	}
	if Reusable(nil) || Reusable([]model.Fact{{Kind: "digests", ExtractorVersion: "digests-1", Value: []byte(`{}`)}}) {
		t.Error("facts without a structure are reusable")
	}
	if Reusable(append(older("fastq"), full.Facts...)) != true {
		t.Error("facts of the current extractor kept beside older ones are not reusable")
	}
}
