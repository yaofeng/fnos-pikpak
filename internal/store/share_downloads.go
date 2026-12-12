package store

import (
	"context"
	"strings"
	"time"
)

// ShareDownloadRef identifies one file inside a share. It is the key both
// tables share.
type ShareDownloadRef struct {
	ShareID string `json:"share_id"`
	FileID  string `json:"file_id"`
}

// ShareDownloadRecord is one "downloaded once" fact: which share file, and the
// metadata the app knows about it.
type ShareDownloadRecord struct {
	ShareID string `json:"share_id"`
	FileID  string `json:"file_id"`
	Name    string `json:"name"`
	Owner   string `json:"owner"`
}

// UpsertShareDownloads records successful downloads. A repeat download moves
// last_downloaded_at only; first_downloaded_at and the metadata are kept. Empty
// name/owner never overwrite what was learned before.
func (s *Store) UpsertShareDownloads(ctx context.Context, uid int, recs []ShareDownloadRecord, at time.Time) error {
	return upsertShareDownloads(ctx, s.db, uid, recs, at)
}

func upsertShareDownloads(ctx context.Context, ex dbExecutor, uid int, recs []ShareDownloadRecord, at time.Time) error {
	stamp := at.UTC().Format(time.RFC3339Nano)
	for _, rec := range recs {
		if rec.ShareID == "" || rec.FileID == "" {
			continue
		}
		if _, err := ex.ExecContext(ctx, `
INSERT INTO share_downloads(uid, share_owner, share_id, share_file_id, share_file_name,
  first_downloaded_at, last_downloaded_at)
VALUES(?,?,?,?,?,?,?)
ON CONFLICT(uid, share_id, share_file_id) DO UPDATE SET
  share_owner=CASE WHEN excluded.share_owner <> '' THEN excluded.share_owner
                   ELSE share_downloads.share_owner END,
  share_file_name=CASE WHEN excluded.share_file_name <> '' THEN excluded.share_file_name
                       ELSE share_downloads.share_file_name END,
  last_downloaded_at=excluded.last_downloaded_at`,
			uid, rec.Owner, rec.ShareID, rec.FileID, rec.Name, stamp, stamp); err != nil {
			return err
		}
	}
	return nil
}

// ShareDownloadsSet answers which of the refs were downloaded at least once.
func (s *Store) ShareDownloadsSet(ctx context.Context, uid int, refs []ShareDownloadRef) (map[ShareDownloadRef]bool, error) {
	out := make(map[ShareDownloadRef]bool, len(refs))
	for _, chunk := range uniqueShareRefs(refs, 100) {
		where, pairArgs := shareRefPairs(chunk)
		args := append([]any{uid}, pairArgs...)
		rows, err := s.db.QueryContext(ctx, `
SELECT share_id, share_file_id FROM share_downloads
WHERE uid = ? AND (`+where+`)`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var ref ShareDownloadRef
			if err := rows.Scan(&ref.ShareID, &ref.FileID); err != nil {
				rows.Close()
				return nil, err
			}
			out[ref] = true
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// DeleteShareDownloads removes the "downloaded" memory of the given refs. The
// copy relation is a different table and is left alone: marking a file not
// downloaded does not delete its copy.
func (s *Store) DeleteShareDownloads(ctx context.Context, uid int, refs []ShareDownloadRef) error {
	for _, chunk := range uniqueShareRefs(refs, 100) {
		where, pairArgs := shareRefPairs(chunk)
		args := append([]any{uid}, pairArgs...)
		if _, err := s.db.ExecContext(ctx, `
DELETE FROM share_downloads WHERE uid = ? AND (`+where+`)`, args...); err != nil {
			return err
		}
	}
	return nil
}

// DownloadedCopyIDs maps drive file ids to "was downloaded once" through the
// copy relation: a copy is downloaded when the share file it was restored from
// has a history row. Copies without a relation are absent, not false.
func (s *Store) DownloadedCopyIDs(ctx context.Context, uid int, copyIDs []string) (map[string]bool, error) {
	out := make(map[string]bool, len(copyIDs))
	for _, chunk := range uniqueStrings(copyIDs, 400) {
		placeholders := make([]string, len(chunk))
		args := make([]any, 0, len(chunk)+1)
		args = append(args, uid)
		for i, id := range chunk {
			placeholders[i] = "?"
			args = append(args, id)
		}
		rows, err := s.db.QueryContext(ctx, `
SELECT c.copy_file_id, MAX(CASE WHEN d.share_file_id IS NOT NULL THEN 1 ELSE 0 END)
FROM share_file_copies c
LEFT JOIN share_downloads d
  ON d.uid = c.uid AND d.share_id = c.share_id AND d.share_file_id = c.share_file_id
WHERE c.uid = ? AND c.copy_file_id IN (`+strings.Join(placeholders, ",")+`)
GROUP BY c.copy_file_id`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var (
				id         string
				downloaded int
			)
			if err := rows.Scan(&id, &downloaded); err != nil {
				rows.Close()
				return nil, err
			}
			out[id] = downloaded == 1
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// ShareDownloadRefsFromRecords is a small adapter for callers holding records.
func ShareDownloadRefsFromRecords(recs []ShareDownloadRecord) []ShareDownloadRef {
	refs := make([]ShareDownloadRef, 0, len(recs))
	for _, rec := range recs {
		refs = append(refs, ShareDownloadRef{ShareID: rec.ShareID, FileID: rec.FileID})
	}
	return refs
}

// CompleteDownloadJob is the one success path for a download: in one
// transaction it marks the job done and, when the job came from a share,
// records the download history and the copy relation. A job row deleted while
// it ran returns false and writes nothing — a deleted job is never resurrected
// and never claims a download.
func (s *Store) CompleteDownloadJob(ctx context.Context, j DownloadJob) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()

	now := time.Now().UTC()
	res, err := tx.ExecContext(ctx, `
UPDATE download_jobs SET status='done', error_code='', error_message='', downloaded=?, updated_at=?
WHERE uid = ? AND id = ?`,
		j.Size, now.Format(time.RFC3339Nano), j.UID, j.ID)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	if n == 0 {
		return false, nil
	}

	if j.SourceShareID != "" && j.SourceShareFileID != "" {
		if err := upsertShareDownloads(ctx, tx, j.UID, []ShareDownloadRecord{{
			ShareID: j.SourceShareID,
			FileID:  j.SourceShareFileID,
			Name:    j.SourceShareName,
			Owner:   j.SourceShareOwner,
		}}, now); err != nil {
			return false, err
		}
		if err := putShareFileCopy(ctx, tx, j.UID, ShareFileCopy{
			ShareID:   j.SourceShareID,
			FileID:    j.SourceShareFileID,
			AccountID: j.AccountID,
			CopyID:    j.FileID,
			Name:      j.SourceShareName,
			Owner:     j.SourceShareOwner,
		}); err != nil {
			return false, err
		}
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

// ShareDownloadsCount is the row count, for tests that assert idempotency.
func (s *Store) ShareDownloadsCount(ctx context.Context, out *int) error {
	return s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM share_downloads`).Scan(out)
}
