package store

import (
	"context"
	"database/sql"
	"fmt"
)

// ContractVersion is the version of CONTRACT.md this store writes in
// tool_runs.contract_version.
const ContractVersion = 2

// ToolRunsDDL is the tool_runs block of CONTRACT.md §3, byte for byte; a
// test reads the document and compares.
const ToolRunsDDL = `CREATE TABLE IF NOT EXISTS tool_runs (
    id               INTEGER PRIMARY KEY AUTOINCREMENT,
    contract_version INTEGER NOT NULL,
    tool             TEXT NOT NULL CHECK (tool IN ('colligo','scribo')),
    tool_version     TEXT NOT NULL,
    git_sha          TEXT NOT NULL,
    go_version       TEXT NOT NULL,
    host             TEXT,
    step             TEXT,
    config_hash      TEXT,
    argv_shape       TEXT NOT NULL,
    started_at       TEXT NOT NULL,
    ended_at         TEXT,
    exit_code        INTEGER
) STRICT;`

// ResultInputsDDL and InputSignalsDDL are the tables of CONTRACT.md §3 that
// Scribo owns. Colligo never creates or writes them; when they exist, their
// shape is checked like that of tool_runs.
const ResultInputsDDL = `CREATE TABLE IF NOT EXISTS result_inputs (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    run_id       INTEGER NOT NULL REFERENCES tool_runs(id),
    result_table TEXT NOT NULL,
    record_key   TEXT NOT NULL,
    field        TEXT,
    input_root   TEXT NOT NULL,
    input_kind   TEXT NOT NULL CHECK (input_kind IN ('file','result')),
    recorded_at  TEXT NOT NULL
) STRICT;`

const InputSignalsDDL = `CREATE TABLE IF NOT EXISTS input_signals (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    run_id      INTEGER NOT NULL REFERENCES tool_runs(id),
    input_root  TEXT NOT NULL,
    signal      TEXT NOT NULL CHECK (signal IN ('suspect','identity_confirmed','identity_mismatch')),
    source      TEXT NOT NULL,
    detail      TEXT NOT NULL,
    created_at  TEXT NOT NULL
) STRICT;`

type contractTable struct {
	table string
	ddl   string
}

var contractTables = []contractTable{
	{"tool_runs", ToolRunsDDL},
	{"result_inputs", ResultInputsDDL},
	{"input_signals", InputSignalsDDL},
}

type columnShape struct {
	cid     int
	column  string
	typ     string
	notNull int
	dflt    sql.NullString
	pk      int
}

type foreignKeyShape struct {
	table    string
	from     string
	to       sql.NullString
	onUpdate string
	onDelete string
	match    string
}

type tableShape struct {
	columns     []columnShape
	foreignKeys []foreignKeyShape
	strict      int
}

type querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func checkContract(ctx context.Context, db querier) error {
	for _, c := range contractTables {
		if err := checkTable(ctx, db, c); err != nil {
			return err
		}
	}
	return nil
}

func checkTable(ctx context.Context, db querier, c contractTable) error {
	exists, err := tableExists(ctx, db, c.table)
	if err != nil || !exists {
		return err
	}
	expected, err := referenceShape(ctx, c)
	if err != nil {
		return err
	}
	actual, err := describeTable(ctx, db, c.table)
	if err != nil {
		return err
	}
	if difference := firstDifference(actual, expected); difference != "" {
		return &ContractError{Table: c.table, Difference: difference}
	}
	return nil
}

func tableExists(ctx context.Context, db querier, table string) (bool, error) {
	var n int
	err := db.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_schema WHERE type = 'table' AND name = ?`, table).Scan(&n)
	return n > 0, err
}

func referenceShape(ctx context.Context, c contractTable) (tableShape, error) {
	reference := sql.OpenDB(newConnector("file:contract-reference?mode=memory"))
	defer reference.Close()
	reference.SetMaxOpenConns(1)
	if c.table != "tool_runs" {
		if _, err := reference.ExecContext(ctx, ToolRunsDDL); err != nil {
			return tableShape{}, err
		}
	}
	if _, err := reference.ExecContext(ctx, c.ddl); err != nil {
		return tableShape{}, err
	}
	return describeTable(ctx, reference, c.table)
}

func describeTable(ctx context.Context, db querier, table string) (tableShape, error) {
	var shape tableShape
	columns, err := db.QueryContext(ctx, `SELECT cid, name, type, "notnull", dflt_value, pk FROM pragma_table_info(?) ORDER BY cid`, table)
	if err != nil {
		return shape, err
	}
	defer columns.Close()
	for columns.Next() {
		var c columnShape
		if err := columns.Scan(&c.cid, &c.column, &c.typ, &c.notNull, &c.dflt, &c.pk); err != nil {
			return shape, err
		}
		shape.columns = append(shape.columns, c)
	}
	if err := columns.Err(); err != nil {
		return shape, err
	}
	keys, err := db.QueryContext(ctx, `SELECT "table", "from", "to", on_update, on_delete, "match" FROM pragma_foreign_key_list(?) ORDER BY id, seq`, table)
	if err != nil {
		return shape, err
	}
	defer keys.Close()
	for keys.Next() {
		var k foreignKeyShape
		if err := keys.Scan(&k.table, &k.from, &k.to, &k.onUpdate, &k.onDelete, &k.match); err != nil {
			return shape, err
		}
		shape.foreignKeys = append(shape.foreignKeys, k)
	}
	if err := keys.Err(); err != nil {
		return shape, err
	}
	err = db.QueryRowContext(ctx, `SELECT "strict" FROM pragma_table_list(?) WHERE name = ?`, table, table).Scan(&shape.strict)
	return shape, err
}

func firstDifference(actual, expected tableShape) string {
	actualBy := map[string]columnShape{}
	for _, c := range actual.columns {
		actualBy[c.column] = c
	}
	expectedBy := map[string]columnShape{}
	for _, c := range expected.columns {
		expectedBy[c.column] = c
	}
	for _, want := range expected.columns {
		if _, ok := actualBy[want.column]; !ok {
			return fmt.Sprintf("column %s is missing", want.column)
		}
	}
	for _, got := range actual.columns {
		if _, ok := expectedBy[got.column]; !ok {
			return fmt.Sprintf("unexpected column %s", got.column)
		}
	}
	for _, want := range expected.columns {
		got := actualBy[want.column]
		switch {
		case got.cid != want.cid:
			return fmt.Sprintf("column %s is at position %d, expected %d", want.column, got.cid, want.cid)
		case got.typ != want.typ:
			return fmt.Sprintf("column %s is %s, expected %s", want.column, got.typ, want.typ)
		case got.notNull != want.notNull:
			return fmt.Sprintf("column %s has NOT NULL %d, expected %d", want.column, got.notNull, want.notNull)
		case got.dflt != want.dflt:
			return fmt.Sprintf("column %s has a different default value", want.column)
		case got.pk != want.pk:
			return fmt.Sprintf("column %s has primary key position %d, expected %d", want.column, got.pk, want.pk)
		}
	}
	if len(actual.foreignKeys) != len(expected.foreignKeys) {
		return fmt.Sprintf("it has %d foreign keys, expected %d", len(actual.foreignKeys), len(expected.foreignKeys))
	}
	for i, want := range expected.foreignKeys {
		if actual.foreignKeys[i] != want {
			return fmt.Sprintf("foreign key on %s differs", want.from)
		}
	}
	if actual.strict != expected.strict {
		return "table is not STRICT"
	}
	return ""
}
