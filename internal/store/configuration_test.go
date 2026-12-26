package store

import (
	"context"
	"database/sql"
	"testing"

	"github.com/colligo-go/colligo/model"
)

func TestTheConfigurationComparedIsTheOneTheFilesOfTheStudyCameWith(t *testing.T) {
	ctx := context.Background()
	s, err := openLocal(t, freshName(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	kept := func() string {
		t.Helper()
		text, _, err := s.LastConfiguration(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return string(text)
	}
	ran := func(step, configuration string, code int, work func(*Run)) {
		t.Helper()
		meta := RunMeta{Step: step, ConfigHash: "hash of " + configuration}
		if configuration != "" {
			meta.Configuration = []byte(configuration)
		}
		run, err := s.BeginRun(ctx, meta)
		if err != nil {
			t.Fatal(err)
		}
		if work != nil {
			work(run)
		}
		if err := run.End(code); err != nil {
			t.Fatal(err)
		}
	}
	if got := kept(); got != "" {
		t.Fatalf("a study with no run has %q", got)
	}
	ran("fetch", "a", 2, nil)
	if got := kept(); got != "" {
		t.Fatalf("a run that failed and did nothing counts: %q", got)
	}
	ran("fetch", "b", 2, func(run *Run) {
		file := declaredFile(t, s, run)
		if err := run.write(ctx, fatal, func(ctx context.Context, tx *sql.Tx, id int64) error {
			return addEvent(ctx, tx, id, file.ID(), model.StatusPending, model.StatusDownloading, "", s.timestamp())
		}); err != nil {
			t.Fatal(err)
		}
	})
	if got := kept(); got != "b" {
		t.Fatalf("a run that failed after it recorded a file is %q", got)
	}
	ran("adopt", "c", 3, nil)
	ran("verify", "d", 0, nil)
	ran("status", "e", 0, nil)
	if got := kept(); got != "c" {
		t.Fatalf("%q is not of the last run that brings files", got)
	}
	ran("fetch", "c", 0, nil)
	if got := kept(); got != "c" {
		t.Fatalf("a configuration used again is %q", got)
	}
	ran("fetch", "", 0, nil)
	if got := kept(); got != "" {
		t.Fatalf("a run that kept only its hash has %q", got)
	}
}
