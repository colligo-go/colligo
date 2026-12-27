package facts

import (
	"bytes"
	"context"
	"testing"
)

func TestTheBSDSumIsTheOneOfTheCommandSum(t *testing.T) {
	for size, want := range map[int]string{0: "00000 0", 1: "00000 1", 1024: "04102 1", 1025: "02191 2", 3<<20 + 1: "42996 3073"} {
		data := make([]byte, size)
		for i := range data {
			data[i] = byte(i * 7 % 251)
		}
		res, err := Compute(context.Background(), bytes.NewReader(data), Options{ComputeBSDSum: true})
		if err != nil || res.BSDSum() != want {
			t.Errorf("%d bytes give %q (%v), want %q", size, res.BSDSum(), err, want)
		}
	}
}

func TestTheBSDSumIsTakenOnlyWhenItIsAskedFor(t *testing.T) {
	data := gz(t, makeFastq(50))
	without, err := Compute(context.Background(), bytes.NewReader(data), Options{ComputeHashes: true})
	if err != nil {
		t.Fatal(err)
	}
	with, err := Compute(context.Background(), bytes.NewReader(data), Options{ComputeHashes: true, ComputeBSDSum: true})
	if err != nil {
		t.Fatal(err)
	}
	if without.BSDSum() != "" || with.BSDSum() == "" || len(with.Facts) != len(without.Facts)+1 {
		t.Errorf("%q without and %q with, %d and %d facts", without.BSDSum(), with.BSDSum(), len(without.Facts), len(with.Facts))
	}
	kept, err := Kept(with.RootHex(), with.Facts)
	if err != nil || kept.BSDSum() != with.BSDSum() {
		t.Errorf("a study gives back %q (%v), and the read had %q", kept.BSDSum(), err, with.BSDSum())
	}
}
