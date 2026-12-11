package store

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"time"
)

// ShareFavorite is a saved share link. The pass code is sealed at rest and
// only ever decrypted by GetShareFavorite, so a list response cannot leak it.
type ShareFavorite struct {
	ID      int64  `json:"id"`
	UID     int    `json:"-"`
	ShareID string `json:"share_id"`
	Title   string `json:"title"`
	// DisplayTitle renames the favourite locally. PikPak knows nothing about
	// it, so the real share title stays in Title.
	DisplayTitle string    `json:"display_title"`
	Protected    bool      `json:"protected"`
	CreatedAt    time.Time `json:"created_at"`

	// Metadata PikPak reports when the share is opened: who shared it, when,
	// whether it expires, and the totals a recursive walk counted.
	OwnerName      string `json:"owner_name"`
	OwnerAvatar    string `json:"owner_avatar"`
	ShareCreatedAt string `json:"share_created_at"`
	// ExpireAt is unix seconds; -1 permanent, 0 unknown.
	ExpireAt int64 `json:"expire_at"`
	// FileCount is -1 until the totals have been counted; TotalSize follows.
	FileCount  int64  `json:"file_count"`
	TotalSize  int64  `json:"total_size"`
	StatsAt    string `json:"-"`
	StatsReady bool   `json:"stats_checked"`

	PassCode string `json:"-"`
	encPass  []byte
}

// sharePassAAD stays bound to the fnOS uid: favourites are per-user, the
// multi-account data migration does not re-encrypt them, so the stored pass
// codes must keep their original AAD bytes to stay readable.
func sharePassAAD(uid int, shareID string) []byte {
	return []byte(strconv.Itoa(uid) + ":share_pass_code:" + shareID)
}

