package store

import (
	"bytes"
	"context"
	"errors"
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
	if err := run.SaveDiscrepancy(ctx, Discrepancy{Experiment: "PRJ1", File: f.ID(), Field: "release_unconfirmed", Declared: "GENCODE 44", Observed: strings.Repeat("b", 32), Severity: model.Blocking}); err != nil {
		t.Fatal(err)
	}
	if err := run.SaveDiscrepancy(ctx, Discrepancy{Experiment: "PRJ1", Field: "file_count", Severity: model.Advisory}); err != nil {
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
