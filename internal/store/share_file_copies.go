package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// ShareFileCopy is the current copy of one share file: the bound account whose
// drive holds it and the PikPak file id it has there. (ShareID, FileID) is the
// share identity; CopyID is what the drive operations use.
type ShareFileCopy struct {
	ShareID   string
	FileID    string
	AccountID string
	CopyID    string
	Name      string
	Owner     string
	CreatedAt time.Time
	UpdatedAt time.Time
}

// dbExecutor is the shared surface of *sql.DB and *sql.Tx: the relation and
// history writes run both standalone and inside CompleteDownloadJob's
// transaction.
type dbExecutor interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// PutShareFileCopy records the copy of one share file. A second restore of the
// same share file — on another account, or after the old copy was reissued a
// new id — updates the same row: one share file has one current copy. Empty
// name/owner in the update keep what was learned before.
func (s *Store) PutShareFileCopy(ctx context.Context, uid int, c ShareFileCopy) error {
	return putShareFileCopy(ctx, s.db, uid, c)
}

func putShareFileCopy(ctx context.Context, ex dbExecutor, uid int, c ShareFileCopy) error {
	now := time.Now().UTC()
	if c.CreatedAt.IsZero() {
		c.CreatedAt = now
	}
	if c.UpdatedAt.IsZero() {
		c.UpdatedAt = now
	}
	_, err := ex.ExecContext(ctx, `
INSERT INTO share_file_copies(uid, share_id, share_file_id, account_id, copy_file_id,
  share_file_name, share_owner, created_at, updated_at)
VALUES(?,?,?,?,?,?,?,?,?)
ON CONFLICT(uid, share_id, share_file_id) DO UPDATE SET
  account_id=excluded.account_id,
  copy_file_id=excluded.copy_file_id,
  share_file_name=CASE WHEN excluded.share_file_name <> '' THEN excluded.share_file_name
                       ELSE share_file_copies.share_file_name END,
  share_owner=CASE WHEN excluded.share_owner <> '' THEN excluded.share_owner
                   ELSE share_file_copies.share_owner END,
  updated_at=excluded.updated_at`,
		uid, c.ShareID, c.FileID, c.AccountID, c.CopyID, c.Name, c.Owner,
		c.CreatedAt.UTC().Format(time.RFC3339Nano), c.UpdatedAt.UTC().Format(time.RFC3339Nano))
	return err
}

// GetShareFileCopy returns the relation row for one share file.
func (s *Store) GetShareFileCopy(ctx context.Context, uid int, shareID, fileID string) (ShareFileCopy, error) {
	row := s.db.QueryRowContext(ctx, `
SELECT share_id, share_file_id, account_id, copy_file_id, share_file_name, share_owner,
       created_at, updated_at
FROM share_file_copies WHERE uid = ? AND share_id = ? AND share_file_id = ?`,
		uid, shareID, fileID)
	return scanShareFileCopy(row)
}

