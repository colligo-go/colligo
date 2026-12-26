package store

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/colligo-go/colligo/secret"
)

func freshName(t *testing.T) secret.Name {
	t.Helper()
	return secret.NewName(filepath.Join(t.TempDir(), "study.db"))
}

func onFilesystem(fs Filesystem) Option {
	return withDetector(func(string) (Filesystem, error) { return fs, nil })
}

func TestPragmaThatDoesNotTakeEffectIsFatal(t *testing.T) {
	db := sql.OpenDB(newConnector(strings.Replace(dsnFor("/x", JournalWAL), "file:///x?", "file:pragma-test?mode=memory&", 1)))
	defer db.Close()
	err := db.Ping()
	var pragma *PragmaError
	if !errors.As(err, &pragma) {
		t.Fatalf("got %v, want pragma_ineffective: an in-memory database cannot be in WAL", err)
	}
	if pragma.Pragma != "journal_mode" || pragma.Want != "wal" || pragma.Got != "memory" || pragma.Code() != "pragma_ineffective" {
		t.Fatalf("got %+v", pragma)
	}
}

func TestPragmasAreReadBackOnEveryNewConnection(t *testing.T) {
	s, err := openLocal(t, freshName(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	var conns []*sql.Conn
	for range 3 {
		c, err := s.db.Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		conns = append(conns, c)
	}
	for i, c := range conns {
		for pragma, want := range map[string]string{"foreign_keys": "1", "journal_mode": "wal", "synchronous": "1", "busy_timeout": "5000"} {
			var got string
			if err := c.QueryRowContext(ctx, "PRAGMA "+pragma).Scan(&got); err != nil {
				t.Fatal(err)
			}
			if strings.ToLower(got) != want {
				t.Errorf("connection %d: PRAGMA %s = %s, want %s", i, pragma, got, want)
			}
		}
		c.Close()
	}
}

func TestDSNCarriesThePragmasOfTheContract(t *testing.T) {
	dsn := dsnFor("/data/a study.db", JournalDelete)
	for _, want := range []string{"_pragma=foreign_keys%281%29", "_pragma=journal_mode%28DELETE%29", "_pragma=synchronous%28NORMAL%29", "_pragma=busy_timeout%285000%29", "_txlock=immediate"} {
		if !strings.Contains(dsn, want) {
			t.Errorf("DSN %s lacks %s", dsn, want)
		}
	}
	if !strings.HasPrefix(dsn, "file:///data/a%20study.db?") {
		t.Errorf("DSN %s does not escape the path", dsn)
	}
}

func TestJournalModeFollowsTheFilesystem(t *testing.T) {
	cases := []struct {
		label   string
		fs      Filesystem
		opts    []Option
		mode    JournalMode
		warning string
	}{
		{"local", Filesystem{Type: "ext4", Local: true}, nil, JournalWAL, ""},
		{"nfs", Filesystem{Type: "nfs"}, nil, JournalDelete, "database on nfs: journal mode DELETE"},
		{"unknown", Filesystem{Type: "0x2bad1dea"}, nil, JournalDelete, "database on 0x2bad1dea: journal mode DELETE"},
		{"override on local", Filesystem{Type: "ext4", Local: true}, []Option{WithJournalMode(JournalDelete)}, JournalDelete, "journal mode delete, as asked"},
		{"override that agrees", Filesystem{Type: "nfs"}, []Option{WithJournalMode(JournalDelete)}, JournalDelete, "database on nfs"},
	}
	for _, c := range cases {
		t.Run(c.label, func(t *testing.T) {
			s, err := Open(context.Background(), freshName(t), append([]Option{onFilesystem(c.fs)}, c.opts...)...)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			if s.JournalMode() != c.mode {
				t.Fatalf("mode %s, want %s", s.JournalMode(), c.mode)
			}
			var got string
			if err := s.db.QueryRow("PRAGMA journal_mode").Scan(&got); err != nil || got != string(c.mode) {
				t.Fatalf("PRAGMA journal_mode = %q (%v), want %s", got, err, c.mode)
			}
			warnings := strings.Join(s.Warnings(), "\n")
			if c.warning == "" && warnings != "" || !strings.Contains(warnings, c.warning) {
				t.Fatalf("warnings %q, want %q", warnings, c.warning)
			}
		})
	}
}

func TestWALIsRefusedOnAFilesystemNotKnownToBeLocal(t *testing.T) {
	for _, kind := range []string{"nfs", "0x2bad1dea"} {
		_, err := Open(context.Background(), freshName(t), onFilesystem(Filesystem{Type: kind}), WithJournalMode(JournalWAL))
		var refused *JournalModeError
		if !errors.As(err, &refused) || !strings.Contains(err.Error(), "WAL refused on filesystem "+kind) {
			t.Fatalf("got %v", err)
		}
	}
}

func TestAStudyThatCannotBeWrittenSaysWhyItMustBe(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes to a read-only file")
	}
	name := freshName(t)
	s, err := openLocal(t, name)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	folder := filepath.Dir(name.String())
	for _, path := range []string{name.String(), folder} {
		if err := os.Chmod(path, 0o500); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { os.Chmod(folder, 0o700) })
	s, err = openLocal(t, name)
	if err == nil {
		defer s.Close()
		_, err = s.BeginRun(context.Background(), RunMeta{Step: "status", ArgvShape: "status"})
	}
	if err == nil || !strings.Contains(err.Error(), "its folder must be writable") {
		t.Fatalf("got %v", err)
	}
}

func TestAStudyThatCannotBeCreatedSaysWhy(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes in a read-only folder")
	}
	name := freshName(t)
	folder := filepath.Dir(name.String())
	if err := os.Chmod(folder, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(folder, 0o700) })
	_, err := openLocal(t, name)
	var refused *OpenError
	if !errors.As(err, &refused) || refused.Reason != "cannot create" || !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("got %v", err)
	}
}

