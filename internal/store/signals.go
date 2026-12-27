package store

import "context"

// The signals that Scribo leaves on an input of the pipeline (CONTRACT.md §4).
const (
	SignalSuspect           = "suspect"
	SignalIdentityConfirmed = "identity_confirmed"
	SignalIdentityMismatch  = "identity_mismatch"
)

// Signal is what Scribo observed of a content after the pipeline. Source is what
// observed it, and Detail the JSON with the numbers that justify it, Hidden in a
// restricted study.
type Signal struct {
	Kind   string
	Source string
	Detail string
	At     string
}

// Signals returns the signals on each content, by its BLAKE3 root, that count
// (CONTRACT.md §4): of each source, its last suspicion and its last word on the
// identity. Scribo may never have left any.
func (s *Store) Signals(ctx context.Context) (map[string][]Signal, error) {
	exists, err := tableExists(ctx, s.db, "input_signals")
	if err != nil || !exists {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT input_root, signal, source, detail, created_at FROM input_signals
		WHERE id IN (SELECT max(id) FROM input_signals GROUP BY input_root, source, signal = 'suspect') ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]Signal{}
	for rows.Next() {
		var root string
		var signal Signal
		if err := rows.Scan(&root, &signal.Kind, &signal.Source, &signal.Detail, &signal.At); err != nil {
			return nil, err
		}
		if s.restricted {
			signal.Detail = Hidden
		}
		out[root] = append(out[root], signal)
	}
	return out, rows.Err()
}
