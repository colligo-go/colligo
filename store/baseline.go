package store

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/secret"
)

const mtimeLayout = "2006-01-02T15:04:05.000000000Z"

// Baseline is the stat of a file taken with the read that verified it. The
// gate of verify compares it with the stat of now to decide what to read (SPEC
// §7); it never stands for a read.
type Baseline struct {
	Size  int64
	MTime string
	Inode int64
}

func BaselineOf(stat fsaccess.Stamp) Baseline {
	return Baseline{Size: stat.Size, MTime: stat.ModTime.Format(mtimeLayout), Inode: stat.Inode}
}

func StatBaseline(name secret.Name) (Baseline, error) {
	info, err := fsaccess.Stat(name.Raw)
	if err != nil {
		return Baseline{}, err
	}
	return BaselineOf(fsaccess.StampOf(info)), nil
}

// MarkVerified records a read of a done or adopted file that passed every
// check, and closes the change it answers, what an earlier verify found in it
// and what is open on the file it replaced. Another state is refused.
func (r *Run) MarkVerified(ctx context.Context, id FileID, root string, b Baseline) error {
	return r.write(ctx, lazy, func(ctx context.Context, tx *sql.Tx, _ int64) error {
		at := r.s.timestamp()
		res, err := tx.ExecContext(ctx, `UPDATE files SET blake3_root = ?, last_verified_at = ?, verified_size = ?, verified_mtime = ?, verified_inode = ?, updated_at = ?
			WHERE id = ? AND status IN ('done', 'adopted')`, root, at, b.Size, b.MTime, b.Inode, at, string(id))
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			return fmt.Errorf("file %s is neither done nor adopted, so no read can mark it verified (%d rows, %v)", id, n, err)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE discrepancies SET resolved = 1 WHERE file_id = ? AND resolved = 0 AND (field = 'groups_diverged' OR run_id IN (SELECT id FROM tool_runs WHERE step = 'verify'))`, string(id)); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE discrepancies SET resolved = 1 WHERE resolved = 0 AND file_id = (SELECT supersedes FROM files WHERE id = ?)`, string(id))
		return err
	})
}
