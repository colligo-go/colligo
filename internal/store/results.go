package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/colligo-go/colligo/model"
)

const currentEdges = `SELECT * FROM (
		SELECT *, first_value(run_id) OVER (PARTITION BY result_table, record_key, field ORDER BY id DESC) AS last_run FROM result_inputs
	) WHERE run_id = last_run`

// Dependents returns how many results were made from each content, by its BLAKE3
// root, as the last write of each value declared (CONTRACT.md §3). Scribo may
// never have recorded any.
func (s *Store) Dependents(ctx context.Context) (map[string]int, error) {
	exists, err := tableExists(ctx, s.db, "result_inputs")
	if err != nil || !exists {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT input_root, count(*) FROM (
		SELECT DISTINCT input_root, result_table, record_key FROM (`+currentEdges+`) WHERE input_kind = 'file'
	) GROUP BY input_root`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var root string
		var results int
		if err := rows.Scan(&root, &results); err != nil {
			return nil, err
		}
		out[root] = results
	}
	return out, rows.Err()
}

// Result is a record of a data table, by the record_key that Scribo gives it
// (CONTRACT.md §3).
type Result struct {
	Table  string
	Record string
}

// Edge is a current input of one Field of a result: a content, by its Root, or
// the result Used, which Changed says was written again after that. An empty
// Field is the whole record.
type Edge struct {
	Result
	Field   string
	Root    string
	Used    Result
	Changed bool
}

// Edges returns the current edges of every result (CONTRACT.md §3), none when
// Scribo never recorded any.
func (s *Store) Edges(ctx context.Context) ([]Edge, error) {
	exists, err := tableExists(ctx, s.db, "result_inputs")
	if err != nil || !exists {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, result_table, record_key, coalesce(field, ''), input_kind, input_root FROM (`+currentEdges+`) ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Edge
	usedAt := map[int]int64{}
	for rows.Next() {
		var e Edge
		var id int64
		var kind string
		if err := rows.Scan(&id, &e.Table, &e.Record, &e.Field, &kind, &e.Root); err != nil {
			return nil, err
		}
		if kind == "result" {
			used, last, err := usedResult(e.Root)
			if err != nil {
				return nil, fmt.Errorf("result_inputs row %d: %w", id, err)
			}
			e.Root, e.Used = "", used
			usedAt[len(out)] = last
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	written := map[string]map[string]int64{}
	for i, last := range usedAt {
		used := out[i].Used
		if written[used.Table] == nil {
			if written[used.Table], err = s.lastWrites(ctx, used.Table); err != nil {
				return nil, err
			}
		}
		out[i].Changed = written[used.Table][used.Record] > last
	}
	return out, nil
}

func usedResult(root string) (used Result, last int64, err error) {
	var parts []json.RawMessage
	if err := json.Unmarshal([]byte(root), &parts); err != nil || len(parts) != 3 {
		return Result{}, 0, errNotOfTheContract
	}
	used.Record = string(parts[1])
	if json.Unmarshal(parts[0], &used.Table) != nil || used.Table == "" || json.Unmarshal(parts[2], &last) != nil {
		return Result{}, 0, errNotOfTheContract
	}
	return used, last, nil
}

var errNotOfTheContract = errors.New("it is not written as CONTRACT.md §3 says")

func (s *Store) lastWrites(ctx context.Context, table string) (map[string]int64, error) {
	out := map[string]int64{}
	exists, err := tableExists(ctx, s.db, table+"_history")
	if err != nil || !exists {
		return out, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT record_key, max(id) FROM `+identifier(table+"_history")+` GROUP BY record_key`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var key string
		var last int64
		if err := rows.Scan(&key, &last); err != nil {
			return nil, err
		}
		out[key] = last
	}
	return out, rows.Err()
}

func identifier(word string) string { return `"` + strings.ReplaceAll(word, `"`, `""`) + `"` }

// TableError is a table of results that the study does not have, or one without
// a Column that it needs.
type TableError struct {
	Table  string
	Column string
}

func (e *TableError) Error() string {
	if e.Column == "" {
		return "the study has no table " + e.Table
	}
	return e.Table + " has no column " + e.Column
}

func (*TableError) Severity() model.Severity { return model.Blocking }

// Unfilled returns, for each sample with a record in a table of results, the
// fields that one of its records has no value in: NULL or an empty text. The
// column sample of the table names it, as Scribo writes it.
func (s *Store) Unfilled(ctx context.Context, table string, fields []string) (map[string][]string, error) {
	exists, err := tableExists(ctx, s.db, table)
	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, &TableError{Table: table}
	}
	for _, column := range append([]string{"sample"}, fields...) {
		var n int
		if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM pragma_table_info(?) WHERE name = ?`, table, column).Scan(&n); err != nil {
			return nil, err
		}
		if n == 0 {
			return nil, &TableError{Table: table, Column: column}
		}
	}
	var empty string
	for _, f := range fields {
		empty += `, max(ifnull(` + identifier(f) + `, '') = '')`
	}
	rows, err := s.db.QueryContext(ctx, `SELECT "sample"`+empty+` FROM `+identifier(table)+` WHERE "sample" IS NOT NULL GROUP BY "sample"`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]string{}
	for rows.Next() {
		var sample string
		without := make([]bool, len(fields))
		row := []any{&sample}
		for i := range without {
			row = append(row, &without[i])
		}
		if err := rows.Scan(row...); err != nil {
			return nil, err
		}
		out[sample] = nil
		for i, f := range fields {
			if without[i] {
				out[sample] = append(out[sample], f)
			}
		}
	}
	return out, rows.Err()
}

// SampleOf returns the sample of a record of a table of results, empty when the
// record is not there any more.
func (s *Store) SampleOf(ctx context.Context, r Result) (string, error) {
	var pairs [][]*string
	if err := json.Unmarshal([]byte(r.Record), &pairs); err != nil {
		return "", fmt.Errorf("a record of %s: %w", r.Table, errNotOfTheContract)
	}
	var is []string
	var values []any
	for _, pair := range pairs {
		if len(pair) != 2 || pair[0] == nil {
			return "", fmt.Errorf("a record of %s: %w", r.Table, errNotOfTheContract)
		}
		is = append(is, identifier(*pair[0])+` IS ?`)
		values = append(values, pair[1])
	}
	var sample sql.NullString
	err := s.db.QueryRowContext(ctx, `SELECT "sample" FROM `+identifier(r.Table)+` WHERE `+strings.Join(is, " AND "), values...).Scan(&sample)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	return sample.String, nil
}