// AddShareFavorite saves or updates the favourite for one share. An empty pass
// code leaves the stored one in place: the code is only needed once, and a
// second save from an already-open share must not erase it.
func (s *Store) AddShareFavorite(ctx context.Context, uid int, shareID, title, passCode string) (ShareFavorite, error) {
	enc := []byte{}
	var err error
	if passCode != "" {
		enc, err = Encrypt(s.key, sharePassAAD(uid, shareID), []byte(passCode))
		if err != nil {
			return ShareFavorite{}, err
		}
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	_, err = s.db.ExecContext(ctx, `
INSERT INTO share_favorites(uid, share_id, title, pass_code_enc, created_at)
VALUES(?,?,?,?,?)
ON CONFLICT(uid, share_id) DO UPDATE SET
  title=excluded.title,
  pass_code_enc=CASE WHEN length(excluded.pass_code_enc) > 0
    THEN excluded.pass_code_enc ELSE share_favorites.pass_code_enc END`,
		uid, shareID, title, enc, now)
	if err != nil {
		return ShareFavorite{}, err
	}
	fav, err := s.shareFavoriteByShareID(ctx, uid, shareID)
	if err != nil {
		return ShareFavorite{}, err
	}
	if err := s.mirrorCacheFavorite(ctx, uid, shareID, fav.Title, fav.DisplayTitle, true); err != nil {
		return ShareFavorite{}, err
	}
	// A link-opened share can already carry cache state stamped by its link
	// job. Favouriting must put the share back on the crawl queue: the
	// favourite needs the whole tree and remembered totals, not one browsed
	// directory. Empty stamps are what shareCacheDue treats as "never tried".
	if _, err := s.cacheWriter().ExecContext(ctx, `
UPDATE share_cache_state SET attempted_at = '', indexed_at = ''
WHERE uid = ? AND share_id = ?`, uid, shareID); err != nil {
		return ShareFavorite{}, err
	}
	return fav, nil
}

func (s *Store) shareFavoriteByShareID(ctx context.Context, uid int, shareID string) (ShareFavorite, error) {
	row := s.db.QueryRowContext(ctx, `
SELECT id, uid, share_id, title, display_title, owner_name, owner_avatar, share_created_at, expire_at, file_count, total_size, stats_at, pass_code_enc, created_at
FROM share_favorites WHERE uid = ? AND share_id = ?`, uid, shareID)
	return scanShareFavorite(row)
}

// ShareFavoriteByShareID finds the row a share was saved under, so opening the
// share can refresh its cached statistics. ErrNotFound when it is not saved.
func (s *Store) ShareFavoriteByShareID(ctx context.Context, uid int, shareID string) (ShareFavorite, error) {
	return s.shareFavoriteByShareID(ctx, uid, shareID)
}

// ListShareFavorites returns the user's favourites, newest first.
func (s *Store) ListShareFavorites(ctx context.Context, uid int) ([]ShareFavorite, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT id, uid, share_id, title, display_title, owner_name, owner_avatar, share_created_at, expire_at, file_count, total_size, stats_at, pass_code_enc, created_at
FROM share_favorites WHERE uid = ? ORDER BY created_at DESC`, uid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ShareFavorite{}
	for rows.Next() {
		fav, err := scanShareFavorite(rows)
		if err != nil {
			return nil, err
		}
		// The list is a read path: the code stays sealed.
		fav.PassCode = ""
		out = append(out, fav)
	}
	return out, rows.Err()
}

// GetShareFavorite returns one favourite with its pass code decrypted.
func (s *Store) GetShareFavorite(ctx context.Context, uid int, id int64) (ShareFavorite, error) {
	row := s.db.QueryRowContext(ctx, `
SELECT id, uid, share_id, title, display_title, owner_name, owner_avatar, share_created_at, expire_at, file_count, total_size, stats_at, pass_code_enc, created_at
FROM share_favorites WHERE uid = ? AND id = ?`, uid, id)
	fav, err := scanShareFavorite(row)
	if err != nil {
		return ShareFavorite{}, err
	}
	if len(fav.encPass) > 0 {
		plain, err := Decrypt(s.key, sharePassAAD(uid, fav.ShareID), fav.encPass)
		if err != nil {
			return ShareFavorite{}, err
		}
		fav.PassCode = string(plain)
	}
	return fav, nil
}

// SharePassCode returns the decrypted code saved with a share favourite. A
// video starred from an already-favourited share inherited no code (the
// browser never saw it), so it takes the code from here.
func (s *Store) SharePassCode(ctx context.Context, uid int, shareID string) (string, error) {
	fav, err := s.shareFavoriteByShareID(ctx, uid, shareID)
	if err != nil {
		return "", err
	}
	if len(fav.encPass) == 0 {
		return "", ErrNotFound
	}
	plain, err := Decrypt(s.key, sharePassAAD(uid, shareID), fav.encPass)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

// RenameShareFavorite changes only the local display title. An empty title
// restores the share's own name.
func (s *Store) RenameShareFavorite(ctx context.Context, uid int, id int64, title string) (ShareFavorite, error) {
	res, err := s.db.ExecContext(ctx,
		`UPDATE share_favorites SET display_title = ? WHERE uid = ? AND id = ?`, title, uid, id)
	if err != nil {
		return ShareFavorite{}, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return ShareFavorite{}, err
	}
	if n == 0 {
		return ShareFavorite{}, ErrNotFound
	}
	row := s.db.QueryRowContext(ctx, `
SELECT id, uid, share_id, title, display_title, owner_name, owner_avatar, share_created_at, expire_at, file_count, total_size, stats_at, pass_code_enc, created_at
FROM share_favorites WHERE uid = ? AND id = ?`, uid, id)
	fav, err := scanShareFavorite(row)
	if err != nil {
		return ShareFavorite{}, err
	}
	fav.PassCode = ""
	if err := s.mirrorCacheFavorite(ctx, uid, fav.ShareID, fav.Title, fav.DisplayTitle, true); err != nil {
		return ShareFavorite{}, err
	}
	return fav, nil
}

func (s *Store) DeleteShareFavorite(ctx context.Context, uid int, id int64) error {
	var shareID string
	err := s.db.QueryRowContext(ctx,
		`SELECT share_id FROM share_favorites WHERE uid = ? AND id = ?`, uid, id).Scan(&shareID)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	res, err := s.db.ExecContext(ctx, `DELETE FROM share_favorites WHERE uid = ? AND id = ?`, uid, id)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return s.mirrorCacheFavorite(ctx, uid, shareID, "", "", false)
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanShareFavorite(row rowScanner) (ShareFavorite, error) {
	var fav ShareFavorite
	var created string
	if err := row.Scan(&fav.ID, &fav.UID, &fav.ShareID, &fav.Title, &fav.DisplayTitle,
		&fav.OwnerName, &fav.OwnerAvatar, &fav.ShareCreatedAt, &fav.ExpireAt,
		&fav.FileCount, &fav.TotalSize, &fav.StatsAt, &fav.encPass, &created); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ShareFavorite{}, ErrNotFound
		}
		return ShareFavorite{}, err
	}
	fav.Protected = len(fav.encPass) > 0
	fav.StatsReady = fav.StatsAt != ""
	fav.CreatedAt, _ = time.Parse(time.RFC3339Nano, created)
	return fav, nil
}

// MoveShareFavoriteShare rewrites a favorite saved under an old key — a
// pasted link, from before links were parsed on add — to its share id, and
// re-seals the code under the new key. When that share id is already
// favorited the stale row is dropped and ErrNotFound returned.
func (s *Store) MoveShareFavoriteShare(ctx context.Context, uid int, id int64, shareID, title, passCode string) (ShareFavorite, error) {
	enc := []byte{}
	var err error
	if passCode != "" {
		enc, err = Encrypt(s.key, sharePassAAD(uid, shareID), []byte(passCode))
		if err != nil {
			return ShareFavorite{}, err
		}
	}
	// A different row already holding this share id makes this one the stale
	// duplicate, and the pair is the reason the tidy-up exists. Checking first
	// is what keeps a transient write failure from deleting the favorite: only
	// a real duplicate is dropped, every other error comes back with the row
	// untouched.
	var oldShareID string
	err = s.db.QueryRowContext(ctx,
		`SELECT share_id FROM share_favorites WHERE uid = ? AND id = ?`, uid, id).Scan(&oldShareID)
	if errors.Is(err, sql.ErrNoRows) {
		return ShareFavorite{}, ErrNotFound
	}
	if err != nil {
		return ShareFavorite{}, err
	}

	var taken int
	err = s.db.QueryRowContext(ctx,
		`SELECT 1 FROM share_favorites WHERE uid = ? AND share_id = ? AND id <> ?`,
		uid, shareID, id).Scan(&taken)
	switch {
	case err == nil:
		if _, delErr := s.db.ExecContext(ctx,
			`DELETE FROM share_favorites WHERE uid = ? AND id = ?`, uid, id); delErr != nil {
			return ShareFavorite{}, delErr
		}
		if oldShareID != shareID {
			if err := s.mirrorCacheFavorite(ctx, uid, oldShareID, "", "", false); err != nil {
				return ShareFavorite{}, err
			}
		}
		return ShareFavorite{}, ErrNotFound
	case !errors.Is(err, sql.ErrNoRows):
		return ShareFavorite{}, err
	}
	res, err := s.db.ExecContext(ctx, `
UPDATE share_favorites SET share_id = ?, title = ?,
  pass_code_enc = CASE WHEN length(?) > 0 THEN ? ELSE pass_code_enc END
WHERE uid = ? AND id = ?`, shareID, title, enc, enc, uid, id)
	if err != nil {
		return ShareFavorite{}, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return ShareFavorite{}, err
	}
	if n == 0 {
		return ShareFavorite{}, ErrNotFound
	}
	fav, err := s.shareFavoriteByShareID(ctx, uid, shareID)
	if err != nil {
		return ShareFavorite{}, err
	}
	if oldShareID != shareID {
		if err := s.mirrorCacheFavorite(ctx, uid, oldShareID, "", "", false); err != nil {
			return ShareFavorite{}, err
		}
	}
	if err := s.mirrorCacheFavorite(ctx, uid, shareID, fav.Title, fav.DisplayTitle, true); err != nil {
		return ShareFavorite{}, err
	}
	return fav, nil
}

// ShareFavoriteMeta is what opening a share taught us: who shared it, when,
// whether it expires, and the totals a recursive count produced.
type ShareFavoriteMeta struct {
	OwnerName      string
	OwnerAvatar    string
	ShareCreatedAt string
	ExpireAt       int64
	// FileCount and TotalSize are -1 when unknown; StatsAt is set once a
	// count was attempted, successful or not.
	FileCount int64
	TotalSize int64
	StatsAt   string
}

// UpdateShareFavoriteMeta fills in what PikPak reported, keeping whatever was
// stored for fields this response omits.
// RecalculateShareFavoriteStats rebuilds the favourite's remembered totals
// from what is actually cached for the share. It is called when the share root
// completes, which is the point a crawl may have started from a different
// snapshot (or a seeded total), and again at the end of a rebuild so a partial
// old total cannot survive. The two databases are separate, so the count runs
// on the cache reader and the update on the business writer.
func (s *Store) RecalculateShareFavoriteStats(ctx context.Context, uid int, shareID string) error {
	if s.cache == nil {
		return nil
	}
	var files, size int64
	if err := s.cache.read.QueryRowContext(ctx, `
SELECT COUNT(*), COALESCE(SUM(size), 0) FROM share_cache_entries
WHERE uid = ? AND share_id = ? AND kind = 'drive#file'`, uid, shareID).Scan(&files, &size); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `
UPDATE share_favorites SET file_count = ?, total_size = ?, stats_at = ?
WHERE uid = ? AND share_id = ?`,
		files, size, time.Now().UTC().Format(time.RFC3339Nano), uid, shareID)
	return err
}

// AddShareFavoriteStats applies one directory swap's delta to the favourite's
// remembered file count and size. A directory task only knows its own folder,
// so totals are maintained incrementally; a negative file_count is the "never
// counted" sentinel and becomes the first delta.
func (s *Store) AddShareFavoriteStats(ctx context.Context, uid int, shareID string, files, size int64) error {
	if files == 0 && size == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var current int64
	err = tx.QueryRowContext(ctx, `
SELECT file_count FROM share_favorites WHERE uid = ? AND share_id = ?`, uid, shareID).Scan(&current)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	nextFiles := current + files
	if current < 0 {
		// -1 means "never counted": the first delta is the total, not a sum.
		nextFiles = files
	}
	if nextFiles < 0 {
		nextFiles = 0
	}
	if current < 0 {
		_, err = tx.ExecContext(ctx, `
UPDATE share_favorites SET file_count = ?, total_size = ?, stats_at = ?
WHERE uid = ? AND share_id = ?`,
			nextFiles, size, time.Now().UTC().Format(time.RFC3339Nano), uid, shareID)
	} else {
		_, err = tx.ExecContext(ctx, `
UPDATE share_favorites SET file_count = ?, total_size = total_size + ?, stats_at = ?
WHERE uid = ? AND share_id = ?`,
			nextFiles, size, time.Now().UTC().Format(time.RFC3339Nano), uid, shareID)
	}
	if err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) UpdateShareFavoriteMeta(ctx context.Context, uid int, id int64, m ShareFavoriteMeta) error {
	res, err := s.db.ExecContext(ctx, `
UPDATE share_favorites SET
  owner_name = CASE WHEN ? <> '' THEN ? ELSE owner_name END,
  owner_avatar = CASE WHEN ? <> '' THEN ? ELSE owner_avatar END,
  share_created_at = CASE WHEN ? <> '' THEN ? ELSE share_created_at END,
  expire_at = CASE WHEN ? <> 0 THEN ? ELSE expire_at END,
  file_count = CASE WHEN ? >= 0 THEN ? ELSE file_count END,
  total_size = CASE WHEN ? >= 0 THEN ? ELSE total_size END,
  stats_at = CASE WHEN ? <> '' THEN ? ELSE stats_at END
WHERE uid = ? AND id = ?`,
		m.OwnerName, m.OwnerName,
		m.OwnerAvatar, m.OwnerAvatar,
		m.ShareCreatedAt, m.ShareCreatedAt,
		m.ExpireAt, m.ExpireAt,
		m.FileCount, m.FileCount,
		m.TotalSize, m.TotalSize,
		m.StatsAt, m.StatsAt,
		uid, id)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}
