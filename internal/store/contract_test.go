package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/secret"
)

func scriboDump(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "contract", "scribo_tool_runs.sql"))
	if err != nil {
		t.Fatalf("the contract fixture made by Scribo is missing: %v", err)
	}
	return string(raw)
}

func databaseFrom(t *testing.T, script string) secret.Name {
	t.Helper()
	path := filepath.Join(t.TempDir(), "study.db")
	raw := sql.OpenDB(newConnector("file:" + path))
	defer raw.Close()
	if _, err := raw.Exec(script); err != nil {
		t.Fatalf("loading the fixture: %v", err)
	}
	return secret.NewName(path)
}

func openLocal(t *testing.T, name secret.Name, opts ...Option) (*Store, error) {
	t.Helper()
	opts = append([]Option{withDetector(func(string) (Filesystem, error) { return Filesystem{Type: "ext4", Local: true}, nil })}, opts...)
	return Open(context.Background(), name, opts...)
}

func TestToolRunsCreatedByScriboIsAccepted(t *testing.T) {
	name := databaseFrom(t, scriboDump(t))
	s, err := openLocal(t, name)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	run, err := s.BeginRun(context.Background(), RunMeta{Step: "fetch", ArgvShape: "fetch <arg>"})
	if err != nil {
		t.Fatal(err)
	}
	if err := run.End(0); err != nil {
		t.Fatal(err)
	}
	rows, err := s.db.Query(`SELECT tool, host FROM tool_runs ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var tools []string
	for rows.Next() {
		var tool string
		var host sql.NullString
		if err := rows.Scan(&tool, &host); err != nil {
			t.Fatal(err)
		}
		tools = append(tools, tool)
	}
	if strings.Join(tools, ",") != "scribo,colligo" {
		t.Fatalf("tool_runs holds %v, want Scribo's row then Colligo's", tools)
	}
}

func TestToolRunsThatDiffersFromTheContractIsRefused(t *testing.T) {
	dump := scriboDump(t)
	cases := []struct {
		name, from, to, rowFrom, rowTo string
	}{
		{"a column missing", "    step             TEXT,\n", "", "'contract-fixture',NULL,NULL,", "'contract-fixture',NULL,"},
		{"an extra column", "    exit_code        INTEGER\n", "    exit_code        INTEGER,\n    extra            TEXT\n", ",0);", ",0,NULL);"},
		{"a type changed", "exit_code        INTEGER", "exit_code        TEXT", ",0);", ",'0');"},
		{"NOT NULL dropped", "argv_shape       TEXT NOT NULL", "argv_shape       TEXT", "", ""},
		{"a foreign key added", "host             TEXT,", "host             TEXT REFERENCES tool_runs(id),", "", ""},
		{"not STRICT", ") STRICT;", ");", "", ""},
		{"a default added", "step             TEXT,", "step             TEXT DEFAULT 'x',", "", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if !strings.Contains(dump, c.from) {
				t.Fatalf("the Scribo dump no longer holds %q", c.from)
			}
			changed := strings.Replace(dump, c.from, c.to, 1)
			if c.rowFrom != "" {
				if !strings.Contains(changed, c.rowFrom) {
					t.Fatalf("the row of the Scribo dump no longer holds %q", c.rowFrom)
				}
				changed = strings.Replace(changed, c.rowFrom, c.rowTo, 1)
			}
			name := databaseFrom(t, changed)
			before := countRuns(t, name)
			s, err := openLocal(t, name)
			if err == nil {
				s.Close()
				t.Fatal("a divergent tool_runs was accepted")
			}
			var contract *ContractError
			if !errors.As(err, &contract) || contract.Code() != "contract_mismatch" {
				t.Fatalf("got %v, want contract_mismatch", err)
			}
			if after := countRuns(t, name); after != before {
				t.Fatalf("tool_runs went from %d to %d rows: a refused database was written", before, after)
			}
			if tables := tableCount(t, name); tables != 1 {
				t.Fatalf("the refused database holds %d tables: a migration ran", tables)
			}
		})
	}
}

func TestScriboTablesThatDifferFromTheContractAreRefused(t *testing.T) {
	swapped := strings.Replace(ResultInputsDDL, "    result_table TEXT NOT NULL,\n    record_key   TEXT NOT NULL,\n", "    record_key   TEXT NOT NULL,\n    result_table TEXT NOT NULL,\n", 1)
	otherKey := strings.Replace(strings.Replace(ResultInputsDDL, "INTEGER PRIMARY KEY AUTOINCREMENT", "INTEGER", 1), "record_key   TEXT NOT NULL,", "record_key   TEXT NOT NULL PRIMARY KEY,", 1)
	cases := map[string]struct{ ddl, reason string }{
		"result_inputs without its foreign key":    {strings.Replace(ResultInputsDDL, "REFERENCES tool_runs(id)", "", 1), "foreign keys"},
		"input_signals not STRICT":                 {strings.Replace(InputSignalsDDL, ") STRICT;", ");", 1), "STRICT"},
		"result_inputs with two columns swapped":   {swapped, "column result_table is at position"},
		"result_inputs with another primary key":   {otherKey, "column id has primary key position 0, expected 1"},
		"result_inputs with a cascading reference": {strings.Replace(ResultInputsDDL, "REFERENCES tool_runs(id)", "REFERENCES tool_runs(id) ON DELETE CASCADE", 1), "foreign key on run_id differs"},
	}
	for label, c := range cases {
		t.Run(label, func(t *testing.T) {
			if c.ddl == ResultInputsDDL {
				t.Fatal("the change no longer applies to the contract's DDL")
			}
			name := databaseFrom(t, ToolRunsDDL+c.ddl)
			s, err := openLocal(t, name)
			if err == nil {
				s.Close()
				t.Fatal("accepted")
			}
			var contract *ContractError
			if !errors.As(err, &contract) || !strings.Contains(err.Error(), c.reason) {
				t.Fatalf("got %v, want contract_mismatch with %q", err, c.reason)
			}
		})
	}
	name := databaseFrom(t, ToolRunsDDL+ResultInputsDDL+InputSignalsDDL)
	s, err := openLocal(t, name)
	if err != nil {
		t.Fatalf("the contract's own Scribo tables were refused: %v", err)
	}
	s.Close()
}

func countRuns(t *testing.T, name secret.Name) int {
	t.Helper()
	db := sql.OpenDB(newConnector("file:" + rawPath(name)))
	defer db.Close()
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM tool_runs`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func tableCount(t *testing.T, name secret.Name) int {
	t.Helper()
	db := sql.OpenDB(newConnector("file:" + rawPath(name)))
	defer db.Close()
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM sqlite_schema WHERE type = 'table' AND name NOT LIKE 'sqlite_%'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func contractDocument(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "docs", "CONTRACT.md"))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func contractBlock(t *testing.T, table string) string {
	t.Helper()
	re := regexp.MustCompile("(?s)### `" + table + "`[^\n]*\n.*?```sql\n(.*?)```")
	m := re.FindStringSubmatch(contractDocument(t))
	if m == nil {
		t.Fatalf("CONTRACT.md has no SQL block for %s", table)
	}
	return m[1]
}

func TestContractVersionIsTheOneOfTheDocument(t *testing.T) {
	if want := fmt.Sprintf("Contract version: **%d**.", ContractVersion); !strings.Contains(contractDocument(t), want) {
		t.Fatalf("CONTRACT.md does not say %q", want)
	}
}

func TestTheContractListsEveryTableColligoCreates(t *testing.T) {
	m := regexp.MustCompile("(?s)### Names\n.*?```\n(.*?)```").FindStringSubmatch(contractDocument(t))
	if m == nil {
		t.Fatal("CONTRACT.md §3 has no list of names")
	}
	s, err := openLocal(t, freshName(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	rows, err := s.db.Query(`SELECT name FROM sqlite_schema WHERE type = 'table' AND name NOT LIKE 'sqlite_%' AND name != 'tool_runs' ORDER BY name`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var created []string
	for rows.Next() {
		var table string
		if err := rows.Scan(&table); err != nil {
			t.Fatal(err)
		}
		created = append(created, table)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if listed := strings.Fields(m[1]); !slices.Equal(listed, created) {
		t.Fatalf("the contract lists  %v\nColligo creates     %v\nScribo refuses to write only to the tables of the list", listed, created)
	}
}

func TestContractDDLIsTheOneOfTheDocument(t *testing.T) {
	if got := strings.TrimSpace(contractBlock(t, "tool_runs")); got != ToolRunsDDL {
		t.Fatalf("the tool_runs block of CONTRACT.md differs from ToolRunsDDL:\n%s\n---\n%s", got, ToolRunsDDL)
	}
	for table, ddl := range map[string]string{"result_inputs": ResultInputsDDL, "input_signals": InputSignalsDDL} {
		if !strings.HasPrefix(contractBlock(t, table), ddl+"\n") {
			t.Errorf("the %s block of CONTRACT.md does not open with the DDL of the code", table)
		}
	}
}
