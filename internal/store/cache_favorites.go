package store

import (
	"context"
	"database/sql"
	"time"
)

// The favorite mirror in pikpak-cache.db makes cross-share search a one-database
// query again after the cache left pikpak.db. Every favorite mutation updates
// it inside the same request, and ReconcileCacheFavorites repairs drift left by
// a crash between the two writes.

// mirrorCacheFavorite writes one favorite's mirror row and keeps the matching
// share_cache_state row in step, in one transaction on the cache writer.
func (s *Store) mirrorCacheFavorite(ctx context.Context, uid int, shareID, title, displayTitle string, favorited bool) error {
	if s.cache == nil {
		return nil
	}
	s.cache.favoriteMu.Lock()
	defer s.cache.favoriteMu.Unlock()
	return s.mirrorCacheFavoriteLocked(ctx, uid, shareID, title, displayTitle, favorited)
}

func (s *Store) mirrorCacheFavoriteLocked(ctx context.Context, uid int, shareID, title, displayTitle string, favorited bool) error {
	tx, err := s.cache.write.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if err := upsertCacheFavorite(ctx, tx, uid, shareID, title, displayTitle, favorited); err != nil {
		return err
	}
	value := cacheBool(favorited)
	if _, err := tx.ExecContext(ctx, `
UPDATE share_cache_state SET favorited = ?, active = ?
WHERE uid = ? AND share_id = ?`, value, value, uid, shareID); err != nil {
		return err
	}
	return tx.Commit()
}

func upsertCacheFavorite(ctx context.Context, tx *sql.Tx, uid int, shareID, title, displayTitle string, favorited bool) error {
	value := cacheBool(favorited)
	_, err := tx.ExecContext(ctx, `
INSERT INTO cache_favorites(uid, share_id, title, display_title, favorited, active, updated_at)
VALUES(?,?,?,?,?,?,?)
ON CONFLICT(uid, share_id) DO UPDATE SET
  title = CASE WHEN excluded.title <> '' THEN excluded.title ELSE cache_favorites.title END,
  display_title = excluded.display_title,
  favorited = excluded.favorited,
  active = excluded.active,
  updated_at = excluded.updated_at`,
		uid, shareID, title, displayTitle, value, value,
		time.Now().UTC().Format(time.RFC3339Nano))
	return err
}

// ReconcileCacheFavorites makes the mirror match share_favorites exactly. It
// runs at startup and once a day: a favorite written while the cache database
// was unavailable (or a deletion made behind the mirror's back) converges
// without touching the business rows.
func (s *Store) ReconcileCacheFavorites(ctx context.Context) error {
	if s.cache == nil {
		return nil
	}
	s.cache.favoriteMu.Lock()
	defer s.cache.favoriteMu.Unlock()

	type favKey struct {
		uid     int
		shareID string
	}
	favorites := map[favKey]ShareFavorite{}
	rows, err := s.db.QueryContext(ctx, `
SELECT uid, share_id, title, display_title FROM share_favorites`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var (
			uid     int
			shareID string
			fav     ShareFavorite
		)
		if err := rows.Scan(&uid, &shareID, &fav.Title, &fav.DisplayTitle); err != nil {
			rows.Close()
			return err
		}
		fav.ShareID = shareID
		favorites[favKey{uid: uid, shareID: shareID}] = fav
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}

	tx, err := s.cache.write.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	for key, fav := range favorites {
		if err := upsertCacheFavorite(ctx, tx, key.uid, key.shareID, fav.Title, fav.DisplayTitle, true); err != nil {
			return err
		}
	}

	// Clear mirror rows whose favorite no longer exists.
	mirrorKeys, err := cacheKeys(ctx, tx, `SELECT uid, share_id FROM cache_favorites`)
	if err != nil {
		return err
	}
	for _, key := range mirrorKeys {
		if _, ok := favorites[favKey{uid: key.uid, shareID: key.shareID}]; ok {
			continue
		}
		if _, err := tx.ExecContext(ctx, `
UPDATE cache_favorites SET favorited = 0, active = 0, updated_at = ?
WHERE uid = ? AND share_id = ?`,
			time.Now().UTC().Format(time.RFC3339Nano), key.uid, key.shareID); err != nil {
			return err
		}
	}

	// Keep the denormalised flags on state rows consistent too.
	stateKeys, err := cacheKeys(ctx, tx, `SELECT uid, share_id FROM share_cache_state`)
	if err != nil {
		return err
	}
	for _, key := range stateKeys {
		value := 0
		if _, ok := favorites[favKey{uid: key.uid, shareID: key.shareID}]; ok {
			value = 1
		}
		if _, err := tx.ExecContext(ctx, `
UPDATE share_cache_state SET favorited = ?, active = ?
WHERE uid = ? AND share_id = ?`, value, value, key.uid, key.shareID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

type cacheKey struct {
	uid     int
	shareID string
}

// cacheKeys collects (uid, share_id) pairs, closing the rows before the caller
// starts writing on the same transaction.
func cacheKeys(ctx context.Context, tx *sql.Tx, query string) ([]cacheKey, error) {
	rows, err := tx.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []cacheKey{}
	for rows.Next() {
		var key cacheKey
		if err := rows.Scan(&key.uid, &key.shareID); err != nil {
			return nil, err
		}
		out = append(out, key)
	}
	return out, rows.Err()
}
