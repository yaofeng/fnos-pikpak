package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// RestoreAttempt is one share restore whose copy may still need confirming.
// It is saved atomically with the pre-restore folder snapshots before the
// restore POST, so a lost response or process restart can continue checking
// the same account and baseline without submitting a duplicate.
type RestoreAttempt struct {
	ShareID       string
	FileID        string
	AccountID     string
	TaskID        string
	ShareFileName string
	TargetName    string
	Owner         string
	Size          int64
	BeforeRoot    []string
	BeforePack    []string
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

// CreateRestoreAttempt atomically saves a new attempt together with its
// snapshot. If an attempt already exists for the same (uid, share_id,
// share_file_id), created is false and the existing row is returned unchanged
// so its original snapshot is never overwritten.
func (s *Store) CreateRestoreAttempt(ctx context.Context, uid int, a RestoreAttempt) (RestoreAttempt, bool, error) {
	now := time.Now().UTC()
	if a.CreatedAt.IsZero() {
		a.CreatedAt = now
	}
	if a.UpdatedAt.IsZero() {
		a.UpdatedAt = now
	}
	root, err := json.Marshal(nonNilStrings(a.BeforeRoot))
	if err != nil {
		return RestoreAttempt{}, false, err
	}
	pack, err := json.Marshal(nonNilStrings(a.BeforePack))
	if err != nil {
		return RestoreAttempt{}, false, err
	}
	res, err := s.db.ExecContext(ctx, `
INSERT INTO restore_attempts(uid, share_id, share_file_id, account_id, task_id,
  share_file_name, target_name, share_owner, size, before_root, before_pack,
  created_at, updated_at)
VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)
ON CONFLICT(uid, share_id, share_file_id) DO NOTHING`,
		uid, a.ShareID, a.FileID, a.AccountID, a.TaskID,
		a.ShareFileName, a.TargetName, a.Owner, a.Size, string(root), string(pack),
		a.CreatedAt.UTC().Format(time.RFC3339Nano),
		a.UpdatedAt.UTC().Format(time.RFC3339Nano))
	if err != nil {
		return RestoreAttempt{}, false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return RestoreAttempt{}, false, err
	}
	if n == 0 {
		existing, err := s.GetRestoreAttempt(ctx, uid, a.ShareID, a.FileID)
		if err != nil {
			return RestoreAttempt{}, false, err
		}
		return existing, false, nil
	}
	a.BeforeRoot = append([]string(nil), a.BeforeRoot...)
	a.BeforePack = append([]string(nil), a.BeforePack...)
	return a, true, nil
}

// GetRestoreAttempt returns the pending attempt for one share file.
func (s *Store) GetRestoreAttempt(ctx context.Context, uid int, shareID, fileID string) (RestoreAttempt, error) {
	row := s.db.QueryRowContext(ctx, `
SELECT share_id, share_file_id, account_id, task_id, share_file_name, target_name,
       share_owner, size, before_root, before_pack, created_at, updated_at
FROM restore_attempts WHERE uid = ? AND share_id = ? AND share_file_id = ?`,
		uid, shareID, fileID)
	return scanRestoreAttempt(row)
}

// SetRestoreAttemptTaskID records the task id returned by a successful
// restore response. An empty id is a no-op: the pending row stays for
// directory confirmation.
func (s *Store) SetRestoreAttemptTaskID(ctx context.Context, uid int, shareID, fileID, taskID string) error {
	if taskID == "" {
		return nil
	}
	_, err := s.db.ExecContext(ctx, `
UPDATE restore_attempts SET task_id = ?, updated_at = ?
WHERE uid = ? AND share_id = ? AND share_file_id = ?`,
		taskID, time.Now().UTC().Format(time.RFC3339Nano), uid, shareID, fileID)
	return err
}

// ConfirmRestoreAttempt records the copy relation and removes the pending
// attempt in one transaction. A crash can never leave a registered copy with
// a pending row that would later locate it again, or a pending row without
// its relation after the copy was confirmed.
func (s *Store) ConfirmRestoreAttempt(ctx context.Context, uid int, shareID, fileID string, copy ShareFileCopy) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := putShareFileCopy(ctx, tx, uid, copy); err != nil {
		_ = tx.Rollback()
		return err
	}
	if _, err := tx.ExecContext(ctx, `
DELETE FROM restore_attempts WHERE uid = ? AND share_id = ? AND share_file_id = ?`,
		uid, shareID, fileID); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

// DeleteRestoreAttempt forgets one pending attempt.
func (s *Store) DeleteRestoreAttempt(ctx context.Context, uid int, shareID, fileID string) error {
	_, err := s.db.ExecContext(ctx,
		`DELETE FROM restore_attempts WHERE uid = ? AND share_id = ? AND share_file_id = ?`,
		uid, shareID, fileID)
	return err
}

// DeleteRestoreAttemptsByAccount clears the attempts whose account was
// unbound: the copy in that account's drive is no longer reachable.
func (s *Store) DeleteRestoreAttemptsByAccount(ctx context.Context, uid int, accountID string) error {
	_, err := s.db.ExecContext(ctx,
		`DELETE FROM restore_attempts WHERE uid = ? AND account_id = ?`, uid, accountID)
	return err
}

func scanRestoreAttempt(row rowScanner) (RestoreAttempt, error) {
	var (
		a                  RestoreAttempt
		rootJSON, packJSON string
		created, updated   string
	)
	err := row.Scan(&a.ShareID, &a.FileID, &a.AccountID, &a.TaskID,
		&a.ShareFileName, &a.TargetName, &a.Owner, &a.Size,
		&rootJSON, &packJSON, &created, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return RestoreAttempt{}, ErrNotFound
	}
	if err != nil {
		return RestoreAttempt{}, err
	}
	if err := json.Unmarshal([]byte(rootJSON), &a.BeforeRoot); err != nil {
		return RestoreAttempt{}, fmt.Errorf("store: restore attempt before_root: %w", err)
	}
	if err := json.Unmarshal([]byte(packJSON), &a.BeforePack); err != nil {
		return RestoreAttempt{}, fmt.Errorf("store: restore attempt before_pack: %w", err)
	}
	a.CreatedAt = parseTime(created)
	a.UpdatedAt = parseTime(updated)
	return a, nil
}

func nonNilStrings(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}
