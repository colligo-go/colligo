package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/colligo-go/colligo/downloader"
	"github.com/colligo-go/colligo/facts"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
)

// Journal is the downloader.Journal of fetch: the progress of one file in
// the study database. The events are rows of file_events, only appended;
// the chaining value of each group is a row of file_groups; the status, the
// attempts and the validator are columns of files. A new journal over a
// file that was done or invalid and lost its bytes appends an event from
// nothing to pending and starts again; Load reads only the events after the
// last such event. A commit the journal refuses is refused before it
// reaches the writer, so it never stops the run; the same checks run again
// inside the transaction, where a failure means another writer changed the
// file and stops the run.
type Journal struct {
	r      *Run
	id     FileID
	name   secret.Name
	last   downloader.State
	loaded bool
}

var _ downloader.Journal = (*Journal)(nil)

// Journal returns the journal of the file id; name is its final path, for
// the messages of its errors.
func (r *Run) Journal(id FileID, name secret.Name) *Journal {
	return &Journal{r: r, id: id, name: name}
}

func (j *Journal) fail(reason string, err error) error {
	return &downloader.JournalError{Name: j.name, Reason: reason, Err: err}
}

func (j *Journal) Load(ctx context.Context) (downloader.State, error) {
	if err := ctx.Err(); err != nil {
		return downloader.State{}, err
	}
	st, err := loadState(ctx, j.r.s.db, j.id)
	if err != nil {
		return downloader.State{}, j.fail("cannot be read from the study database", err)
	}
	if err := st.Validate(); err != nil {
		return downloader.State{}, j.fail("is inconsistent in the study database", err)
	}
	j.last, j.loaded = st, true
	return st, nil
}

func (j *Journal) Commit(ctx context.Context, st downloader.State, d downloader.Durability) error {
	if err := st.Validate(); err != nil {
		return j.fail("refuses an inconsistent state", err)
	}
	if !j.loaded {
		if _, err := j.Load(ctx); err != nil {
			return err
		}
	}
	if err := successor(j.last, st); err != nil {
		return j.fail("refuses the commit", err)
	}
	u := lazy
	if d == downloader.Durable {
		u = durable
	}
	err := j.r.write(ctx, u, func(ctx context.Context, tx *sql.Tx, run int64) error {
		return j.apply(ctx, tx, run, st)
	})
	if err != nil {
		return j.fail("cannot be committed to the study database", err)
	}
	j.last = st
	return nil
}

func successor(cur, st downloader.State) error {
	if err := st.Succeeds(cur); err != nil {
		return err
	}
	if st.Restart(cur) {
		cur = downloader.NewState()
	}
	switch {
	case st.LastError != cur.LastError && len(st.Events) == len(cur.Events):
		return errors.New("a failure is recorded with the event that reports it")
	case st.Size < 0 && cur.Size >= 0:
		return fmt.Errorf("the size of %d bytes would be forgotten", cur.Size)
	case cur.Size >= 0 && cur.Size != st.Size:
		return fmt.Errorf("the size would change from %d to %d bytes", cur.Size, st.Size)
	}
	return nil
}

func (j *Journal) apply(ctx context.Context, tx *sql.Tx, run int64, st downloader.State) error {
	cur, err := loadState(ctx, tx, j.id)
	if err != nil {
		return err
	}
	if err := successor(cur, st); err != nil {
		return fmt.Errorf("the journal of %s changed under it: %w", j.id, err)
	}
	restart := st.Restart(cur)
	at := j.r.s.timestamp()
	appended := st.Events[min(len(cur.Events), len(st.Events)):]
	if restart {
		appended = st.Events
		if _, err := tx.ExecContext(ctx, `INSERT INTO file_events (run_id, file_id, from_status, to_status, reason, occurred_at) VALUES (?, ?, NULL, 'pending', ?, ?)`,
			run, string(j.id), "a new journal: the file was "+string(cur.Status())+" and its bytes are gone", at); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM file_groups WHERE file_id = ?`, string(j.id)); err != nil {
			return err
		}
		cur = downloader.NewState()
	}
	failure := st.LastError != cur.LastError
	for i, e := range appended {
		var reason sql.NullString
		if failure && i == len(appended)-1 {
			reason = nullable(st.LastError)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO file_events (run_id, file_id, from_status, to_status, reason, occurred_at) VALUES (?, ?, ?, ?, ?, ?)`,
			run, string(j.id), string(e.From), string(e.To), reason, e.At); err != nil {
			return err
		}
	}
	if err := j.saveGroups(ctx, tx, cur, st); err != nil {
		return err
	}
	etag, modified := splitValidator(st.Validator)
	root := "blake3_root"
	if restart {
		root = "NULL"
	}
	_, err = tx.ExecContext(ctx, `UPDATE files SET status = ?, attempts = ?, etag = ?, last_modified = ?, blake3_root = `+root+`, updated_at = ? WHERE id = ?`,
		string(st.Status()), st.Attempts, etag, modified, at, string(j.id))
	return err
}