func TestTheFilesystemIsTheOneBehindASymbolicLink(t *testing.T) {
	target := freshName(t)
	s, err := openLocal(t, target)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	scratch, err := filepath.EvalSymlinks(filepath.Dir(rawPath(target)))
	if err != nil {
		t.Fatal(err)
	}
	link := freshName(t)
	if err := os.Symlink(rawPath(target), rawPath(link)); err != nil {
		t.Fatal(err)
	}

	s, err = Open(context.Background(), link, withDetector(func(dir string) (Filesystem, error) {
		return Filesystem{Type: "lustre", Local: dir != scratch}, nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if s.JournalMode() != JournalDelete {
		t.Fatalf("journal mode %s: only the link is on a local filesystem", s.JournalMode())
	}
	if s.root != link.Dir() {
		t.Fatalf("the files of the study are looked for in %s, not beside the link", s.root)
	}
}

func TestAStudyIsPublicOrRestricted(t *testing.T) {
	_, err := openLocal(t, freshName(t), WithStudy("s", "secret"))
	var schema *SchemaError
	if !errors.As(err, &schema) || !strings.Contains(err.Error(), "neither public nor restricted") {
		t.Fatalf("got %v", err)
	}
}

func TestEachRunWritesItsRowOfToolRuns(t *testing.T) {
	at := time.Date(2026, 12, 6, 12, 30, 1, 234_000_000, time.FixedZone("BRT", -3*3600))
	s, err := openLocal(t, freshName(t), WithClock(func() time.Time { return at }))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	run, err := s.BeginRun(context.Background(), RunMeta{Step: "fetch", ArgvShape: "fetch --config <path> <arg>", ConfigHash: "abc"})
	if err != nil {
		t.Fatal(err)
	}
	var (
		contract                                    int
		tool, version, sha, goVersion, shape, start string
		step, hash, ended                           sql.NullString
		exit                                        sql.NullInt64
	)
	row := `SELECT contract_version, tool, tool_version, git_sha, go_version, step, config_hash, argv_shape, started_at, ended_at, exit_code FROM tool_runs WHERE id = ?`
	if err := s.db.QueryRow(row, run.ID()).Scan(&contract, &tool, &version, &sha, &goVersion, &step, &hash, &shape, &start, &ended, &exit); err != nil {
		t.Fatal(err)
	}
	if contract != ContractVersion || tool != "colligo" || version == "" || sha == "" || goVersion != runtime.Version() ||
		step.String != "fetch" || hash.String != "abc" || shape != "fetch --config <path> <arg>" || start != "2026-12-06T15:30:01.234Z" || ended.Valid || exit.Valid {
		t.Fatalf("row %d %s %s %s %s %v %v %s %s %v %v", contract, tool, version, sha, goVersion, step, hash, shape, start, ended, exit)
	}
	if err := run.End(3); err != nil {
		t.Fatal(err)
	}
	if err := s.db.QueryRow(row, run.ID()).Scan(&contract, &tool, &version, &sha, &goVersion, &step, &hash, &shape, &start, &ended, &exit); err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d\.\d{3}Z$`).MatchString(ended.String) || exit.Int64 != 3 {
		t.Fatalf("ended %v exit %v", ended, exit)
	}
	if err := run.End(0); err == nil {
		t.Fatal("a run was ended twice")
	}
}
