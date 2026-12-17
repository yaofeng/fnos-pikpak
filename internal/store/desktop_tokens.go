package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// DesktopToken is one device token for the CS (desktop) API. Only the SHA-256
// hash of the plaintext is stored; the plaintext exists in the create/rotate
// response and nowhere else.
type DesktopToken struct {
	ID         string
	UID        int
	Name       string
	Scope      string
	CreatedAt  time.Time
	ExpiresAt  time.Time
	LastUsedAt time.Time
	LastUsedIP string
	LastUsedUA string
	RevokedAt  time.Time
}

const desktopTokenColumns = `id, uid, name, scope, created_at, expires_at, last_used_at, last_used_ip, last_used_ua, revoked_at`

func scanDesktopToken(row rowScanner) (DesktopToken, error) {
	var (
		t                               DesktopToken
		created, expires, lastUsed, rev string
	)
	if err := row.Scan(&t.ID, &t.UID, &t.Name, &t.Scope, &created, &expires,
		&lastUsed, &t.LastUsedIP, &t.LastUsedUA, &rev); err != nil {
		return DesktopToken{}, err
	}
	t.CreatedAt = parseTime(created)
	t.ExpiresAt = parseTime(expires)
	t.LastUsedAt = parseTime(lastUsed)
	t.RevokedAt = parseTime(rev)
	return t, nil
}

func desktopTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

// CreateDesktopToken inserts a new device token row. tokenHash is the hex
// SHA-256 of the plaintext.
func (s *Store) CreateDesktopToken(ctx context.Context, t DesktopToken, tokenHash string) error {
	if t.Scope == "" {
		t.Scope = "full"
	}
	_, err := s.db.ExecContext(ctx, `
INSERT INTO desktop_tokens(id, uid, name, token_hash, scope, created_at, expires_at)
VALUES(?,?,?,?,?,?,?)`,
		t.ID, t.UID, t.Name, tokenHash, t.Scope, desktopTime(t.CreatedAt), desktopTime(t.ExpiresAt))
	return err
}

// ListDesktopTokens returns a user's non-revoked tokens newest first.
func (s *Store) ListDesktopTokens(ctx context.Context, uid int) ([]DesktopToken, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT `+desktopTokenColumns+` FROM desktop_tokens
WHERE uid = ? AND revoked_at = '' ORDER BY created_at DESC, id DESC`, uid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []DesktopToken{}
	for rows.Next() {
		t, err := scanDesktopToken(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// GetDesktopToken returns one token owned by uid, or ErrNotFound.
func (s *Store) GetDesktopToken(ctx context.Context, uid int, id string) (DesktopToken, error) {
	row := s.db.QueryRowContext(ctx, `
SELECT `+desktopTokenColumns+` FROM desktop_tokens WHERE id = ? AND uid = ?`, id, uid)
	t, err := scanDesktopToken(row)
	if errors.Is(err, sql.ErrNoRows) {
		return DesktopToken{}, ErrNotFound
	}
	return t, err
}

// FindDesktopTokenByHash looks up a token by the SHA-256 hex of its
// plaintext. Revoked and expired rows are returned so the caller can tell
// them apart by error code.
func (s *Store) FindDesktopTokenByHash(ctx context.Context, tokenHash string) (DesktopToken, error) {
	row := s.db.QueryRowContext(ctx, `
SELECT `+desktopTokenColumns+` FROM desktop_tokens WHERE token_hash = ?`, tokenHash)
	t, err := scanDesktopToken(row)
	if errors.Is(err, sql.ErrNoRows) {
		return DesktopToken{}, ErrNotFound
	}
	return t, err
}

// TouchDesktopToken records the last use of a live token.
func (s *Store) TouchDesktopToken(ctx context.Context, id string, at time.Time, ip, ua string) error {
	_, err := s.db.ExecContext(ctx, `
UPDATE desktop_tokens SET last_used_at = ?, last_used_ip = ?, last_used_ua = ?
WHERE id = ? AND revoked_at = ''`, desktopTime(at), ip, ua, id)
	return err
}

// RevokeDesktopToken marks a user-owned, live token as revoked. A token that
// does not exist, belongs to another user, or is already revoked reports
// ErrNotFound, which the API maps to 404.
func (s *Store) RevokeDesktopToken(ctx context.Context, uid int, id string, at time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var revoked string
	err = tx.QueryRowContext(ctx, `
SELECT revoked_at FROM desktop_tokens WHERE id = ? AND uid = ?`, id, uid).Scan(&revoked)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if revoked != "" {
		return ErrNotFound
	}
	if _, err := tx.ExecContext(ctx, `
UPDATE desktop_tokens SET revoked_at = ?, revoked_reason = 'revoked'
WHERE id = ? AND revoked_at = ''`, desktopTime(at), id); err != nil {
		return err
	}
	return tx.Commit()
}

// RotateDesktopToken revokes the old token and creates a replacement with the
// same uid, name and scope inside one transaction. It returns the new row.
func (s *Store) RotateDesktopToken(ctx context.Context, uid int, id, newID, newHash string, now, expiresAt time.Time) (DesktopToken, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return DesktopToken{}, err
	}
	defer func() { _ = tx.Rollback() }()

	row := tx.QueryRowContext(ctx, `
SELECT `+desktopTokenColumns+` FROM desktop_tokens WHERE id = ? AND uid = ?`, id, uid)
	old, err := scanDesktopToken(row)
	if errors.Is(err, sql.ErrNoRows) {
		return DesktopToken{}, ErrNotFound
	}
	if err != nil {
		return DesktopToken{}, err
	}
	if !old.RevokedAt.IsZero() {
		return DesktopToken{}, ErrNotFound
	}
	if _, err := tx.ExecContext(ctx, `
UPDATE desktop_tokens SET revoked_at = ?, revoked_reason = 'rotated'
WHERE id = ? AND revoked_at = ''`, desktopTime(now), id); err != nil {
		return DesktopToken{}, err
	}
	created := DesktopToken{
		ID:        newID,
		UID:       old.UID,
		Name:      old.Name,
		Scope:     old.Scope,
		CreatedAt: now,
		ExpiresAt: expiresAt,
	}
	if created.Scope == "" {
		created.Scope = "full"
	}
	if _, err := tx.ExecContext(ctx, `
INSERT INTO desktop_tokens(id, uid, name, token_hash, scope, created_at, expires_at)
VALUES(?,?,?,?,?,?,?)`,
		created.ID, created.UID, created.Name, newHash, created.Scope,
		desktopTime(created.CreatedAt), desktopTime(created.ExpiresAt)); err != nil {
		return DesktopToken{}, err
	}
	if err := tx.Commit(); err != nil {
		return DesktopToken{}, err
	}
	return created, nil
}
