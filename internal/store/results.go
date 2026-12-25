package store

import "context"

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
