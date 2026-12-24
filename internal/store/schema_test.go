package store

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

func specBlock(t *testing.T, heading string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "docs", "SPEC.md"))
	if err != nil {
		t.Fatal(err)
	}
	re := regexp.MustCompile("(?s)\n" + regexp.QuoteMeta(heading) + "\n.*?```sql\n(.*?)```")
	m := re.FindStringSubmatch(string(raw))
	if m == nil {
		t.Fatalf("SPEC.md has no SQL block under %q", heading)
	}
	return m[1]
}

type indexShape struct {
	table   string
	unique  bool
	columns string
	where   string
}

func schemaShape(t *testing.T, db *sql.DB) (map[string]tableShape, map[string]indexShape) {
	t.Helper()
	ctx := context.Background()
	rows, err := db.Query(`SELECT type, name, tbl_name, coalesce(sql, '') FROM sqlite_schema WHERE name NOT LIKE 'sqlite_%' ORDER BY name`)
	if err != nil {
		t.Fatal(err)
	}
	type entry struct{ kind, name, table, sql string }
	var entries []entry
	for rows.Next() {
		var e entry
		if err := rows.Scan(&e.kind, &e.name, &e.table, &e.sql); err != nil {
			t.Fatal(err)
		}
		entries = append(entries, e)
	}
	rows.Close()
	tables := map[string]tableShape{}
	indexes := map[string]indexShape{}
	for _, e := range entries {
		switch e.kind {
		case "table":
			shape, err := describeTable(ctx, db, e.name)
			if err != nil {
				t.Fatal(err)
			}
			tables[e.name] = shape
		case "index":
			var cols []string
			r, err := db.Query(`SELECT name FROM pragma_index_info(?) ORDER BY seqno`, e.name)
			if err != nil {
				t.Fatal(err)
			}
			for r.Next() {
				var c string
				if err := r.Scan(&c); err != nil {
					t.Fatal(err)
				}
				cols = append(cols, c)
			}
			r.Close()
			_, where, _ := strings.Cut(e.sql, " WHERE ")
			indexes[e.name] = indexShape{table: e.table, unique: strings.HasPrefix(e.sql, "CREATE UNIQUE"), columns: strings.Join(cols, ","), where: strings.Join(strings.Fields(where), " ")}
		}
	}
	return tables, indexes
}

func TestSchemaIsTheOneOfTheSpec(t *testing.T) {
	s, err := openLocal(t, freshName(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	reference := sql.OpenDB(newConnector("file:spec-schema?mode=memory"))
	defer reference.Close()
	reference.SetMaxOpenConns(1)
	for _, heading := range []string{"## 3. SQLite schema", "### Indexes"} {
		if _, err := reference.Exec(specBlock(t, heading)); err != nil {
			t.Fatalf("the SQL of %q does not run: %v", heading, err)
		}
	}
	gotTables, gotIndexes := schemaShape(t, s.db)
	wantTables, wantIndexes := schemaShape(t, reference)
	for table, want := range wantTables {
		got, ok := gotTables[table]
		if !ok {
			t.Errorf("table %s of SPEC §3 is missing", table)
			continue
		}
		if d := firstDifference(got, want); d != "" {
			t.Errorf("table %s differs from SPEC §3: %s", table, d)
		}
		if got.strict != 1 {
			t.Errorf("table %s is not STRICT", table)
		}
	}
	for table := range gotTables {
		if _, ok := wantTables[table]; !ok {
			t.Errorf("table %s is not in SPEC §3", table)
		}
	}
	if !reflect.DeepEqual(gotIndexes, wantIndexes) {
		t.Errorf("indexes differ from SPEC §3:\n got %v\nwant %v", gotIndexes, wantIndexes)
	}
}

func TestMigrationsRunOnceAndAreRecorded(t *testing.T) {
	name := freshName(t)
	for range 2 {
		s, err := openLocal(t, name)
		if err != nil {
			t.Fatal(err)
		}
		s.Close()
	}
	s, err := openLocal(t, name)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var n, v int
	if err := s.db.QueryRow(`SELECT count(*), max(version) FROM schema_migrations`).Scan(&n, &v); err != nil {
		t.Fatal(err)
	}
	if n != LatestSchemaVersion() || v != LatestSchemaVersion() {
		t.Fatalf("schema_migrations holds %d rows up to %d, want %d", n, v, LatestSchemaVersion())
	}
}

func TestSchemaNewerThanTheToolIsRefused(t *testing.T) {
	name := freshName(t)
	s, err := openLocal(t, name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO schema_migrations (version, applied_at) VALUES (99, 'x')`); err != nil {
		t.Fatal(err)
	}
	s.Close()
	_, err = openLocal(t, name)
	var schema *SchemaError
	if !errors.As(err, &schema) || !strings.Contains(err.Error(), "version 99") {
		t.Fatalf("got %v", err)
	}
}

func TestAFailedMigrationLeavesNothingBehind(t *testing.T) {
	name := freshName(t)
	raw := sql.OpenDB(newConnector("file:" + rawPath(name)))
	if _, err := raw.Exec(`CREATE TABLE files (x TEXT)`); err != nil {
		t.Fatal(err)
	}
	raw.Close()
	if _, err := openLocal(t, name); err == nil {
		t.Fatal("a migration over a conflicting table succeeded")
	}
	if n := tableCount(t, name); n != 2 {
		t.Fatalf("%d tables after a failed migration, want files and tool_runs only", n)
	}
}

func TestStudyClassificationNeverChanges(t *testing.T) {
	name := freshName(t)
	s, err := openLocal(t, name, WithStudy("study", "public"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE study_meta SET value = CAST('restricted' AS BLOB) WHERE key = 'classification'`); err != nil {
		t.Fatal(err)
	}
	s.Close()
	_, err = openLocal(t, name, WithStudy("study", "public"))
	var schema *SchemaError
	if !errors.As(err, &schema) || !strings.Contains(err.Error(), "never changes") {
		t.Fatalf("got %v", err)
	}
}
