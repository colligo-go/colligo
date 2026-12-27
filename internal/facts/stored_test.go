package facts

import (
	"bytes"
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/internal/format"
	"github.com/colligo-go/colligo/model"
)

func TestAReadWithoutExtractorsCompletedFromTheStoreIsTheFullRead(t *testing.T) {
	for name, data := range map[string][]byte{"plain": makeFastq(500), "gzip": gz(t, makeFastq(500)), "bgzf": bgzf(t, makeFastq(500), true)} {
		t.Run(name, func(t *testing.T) {
			full, err := Compute(context.Background(), bytes.NewReader(data), Options{ComputeHashes: true})
			if err != nil {
				t.Fatal(err)
			}
			if !Reusable(full.Facts) {
				t.Fatalf("facts of the current extractors are not reusable: %+v", full.Facts)
			}
			bare, err := Compute(context.Background(), bytes.NewReader(data), Options{ComputeHashes: true, SkipExtractors: true})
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
	full, err := Compute(context.Background(), bytes.NewReader(gz(t, makeFastq(50))), Options{ComputeHashes: true})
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

func TestAContentThatNoFactNamesIsReadAgain(t *testing.T) {
	for name, data := range map[string][]byte{
		"a BAM":           bgzf(t, []byte("BAM\x01\x00\x00\x00\x00\x00\x00\x00\x00"), true),
		"unknown content": gz(t, []byte("neither a read nor a sequence\n")),
	} {
		full, err := Compute(context.Background(), bytes.NewReader(data), Options{ComputeHashes: true})
		if err != nil {
			t.Fatal(err)
		}
		if Reusable(full.Facts) {
			t.Errorf("%s: only its container has a fact, and a read without extractors would not know that it holds %s", name, full.Content)
		}
	}
}

func TestWhatIsKeptOfAContentIsWhatItsReadFound(t *testing.T) {
	full, err := Compute(context.Background(), bytes.NewReader(gz(t, makeFastq(50))), Options{ComputeHashes: true})
	if err != nil {
		t.Fatal(err)
	}
	older := full.Facts[slices.IndexFunc(full.Facts, func(f model.Fact) bool { return f.Kind == "records" })]
	older.ExtractorVersion, older.Value = "fastq-1", json.RawMessage(`{"records":1}`)
	newer := older
	newer.ExtractorVersion, newer.Value = "fastq-10", json.RawMessage(`{"records":10}`)
	got, err := Kept(full.RootHex(), append([]model.Fact{older}, full.Facts...))
	if err != nil || got.Root != full.Root || got.Size != full.Size || got.MD5 != full.MD5 || got.SHA256 != full.SHA256 || !reflect.DeepEqual(got.Facts, full.Facts) {
		t.Fatalf("kept %+v (%v)\nread %+v", got, err, full)
	}
	got, err = Kept(full.RootHex(), append(slices.Clone(full.Facts), newer))
	if f, ok := got.Fact("records"); err != nil || !ok || string(f.Value) != `{"records":10}` {
		t.Fatalf("records %s (%v): fastq-10 is newer than %s", f.Value, err, format.ContentFastq)
	}
	if _, ok := got.Fact("read_ends"); ok {
		t.Fatal("what the older version found is mixed with the newer one")
	}
}

func TestAStudyThatKeptNoWholeDigestIsNotBelieved(t *testing.T) {
	root := strings.Repeat("ab", 32)
	digests := func(value string) []model.Fact {
		return []model.Fact{{Kind: "digests", ExtractorVersion: "digests-1", Value: json.RawMessage(value)}}
	}
	md5, sha := strings.Repeat("0", 32), strings.Repeat("0", 64)
	for name, c := range map[string]struct {
		root   string
		stored []model.Fact
	}{
		"a root that is not one": {"ab", digests(`{"md5":"` + md5 + `","sha256":"` + sha + `","size":1}`)},
		"no digest":              {root, nil},
		"no JSON":                {root, digests(`{`)},
		"an MD5 too long":        {root, digests(`{"md5":"` + sha + `","sha256":"` + sha + `","size":1}`)},
		"a SHA-256 too long":     {root, digests(`{"md5":"` + md5 + `","sha256":"` + sha + sha + `","size":1}`)},
		"a short MD5":            {root, digests(`{"md5":"00","sha256":"` + sha + `","size":1}`)},
		"a SHA-256 of letters":   {root, digests(`{"md5":"` + md5 + `","sha256":"zz","size":1}`)},
	} {
		if got, err := Kept(c.root, c.stored); err == nil {
			t.Errorf("%s: %+v", name, got)
		}
	}
	if got, err := Kept(root, digests(`{"md5":"`+md5+`","sha256":"`+sha+`","size":0}`)); err != nil || got.Size != 0 {
		t.Errorf("an empty file: %+v (%v)", got, err)
	}
}

func TestAReadOfTheTreeAloneFindsTheSameRootAndNothingElse(t *testing.T) {
	data := gz(t, makeFastq(500))
	full, err := Compute(context.Background(), bytes.NewReader(data), Options{ComputeHashes: true})
	if err != nil {
		t.Fatal(err)
	}
	got, err := Compute(context.Background(), bytes.NewReader(data), Options{ComputeTree: true, SkipExtractors: true})
	if err != nil || got.Root != full.Root || !slices.Equal(got.Groups, full.Groups) || got.Size != full.Size {
		t.Fatalf("%x of %d bytes, want %x of %d (%v)", got.Root, got.Size, full.Root, full.Size, err)
	}
	if got.MD5 != [16]byte{} || got.SHA256 != [32]byte{} || len(got.Facts) != 0 {
		t.Fatalf("a read of the tree alone also computed %x %x %+v", got.MD5, got.SHA256, got.Facts)
	}
}
