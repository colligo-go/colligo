package store

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/colligo-go/colligo/secret"
)

func BenchmarkCommit(b *testing.B) {
	for _, mode := range []JournalMode{JournalWAL, JournalDelete} {
		for _, u := range []urgency{lazy, durable} {
			label := string(mode) + "/lazy"
			if u == durable {
				label = string(mode) + "/durable"
			}
			b.Run(label, func(b *testing.B) {
				dir := b.TempDir()
				if base := os.Getenv("COLLIGO_BENCH_DIR"); base != "" {
					var err error
					if dir, err = os.MkdirTemp(base, "commit"); err != nil {
						b.Fatal(err)
					}
					b.Cleanup(func() { os.RemoveAll(dir) })
				}
				s, err := Open(context.Background(), secret.NewName(filepath.Join(dir, "bench.db")),
					withDetector(func(string) (Filesystem, error) { return Filesystem{Type: "local", Known: true}, nil }), WithJournalMode(mode))
				if err != nil {
					b.Fatal(err)
				}
				defer s.Close()
				if _, err := s.db.Exec(noteTable); err != nil {
					b.Fatal(err)
				}
				run, err := s.BeginRun(context.Background(), RunMeta{Step: "bench", ArgvShape: "bench"})
				if err != nil {
					b.Fatal(err)
				}
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					if err := run.write(context.Background(), u, note(i)); err != nil {
						b.Fatal(err)
					}
				}
				b.StopTimer()
				if err := run.End(0); err != nil {
					b.Fatal(err)
				}
			})
		}
	}
}