// ShareFileCopies resolves many share identities at once; missing refs are
// absent from the map.
func (s *Store) ShareFileCopies(ctx context.Context, uid int, refs []ShareDownloadRef) (map[ShareDownloadRef]ShareFileCopy, error) {
	out := make(map[ShareDownloadRef]ShareFileCopy, len(refs))
	for _, chunk := range uniqueShareRefs(refs, 100) {
		where := make([]string, 0, len(chunk))
		args := []any{uid}
		for _, ref := range chunk {
			where = append(where, "(share_id = ? AND share_file_id = ?)")
			args = append(args, ref.ShareID, ref.FileID)
		}
		rows, err := s.db.QueryContext(ctx, `
SELECT share_id, share_file_id, account_id, copy_file_id, share_file_name, share_owner,
       created_at, updated_at
FROM share_file_copies WHERE uid = ? AND (`+strings.Join(where, " OR ")+`)`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			c, err := scanShareFileCopy(rows)
			if err != nil {
				rows.Close()
				return nil, err
			}
			out[ShareDownloadRef{ShareID: c.ShareID, FileID: c.FileID}] = c
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// ShareFileCopiesByCopyIDs maps drive file ids back to the share identity they
// were restored from. A copy that was never restored through the app has no
// entry: it is not a share copy.
func (s *Store) ShareFileCopiesByCopyIDs(ctx context.Context, uid int, copyIDs []string) (map[string]ShareFileCopy, error) {
	out := make(map[string]ShareFileCopy, len(copyIDs))
	for _, chunk := range uniqueStrings(copyIDs, 400) {
		placeholders := make([]string, len(chunk))
		args := make([]any, 0, len(chunk)+1)
		args = append(args, uid)
		for i, id := range chunk {
			placeholders[i] = "?"
			args = append(args, id)
		}
		rows, err := s.db.QueryContext(ctx, `
SELECT share_id, share_file_id, account_id, copy_file_id, share_file_name, share_owner,
       created_at, updated_at
FROM share_file_copies WHERE uid = ? AND copy_file_id IN (`+strings.Join(placeholders, ",")+`)`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			c, err := scanShareFileCopy(rows)
			if err != nil {
				rows.Close()
				return nil, err
			}
			out[c.CopyID] = c
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// DeleteShareFileCopy forgets one share file's copy.
func (s *Store) DeleteShareFileCopy(ctx context.Context, uid int, shareID, fileID string) error {
	_, err := s.db.ExecContext(ctx,
		`DELETE FROM share_file_copies WHERE uid = ? AND share_id = ? AND share_file_id = ?`,
		uid, shareID, fileID)
	return err
}

// DeleteShareFileCopiesByCopies forgets the relations of copies that were
// permanently deleted. accountID narrows the delete to the account that owned
// them, so a stale id in another account's drive cannot match.
func (s *Store) DeleteShareFileCopiesByCopies(ctx context.Context, uid int, accountID string, copyIDs []string) error {
	for _, chunk := range uniqueStrings(copyIDs, 400) {
		placeholders := make([]string, len(chunk))
		args := make([]any, 0, len(chunk)+2)
		args = append(args, uid, accountID)
		for i, id := range chunk {
			placeholders[i] = "?"
			args = append(args, id)
		}
		if _, err := s.db.ExecContext(ctx, `
DELETE FROM share_file_copies
WHERE uid = ? AND account_id = ? AND copy_file_id IN (`+strings.Join(placeholders, ",")+`)`, args...); err != nil {
			return err
		}
	}
	return nil
}

// DeleteShareFileCopiesByAccount forgets every relation of an unbound account:
// its copies are no longer reachable through the app. Download history is a
// separate table and stays.
func (s *Store) DeleteShareFileCopiesByAccount(ctx context.Context, uid int, accountID string) error {
	_, err := s.db.ExecContext(ctx,
		`DELETE FROM share_file_copies WHERE uid = ? AND account_id = ?`, uid, accountID)
	return err
}

func scanShareFileCopy(row rowScanner) (ShareFileCopy, error) {
	var (
		c                ShareFileCopy
		created, updated string
	)
	err := row.Scan(&c.ShareID, &c.FileID, &c.AccountID, &c.CopyID, &c.Name, &c.Owner,
		&created, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return ShareFileCopy{}, ErrNotFound
	}
	if err != nil {
		return ShareFileCopy{}, err
	}
	c.CreatedAt = parseTime(created)
	c.UpdatedAt = parseTime(updated)
	return c, nil
}

// uniqueShareRefs drops blank and repeated refs and splits the rest into
// chunks, so SQL placeholders stay bounded.
func uniqueShareRefs(refs []ShareDownloadRef, chunkSize int) [][]ShareDownloadRef {
	seen := make(map[ShareDownloadRef]bool, len(refs))
	unique := make([]ShareDownloadRef, 0, len(refs))
	for _, ref := range refs {
		if ref.ShareID == "" || ref.FileID == "" || seen[ref] {
			continue
		}
		seen[ref] = true
		unique = append(unique, ref)
	}
	return chunkShareRefs(unique, chunkSize)
}

func chunkShareRefs(refs []ShareDownloadRef, size int) [][]ShareDownloadRef {
	if size <= 0 {
		size = 100
	}
	out := make([][]ShareDownloadRef, 0, (len(refs)+size-1)/size)
	for len(refs) > 0 {
		n := size
		if n > len(refs) {
			n = len(refs)
		}
		out = append(out, refs[:n])
		refs = refs[n:]
	}
	return out
}

// uniqueStrings drops blanks and repeats, then splits into chunks for an IN
// list.
func uniqueStrings(ids []string, size int) [][]string {
	seen := make(map[string]bool, len(ids))
	unique := make([]string, 0, len(ids))
	for _, id := range ids {
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		unique = append(unique, id)
	}
	if size <= 0 {
		size = 400
	}
	out := make([][]string, 0, (len(unique)+size-1)/size)
	for len(unique) > 0 {
		n := size
		if n > len(unique) {
			n = len(unique)
		}
		out = append(out, unique[:n])
		unique = unique[n:]
	}
	return out
}

// shareRefPairs renders refs as an SQL OR-list with its arguments.
func shareRefPairs(refs []ShareDownloadRef) (string, []any) {
	where := make([]string, 0, len(refs))
	args := make([]any, 0, len(refs)*2)
	for _, ref := range refs {
		where = append(where, "(share_id = ? AND share_file_id = ?)")
		args = append(args, ref.ShareID, ref.FileID)
	}
	return strings.Join(where, " OR "), args
}
