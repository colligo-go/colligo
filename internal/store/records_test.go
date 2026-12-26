package store

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
)

func TestARawResponseComesBackAsItWasRead(t *testing.T) {
	s, run := runOn(t, freshName(t))
	ctx := context.Background()
	url, err := secret.NewEndpoint("https://www.ebi.ac.uk/ena/portal/api/filereport?accession=PRJ1&result=read_run")
	if err != nil {
		t.Fatal(err)
	}
	body := bytes.Repeat([]byte("run_accession\tfastq_ftp\n"), 500)
	if err := run.SaveSource(ctx, Source{ID: "ena", Classification: "public"}); err != nil {
		t.Fatal(err)
	}
	for i, b := range [][]byte{[]byte("first"), body} {
		raw := model.RawResponse{Source: "ena", URL: url, StatusCode: 200, FetchedAt: time.Unix(int64(i), 0), Body: b}
		if err := run.SaveRawResponse(ctx, "PRJ1", raw); err != nil {
			t.Fatal(err)
		}
	}
	if err := run.End(0); err != nil {
		t.Fatal(err)
	}
	got, ok, err := s.RawResponse(ctx, "ena", "PRJ1")
	if err != nil || !ok || !bytes.Equal(got, body) {
		t.Fatalf("got %d bytes, %v, %v: want the last response", len(got), ok, err)
	}
	var endpoint, hash string
	var stored, size int
	if err := s.db.QueryRow(`SELECT endpoint, body_hash, length(body), body_size FROM raw_responses ORDER BY id DESC LIMIT 1`).Scan(&endpoint, &hash, &stored, &size); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(endpoint, "?") || len(hash) != 64 || size != len(body) || stored >= size {
		t.Fatalf("endpoint %s hash %s stored %d of %d", endpoint, hash, stored, size)
	}
	if _, ok, err := s.RawResponse(ctx, "ena", "PRJ2"); ok || err != nil {
		t.Fatalf("an accession never read came back: %v %v", ok, err)
	}
}

func TestAnExperimentTakesTheTypeThatIsDeclaredAndKeepsItWhenNoneIs(t *testing.T) {
	d := newDeclaring(t)
	ctx := context.Background()
	fetched := func(e Experiment) error { return d.run.SaveExperiment(ctx, e) }
	adopted := func(e Experiment) error {
		_, err := d.run.DeclareAdopted(ctx, e, nil, nil)
		return err
	}
	for i, step := range []struct {
		save      func(Experiment) error
		typ, want string
	}{
		{fetched, "unknown", "unknown"},
		{fetched, "rnaseq", "rnaseq"},
		{fetched, "unknown", "rnaseq"},
		{adopted, "unknown", "rnaseq"},
		{adopted, "singlecell", "singlecell"},
		{fetched, "generic", "generic"},
	} {
		if err := step.save(Experiment{ID: "PRJ1", Source: "ena", Type: step.typ}); err != nil {
			t.Fatal(err)
		}
		held, err := d.s.Experiments(ctx)
		if err != nil || len(held) != 1 || held[0].Type != step.want {
			t.Errorf("step %d: %+v (%v), want the type %s", i, held, err, step.want)
		}
	}
}

