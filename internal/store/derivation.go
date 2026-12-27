package store

import (
	"context"
	"database/sql"
)

// Derivation is how a file of the study was made: from which of its files, by
// which program, and when it was written (RELIABILITY.md M12). ParamsHash stands
// for how the program was run.
type Derivation struct {
	Parents        []FileID
	Builder        string
	Version        string
	ParamsHash     string
	BuiltAt        string
	Classification string
}

func declareDerived(ctx context.Context, tx *sql.Tx, run int64, id FileID, rel string, d Derivation) error {
	res, err := tx.ExecContext(ctx, `INSERT INTO derived_files (id, path, format, blake3_root, classification, builder, builder_version, params_hash, built_at, run_id)
		VALUES (?1, ?2, (SELECT format FROM files WHERE id = ?1), (SELECT blake3_root FROM files WHERE id = ?1), ?3, ?4, ?5, ?6, ?7, ?8) ON CONFLICT(id) DO NOTHING`,
		string(id), rel, d.Classification, d.Builder, d.Version, d.ParamsHash, d.BuiltAt, run)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return err
	}
	for _, parent := range d.Parents {
		if _, err := tx.ExecContext(ctx, `INSERT INTO derived_parents (derived_id, parent_kind, parent_id)
			VALUES (?, CASE WHEN EXISTS (SELECT 1 FROM derived_files WHERE id = ?) THEN 'derived' ELSE 'file' END, ?)`, string(id), string(parent), string(parent)); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) derivations(ctx context.Context) (map[FileID]*Derivation, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT d.id, d.classification, d.builder, d.builder_version, d.params_hash, d.built_at, p.parent_id
		FROM derived_files d JOIN derived_parents p ON p.derived_id = d.id ORDER BY p.rowid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[FileID]*Derivation{}
	for rows.Next() {
		var id, parent FileID
		var d Derivation
		if err := rows.Scan(&id, &d.Classification, &d.Builder, &d.Version, &d.ParamsHash, &d.BuiltAt, &parent); err != nil {
			return nil, err
		}
		if out[id] == nil {
			out[id] = &d
		}
		out[id].Parents = append(out[id].Parents, parent)
	}
	return out, rows.Err()
}
