package store

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/secret"
)

const mtimeLayout = "2006-01-02T15:04:05.000000000Z"

// Baseline is the stat of a file taken with the read that verified it:
// its size, its modification time to the nanosecond and its inode (0 where
// the system has none). The gate of verify compares it with the stat of
// now to decide what to read (SPEC §7); it never stands for a read.
type Baseline struct {
	Size  int64
	MTime string
	Inode int64
}

// BaselineOf is the baseline of a stat.
func BaselineOf(stat fsaccess.Stamp) Baseline {
	return Baseline{Size: stat.Size, MTime: stat.ModTime.Format(mtimeLayout), Inode: stat.Inode}
}

// StatBaseline is the baseline of the file name points to now.
func StatBaseline(name secret.Name) (Baseline, error) {
	info, err := fsaccess.Stat(name.Raw)
	if err != nil {
		return Baseline{}, err
	}
	return BaselineOf(fsaccess.StampOf(info)), nil
}

// MarkVerified records what a read of a done file that passed every check
// found: its BLAKE3 root, the time of the read in last_verified_at and the
// baseline of the stat taken with it, and closes what an earlier verify
// found failing in the file. When the file supersedes another, the swap
// that row reported (its swapped_* discrepancies) is closed too: the file
// the source declares now is done. A file that is not done is refused: only
// a read that passed takes a file to verified.
func (r *Run) MarkVerified(ctx context.Context, id FileID, root string, b Baseline) error {
	return r.write(ctx, lazy, func(ctx context.Context, tx *sql.Tx, _ int64) error {
		at := r.s.timestamp()
		res, err := tx.ExecContext(ctx, `UPDATE files SET blake3_root = ?, last_verified_at = ?, verified_size = ?, verified_mtime = ?, verified_inode = ?, updated_at = ?
			WHERE id = ? AND status = 'done'`, root, at, b.Size, b.MTime, b.Inode, at, string(id))
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			return fmt.Errorf("file %s is not done, so no read can mark it verified (%d rows, %v)", id, n, err)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE discrepancies SET resolved = 1 WHERE file_id = ? AND resolved = 0 AND run_id IN (SELECT id FROM tool_runs WHERE step = 'verify')`, string(id)); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE discrepancies SET resolved = 1 WHERE resolved = 0 AND substr(field, 1, 8) = 'swapped_'
			AND file_id = (SELECT supersedes FROM files WHERE id = ?)`, string(id))
		return err
	})
}
