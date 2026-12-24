package store

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/colligo-go/colligo/secret"
)

func TestTheBaselineIsTheStatToTheNanosecond(t *testing.T) {
	path := filepath.Join(t.TempDir(), "reads.fastq")
	if err := os.WriteFile(path, []byte("@r\nA\n+\nI\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 6, 10, 0, 0, 123456789, time.UTC)
	if err := os.Chtimes(path, at, at); err != nil {
		t.Fatal(err)
	}
	b, err := StatBaseline(secret.NewName(path))
	if err != nil {
		t.Fatal(err)
	}
	if b.Size != 9 || b.MTime != "2026-12-06T10:00:00.123456789Z" || b.Inode == 0 {
		t.Fatalf("baseline %+v", b)
	}
	if _, err := StatBaseline(secret.NewName(path + ".gone")); err == nil {
		t.Fatal("a file that is gone has no baseline")
	}
}

func TestOnlyADoneFileCanBeMarkedVerified(t *testing.T) {
	s, run := runOn(t, freshName(t))
	f := declaredFile(t, s, run)
	ctx := context.Background()
	b := Baseline{Size: 42, MTime: "2026-12-06T10:00:00.000000000Z", Inode: 7}
	root := strings.Repeat("d", 64)
	if err := run.MarkVerified(ctx, f.ID(), root, b); err == nil || !strings.Contains(err.Error(), "neither done nor adopted") {
		t.Fatalf("a pending file marked verified: %v", err)
	}
	if err := run.End(2); err == nil {
		t.Fatal("a run with a failed write ended without an error")
	}
	_, next := runOn(t, s.name)
	if _, err := s.db.Exec(`UPDATE files SET status = 'done' WHERE id = ?`, string(f.ID())); err != nil {
		t.Fatal(err)
	}
	if err := next.MarkVerified(ctx, f.ID(), root, b); err != nil {
		t.Fatal(err)
	}
	if err := next.End(0); err != nil {
		t.Fatal(err)
	}
	var got Baseline
	var stored, at string
	if err := s.db.QueryRow(`SELECT blake3_root, last_verified_at, verified_size, verified_mtime, verified_inode FROM files WHERE id = ?`, string(f.ID())).Scan(&stored, &at, &got.Size, &got.MTime, &got.Inode); err != nil {
		t.Fatal(err)
	}
	if got != b || stored != root || at == "" {
		t.Fatalf("recorded root %s at %q baseline %+v", stored, at, got)
	}
}
