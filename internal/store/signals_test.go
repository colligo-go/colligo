package store

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/internal/facts"
)

func openLinks(t *testing.T) *Store {
	t.Helper()
	dump, err := os.ReadFile(filepath.Join("testdata", "contract", "scribo_links.sql"))
	if err != nil {
		t.Fatal(err)
	}
	s, err := openLocal(t, databaseFrom(t, string(dump)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func rootOf(t *testing.T, content string) string {
	t.Helper()
	res, err := facts.Compute(context.Background(), strings.NewReader(content), facts.Options{ComputeHashes: true})
	if err != nil {
		t.Fatal(err)
	}
	return res.RootHex()
}

func TestTheSignalThatScriboWroteIsRead(t *testing.T) {
	one := rootOf(t, "one\n")
	got, err := openLinks(t).Signals(context.Background())
	if err != nil || len(got) != 1 || len(got[one]) != 1 || got[one][0].At == "" {
		t.Fatalf("%v (%v)", got, err)
	}
	got[one][0].At = ""
	want := Signal{Kind: SignalSuspect, Source: "invariant:mapped in [0, 100]", Detail: `{"field":"mapped","limit":100,"record_key":[["sample","S2"]],"table":"rnaseq_qc","value":101}`}
	if got[one][0] != want {
		t.Fatalf("got  %+v\nwant %+v", got[one][0], want)
	}
}

func TestTheSignalsThatCountAreTheLastWordOfEachSource(t *testing.T) {
	d := newDeclaring(t)
	ctx := context.Background()
	if got, err := d.s.Signals(ctx); err != nil || got != nil {
		t.Fatalf("a study that Scribo never touched: %v, %v", got, err)
	}
	for _, statement := range []string{
		InputSignalsDDL,
		`INSERT INTO input_signals (run_id, input_root, signal, source, detail, created_at) VALUES
			(1, 'aa', 'suspect', 'invariant:a <= b', '{"value":9}', 't1'),
			(1, 'aa', 'suspect', 'outlier:rate', '{"z":7}', 't2'),
			(1, 'bb', 'identity_confirmed', 'somalier', '{}', 't3'),
			(1, 'aa', 'suspect', 'invariant:a <= b', '{"value":8}', 't4'),
			(1, 'aa', 'identity_mismatch', 'somalier', '{}', 't5'),
			(1, 'aa', 'identity_mismatch', 'ngscheckmate', '{}', 't6'),
			(1, 'aa', 'identity_confirmed', 'somalier', '{}', 't7'),
			(1, 'bb', 'identity_mismatch', 'somalier', '{"relatedness":0.02}', 't8'),
			(1, 'bb', 'suspect', 'somalier', '{}', 't9')`,
	} {
		if _, err := d.s.db.ExecContext(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	got, err := d.s.Signals(ctx)
	want := map[string][]Signal{
		"aa": {{SignalSuspect, "outlier:rate", `{"z":7}`, "t2"}, {SignalSuspect, "invariant:a <= b", `{"value":8}`, "t4"}, {SignalIdentityMismatch, "ngscheckmate", "{}", "t6"}, {SignalIdentityConfirmed, "somalier", "{}", "t7"}},
		"bb": {{SignalIdentityMismatch, "somalier", `{"relatedness":0.02}`, "t8"}, {SignalSuspect, "somalier", "{}", "t9"}},
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %v (%v)\nwant %v", got, err, want)
	}
}