func TestAMisdeclaredRunStaysOpenUntilItIsFoundNoMore(t *testing.T) {
	d := newDeclaring(t)
	ctx := context.Background()
	if err := d.run.saveDiscrepancy(ctx, Discrepancy{Experiment: "PRJ1", Field: "source_row_rejected", Declared: "SRR9", Severity: model.Blocking}); err != nil {
		t.Fatal(err)
	}
	hic := Discrepancy{Experiment: "PRJ1", Field: "library_mismatch", Declared: "SRR1", Observed: "Hi-C", Severity: model.Blocking}
	alone := Discrepancy{Experiment: "PRJ1", Field: "barcode_read_missing", Declared: "SRR2", Observed: "only SRR2.fastq.gz", Severity: model.Blocking}
	short := Discrepancy{Experiment: "PRJ1", Field: "chemistry_mismatch", Declared: "SRR3", Observed: "26 bases", Severity: model.Blocking}
	twice := Discrepancy{Experiment: "PRJ1", Field: "source_run_replaced", Declared: "SRR4", Observed: "SRR5 is in its place", Severity: model.Blocking}
	for _, found := range [][]Discrepancy{{hic, alone, short, twice}, {alone, short, twice}, {short, hic}, nil} {
		want := []string{"source_row_rejected SRR9"}
		for _, f := range found {
			want = append(want, f.Field+" "+f.Declared+" "+f.Observed)
		}
		if err := d.run.SaveMisdeclaredRuns(ctx, "PRJ1", found); err != nil {
			t.Fatal(err)
		}
		if got := d.open(); !slices.Equal(got, want) {
			t.Errorf("open %q, want %q", got, want)
		}
	}
	var rows int
	if err := d.s.db.QueryRow(`SELECT count(*) FROM discrepancies WHERE field <> 'source_row_rejected'`).Scan(&rows); err != nil || rows != 5 {
		t.Errorf("%d rows (%v): a run found again keeps the row it has", rows, err)
	}
}

func TestAReferenceAssetKeepsItsLastConfidence(t *testing.T) {
	s, run := runOn(t, freshName(t))
	ctx := context.Background()
	f := declaredFile(t, s, run)
	asset := ReferenceAsset{File: f.ID(), Experiment: "PRJ1", Kind: "gtf", Assembly: "GRCh38", Release: "GENCODE 44", Confidence: "inferred"}
	if err := run.SaveReferenceAsset(ctx, asset); err != nil {
		t.Fatal(err)
	}
	asset.Confidence = "confirmed"
	if err := run.SaveReferenceAsset(ctx, asset); err != nil {
		t.Fatal(err)
	}
	if err := run.saveDiscrepancy(ctx, Discrepancy{Experiment: "PRJ1", File: f.ID(), Field: "release_unconfirmed", Declared: "GENCODE 44", Observed: strings.Repeat("b", 32), Severity: model.Blocking}); err != nil {
		t.Fatal(err)
	}
	if err := run.saveDiscrepancy(ctx, Discrepancy{Experiment: "PRJ1", Field: "file_count", Severity: model.Advisory}); err != nil {
		t.Fatal(err)
	}
	if err := run.End(0); err != nil {
		t.Fatal(err)
	}
	var n int
	var confidence string
	if err := s.db.QueryRow(`SELECT count(*), max(release_confidence) FROM reference_assets`).Scan(&n, &confidence); err != nil || n != 1 || confidence != "confirmed" {
		t.Fatalf("%d assets, confidence %s (%v)", n, confidence, err)
	}
	var blocking, withoutFile int
	if err := s.db.QueryRow(`SELECT count(*) FILTER (WHERE severity = 'blocking'), count(*) FILTER (WHERE file_id IS NULL AND declared IS NULL) FROM discrepancies`).Scan(&blocking, &withoutFile); err != nil || blocking != 1 || withoutFile != 1 {
		t.Fatalf("%d blocking, %d without file (%v)", blocking, withoutFile, err)
	}
}

func TestAnAssetWithAnUnknownConfidenceIsRefusedBeforeTheWriter(t *testing.T) {
	s, run := runOn(t, freshName(t))
	f := declaredFile(t, s, run)
	var schema *SchemaError
	err := run.SaveReferenceAsset(context.Background(), ReferenceAsset{File: f.ID(), Experiment: "PRJ1", Kind: "gtf", Assembly: "GRCh38", Confidence: "maybe"})
	if !errors.As(err, &schema) {
		t.Fatalf("a confidence outside confirmed and inferred: %v", err)
	}
	if err := run.SaveReferenceAsset(context.Background(), ReferenceAsset{File: f.ID(), Experiment: "PRJ1", Kind: "gtf", Assembly: "GRCh38", Confidence: "inferred"}); err != nil {
		t.Fatalf("the refusal stopped the writer: %v", err)
	}
}