func (j *Journal) saveGroups(ctx context.Context, tx *sql.Tx, cur, st downloader.State) error {
	switch {
	case st.Size < 0:
		return nil
	case cur.Size < 0:
		for g := range st.Groups {
			start := int64(g) * facts.GroupSize
			size := min(facts.GroupSize, st.Size-start)
			if _, err := tx.ExecContext(ctx, `INSERT INTO file_groups (file_id, idx, byte_offset, size, cv, state) VALUES (?, ?, ?, ?, ?, ?)`,
				string(j.id), g, start, size, nullable(st.Groups[g]), groupState(st.Groups[g])); err != nil {
				return err
			}
		}
		return nil
	}
	for g := range st.Groups {
		if st.Groups[g] == cur.Groups[g] {
			continue
		}
		if _, err := tx.ExecContext(ctx, `UPDATE file_groups SET cv = ?, state = ? WHERE file_id = ? AND idx = ?`,
			nullable(st.Groups[g]), groupState(st.Groups[g]), string(j.id), g); err != nil {
			return err
		}
	}
	return nil
}

func groupState(cv string) string {
	if cv == "" {
		return "pending"
	}
	return "verified"
}

func splitValidator(v string) (etag, modified sql.NullString) {
	switch {
	case v == "":
	case strings.HasPrefix(v, `"`) || strings.HasPrefix(v, `W/"`):
		etag = sql.NullString{String: v, Valid: true}
	default:
		modified = sql.NullString{String: v, Valid: true}
	}
	return etag, modified
}

func loadState(ctx context.Context, q querier, id FileID) (downloader.State, error) {
	st := downloader.NewState()
	var etag, modified sql.NullString
	err := q.QueryRowContext(ctx, `SELECT attempts, etag, last_modified FROM files WHERE id = ?`, string(id)).Scan(&st.Attempts, &etag, &modified)
	if errors.Is(err, sql.ErrNoRows) {
		return st, fmt.Errorf("file %s is not in the study", id)
	}
	if err != nil {
		return st, err
	}
	st.Validator = etag.String + modified.String
	rows, err := q.QueryContext(ctx, `SELECT from_status, to_status, reason, occurred_at FROM file_events
		WHERE file_id = ? AND id > (SELECT coalesce(max(id), 0) FROM file_events WHERE file_id = ? AND from_status IS NULL)
		ORDER BY id`, string(id), string(id))
	if err != nil {
		return st, err
	}
	defer rows.Close()
	for rows.Next() {
		var from sql.NullString
		var e downloader.Event
		var reason sql.NullString
		if err := rows.Scan(&from, &e.To, &reason, &e.At); err != nil {
			return st, err
		}
		e.From = model.Status(from.String)
		st.Events = append(st.Events, e)
		if reason.Valid {
			st.LastError = reason.String
		}
	}
	if err := rows.Err(); err != nil {
		return st, err
	}
	groups, err := q.QueryContext(ctx, `SELECT idx, byte_offset, size, cv FROM file_groups WHERE file_id = ? ORDER BY idx`, string(id))
	if err != nil {
		return st, err
	}
	defer groups.Close()
	var end int64 = -1
	for groups.Next() {
		var idx int
		var offset, size int64
		var cv sql.NullString
		if err := groups.Scan(&idx, &offset, &size, &cv); err != nil {
			return st, err
		}
		if idx != len(st.Groups) || offset != int64(idx)*facts.GroupSize {
			return st, fmt.Errorf("group %d does not follow the groups before it", idx)
		}
		st.Groups = append(st.Groups, cv.String)
		end = offset + size
	}
	if err := groups.Err(); err != nil {
		return st, err
	}
	st.Size = end
	if st.Size < 0 {
		st.Groups = nil
	}
	return st, nil
}

func (j Journal) String() string   { return "progress journal of " + j.name.String() }
func (j Journal) GoString() string { return j.String() }
