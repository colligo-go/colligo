package manifest

import (
	"bytes"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/secret"
	"github.com/colligo-go/colligo/verifier"
)

func TestLockIsSortedStableAndHoldsNoTime(t *testing.T) {
	reads, bases := int64(20), int64(1000)
	root := strings.Repeat("ab", 32)
	entries := []LockEntry{
		{Name: secret.NewName("b.fastq.gz"), BLAKE3: root, Size: 10, Format: "fastq/gzip", Reads: &reads, Bases: &bases},
		{Name: secret.NewName("a file.gtf"), BLAKE3: root, Size: 5, Format: "gtf", Release: "gencode-44", Coord: "ucsc"},
	}
	var first, second bytes.Buffer
	if err := WriteLock(&first, entries); err != nil {
		t.Fatal(err)
	}
	if err := WriteLock(&second, []LockEntry{entries[1], entries[0]}); err != nil {
		t.Fatal(err)
	}
	want := "colligo-lock 1\n" +
		"\"a file.gtf\" blake3=" + root + " size=5 format=gtf release=gencode-44 coord=ucsc\n" +
		"b.fastq.gz blake3=" + root + " size=10 format=fastq/gzip reads=20 bases=1000\n"
	if first.String() != want || second.String() != want {
		t.Fatalf("lock:\n%s\nother order:\n%s", first.String(), second.String())
	}
}

func TestLockRefusesWhatItCannotPin(t *testing.T) {
	root := strings.Repeat("ab", 32)
	for reason, entries := range map[string][]LockEntry{
		"appears twice":  {{Name: secret.NewName("a"), BLAKE3: root}, {Name: secret.NewName("a"), BLAKE3: root}},
		"no BLAKE3 root": {{Name: secret.NewName("a"), BLAKE3: "short"}},
		"one field":      {{Name: secret.NewName("a"), BLAKE3: root, Release: "x y"}},
	} {
		if err := WriteLock(&bytes.Buffer{}, entries); err == nil || !strings.Contains(err.Error(), reason) {
			t.Errorf("%s: %v", reason, err)
		}
	}
}

func TestLockEntryTakesFormatAndCountsFromTheReport(t *testing.T) {
	reads := int64(7)
	e := LockEntryFor(secret.NewName("r.fastq.gz"), &verifier.FileReport{BLAKE3: "x", Size: 3, Container: "gzip", Content: "fastq", Reads: &reads})
	if e.Format != "fastq/gzip" || e.Reads != &reads || e.Bases != nil {
		t.Fatalf("%+v", e)
	}
	if formatOf("none", "fasta") != "fasta" || formatOf("bgzf", "") != "bgzf" {
		t.Fatal("format of a plain file or of a container alone")
	}
}
