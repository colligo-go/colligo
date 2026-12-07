package store

import "testing"

func TestTheSetHashIsOfTheSetNotOfTheOrder(t *testing.T) {
	a := SetHash([]FileID{"b", "a", "c"})
	if a != SetHash([]FileID{"c", "b", "a", "a"}) || len(a) != 64 {
		t.Fatalf("order or a repeated identity changed the hash: %s", a)
	}
	if a == SetHash([]FileID{"a", "b"}) || a == SetHash([]FileID{"a", "b", "c", "d"}) {
		t.Fatal("a file removed or added left the hash unchanged")
	}
	if SetHash([]FileID{"ab", "c"}) == SetHash([]FileID{"a", "bc"}) {
		t.Fatal("identities run together")
	}
}
