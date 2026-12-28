package store

// migrations are applied in order inside a transaction. Never edit an applied
// migration; add a new one.
var migrations = []string{
	`
CREATE TABLE users (
  uid           INTEGER PRIMARY KEY,
  username      TEXT NOT NULL DEFAULT '',
  pikpak_sub    TEXT NOT NULL DEFAULT '',
  display_name  TEXT NOT NULL DEFAULT '',
  avatar        TEXT NOT NULL DEFAULT '',
  vip_type      TEXT NOT NULL DEFAULT '',
  vip_expire    TEXT NOT NULL DEFAULT '',
  status        TEXT NOT NULL DEFAULT 'active',
  bound_at      TEXT NOT NULL DEFAULT '',
  updated_at    TEXT NOT NULL DEFAULT ''
);

CREATE TABLE credentials (
  uid                 INTEGER PRIMARY KEY,
  auth_type           TEXT NOT NULL DEFAULT 'oauth',
  client_id           TEXT NOT NULL,
  access_token_enc    BLOB NOT NULL,
  refresh_token_enc   BLOB NOT NULL,
  access_expires_at   TEXT NOT NULL,
  refresh_expires_at  TEXT NOT NULL DEFAULT '',
  scopes              TEXT NOT NULL DEFAULT '',
  device_id_enc       BLOB NOT NULL,
  updated_at          TEXT NOT NULL
);

CREATE TABLE auth_flows (
  id               TEXT PRIMARY KEY,
  uid              INTEGER NOT NULL,
  device_code_enc  BLOB NOT NULL,
  user_code        TEXT NOT NULL,
  verify_url       TEXT NOT NULL,
  interval_sec     INTEGER NOT NULL,
  expires_at       TEXT NOT NULL,
  status           TEXT NOT NULL,
  error            TEXT NOT NULL DEFAULT '',
  created_at       TEXT NOT NULL
);
`,
	`
CREATE TABLE granted_folders (
  uid        INTEGER NOT NULL,
  path       TEXT NOT NULL,
  label      TEXT NOT NULL DEFAULT '',
  granted_at TEXT NOT NULL,
  PRIMARY KEY (uid, path)
);

CREATE TABLE settings (
  key   TEXT PRIMARY KEY,
  value TEXT NOT NULL
);

CREATE TABLE user_settings (
  uid   INTEGER NOT NULL,
  key   TEXT NOT NULL,
  value TEXT NOT NULL,
  PRIMARY KEY (uid, key)
);
`,
	`
CREATE TABLE download_jobs (
  id             TEXT PRIMARY KEY,
  uid            INTEGER NOT NULL,
  file_id        TEXT NOT NULL,
  file_name      TEXT NOT NULL,
  dest_dir       TEXT NOT NULL,
  dest_path      TEXT NOT NULL,
  size           INTEGER NOT NULL DEFAULT 0,
  downloaded     INTEGER NOT NULL DEFAULT 0,
  status         TEXT NOT NULL,
  error_code     TEXT NOT NULL DEFAULT '',
  error_message  TEXT NOT NULL DEFAULT '',
  link_expire_at TEXT NOT NULL DEFAULT '',
  created_at     TEXT NOT NULL,
  updated_at     TEXT NOT NULL
);
CREATE INDEX idx_download_jobs_uid_status ON download_jobs(uid, status);
`,
	`
CREATE TABLE upload_jobs (
  id            TEXT PRIMARY KEY,
  uid           INTEGER NOT NULL,
  local_path    TEXT NOT NULL,
  parent_id     TEXT NOT NULL,
  remote_name   TEXT NOT NULL,
  size          INTEGER NOT NULL DEFAULT 0,
  uploaded      INTEGER NOT NULL DEFAULT 0,
  status        TEXT NOT NULL,
  error_code    TEXT NOT NULL DEFAULT '',
  error_message TEXT NOT NULL DEFAULT '',
  created_at    TEXT NOT NULL,
  updated_at    TEXT NOT NULL
);
CREATE INDEX idx_upload_jobs_uid_status ON upload_jobs(uid, status);
`,
	`
CREATE TABLE share_favorites (
  id            INTEGER PRIMARY KEY AUTOINCREMENT,
  uid           INTEGER NOT NULL,
  share_id      TEXT NOT NULL,
  title         TEXT NOT NULL DEFAULT '',
  pass_code_enc BLOB NOT NULL DEFAULT x'',
  created_at    TEXT NOT NULL,
  UNIQUE (uid, share_id)
);
CREATE INDEX idx_share_favorites_uid ON share_favorites(uid, created_at);
`,
	`
CREATE TABLE video_favorites (
  id            INTEGER PRIMARY KEY AUTOINCREMENT,
  uid           INTEGER NOT NULL,
  share_id      TEXT NOT NULL,
  file_id       TEXT NOT NULL,
  name          TEXT NOT NULL DEFAULT '',
  size          INTEGER NOT NULL DEFAULT 0,
  owner         TEXT NOT NULL DEFAULT '',
  share_title   TEXT NOT NULL DEFAULT '',
  display_name  TEXT NOT NULL DEFAULT '',
  pass_code_enc BLOB NOT NULL DEFAULT x'',
  created_at    TEXT NOT NULL,
  UNIQUE (uid, share_id, file_id)
);
CREATE INDEX idx_video_favorites_uid ON video_favorites(uid, created_at);
`,
	`
ALTER TABLE share_favorites ADD COLUMN display_title TEXT NOT NULL DEFAULT '';
`,
	`
ALTER TABLE video_favorites ADD COLUMN group_label TEXT NOT NULL DEFAULT '';
`,
	`
ALTER TABLE video_favorites ADD COLUMN restored_file_id TEXT NOT NULL DEFAULT '';
`,
	`
ALTER TABLE share_favorites ADD COLUMN owner_name TEXT NOT NULL DEFAULT '';
`,
	`
ALTER TABLE share_favorites ADD COLUMN owner_avatar TEXT NOT NULL DEFAULT '';
`,
	`
ALTER TABLE share_favorites ADD COLUMN share_created_at TEXT NOT NULL DEFAULT '';
`,
	`
ALTER TABLE share_favorites ADD COLUMN expire_at INTEGER NOT NULL DEFAULT 0;
`,
	`
ALTER TABLE share_favorites ADD COLUMN file_count INTEGER NOT NULL DEFAULT -1;
`,
	`
ALTER TABLE share_favorites ADD COLUMN total_size INTEGER NOT NULL DEFAULT 0;
`,
	`
ALTER TABLE share_favorites ADD COLUMN stats_at TEXT NOT NULL DEFAULT '';
`,
	`
-- Multi-account: one fnOS user may bind several PikPak accounts. The old
-- single-row tables keep their data until migrateData carries it over.
CREATE TABLE pikpak_accounts (
  id           TEXT PRIMARY KEY,          -- 16 hex 随机，绑定流程发起时生成，永久不变
  uid          INTEGER NOT NULL,
  pikpak_sub   TEXT NOT NULL DEFAULT '',
  display_name TEXT NOT NULL DEFAULT '',
  avatar       TEXT NOT NULL DEFAULT '',
  vip_type     TEXT NOT NULL DEFAULT '',
  vip_expire   TEXT NOT NULL DEFAULT '',
  status       TEXT NOT NULL DEFAULT 'active',   -- active | reauth_required | disabled
  bound_at     TEXT NOT NULL DEFAULT '',
  updated_at   TEXT NOT NULL DEFAULT ''
);
CREATE INDEX idx_pikpak_accounts_uid ON pikpak_accounts(uid, bound_at);

-- 凭据表按账号重建（PK 从 uid 换成 account_id，uid 保留用于归属校验）
CREATE TABLE credentials2 (
  account_id         TEXT PRIMARY KEY,
  uid                INTEGER NOT NULL,
  auth_type          TEXT NOT NULL DEFAULT 'oauth',
  client_id          TEXT NOT NULL,
  access_token_enc   BLOB NOT NULL,
  refresh_token_enc  BLOB NOT NULL,
  access_expires_at  TEXT NOT NULL,
  refresh_expires_at TEXT NOT NULL DEFAULT '',
  scopes             TEXT NOT NULL DEFAULT '',
  device_id_enc      BLOB NOT NULL,
  updated_at         TEXT NOT NULL
);

ALTER TABLE download_jobs ADD COLUMN account_id TEXT NOT NULL DEFAULT '';
ALTER TABLE upload_jobs   ADD COLUMN account_id TEXT NOT NULL DEFAULT '';
ALTER TABLE auth_flows    ADD COLUMN account_id TEXT NOT NULL DEFAULT '';
ALTER TABLE video_favorites ADD COLUMN restored_account_id TEXT NOT NULL DEFAULT '';
`,
	`
CREATE TABLE share_cache_dirs (
  uid          INTEGER NOT NULL,
  share_id     TEXT NOT NULL,
  folder_id    TEXT NOT NULL DEFAULT '',
  fetched_at   TEXT NOT NULL,
  complete     INTEGER NOT NULL DEFAULT 0,
  item_count   INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (uid, share_id, folder_id)
);

CREATE TABLE share_cache_entries (
  uid           INTEGER NOT NULL,
  share_id      TEXT NOT NULL,
  file_id       TEXT NOT NULL,
  parent_id     TEXT NOT NULL,
  name          TEXT NOT NULL,
  name_lower    TEXT NOT NULL,
  kind          TEXT NOT NULL,
  size          INTEGER NOT NULL DEFAULT 0,
  category      TEXT NOT NULL DEFAULT '',
  mime_type     TEXT NOT NULL DEFAULT '',
  modified_time TEXT NOT NULL DEFAULT '',
  phase         TEXT NOT NULL DEFAULT '',
  restored      INTEGER NOT NULL DEFAULT 0,
  favorited     INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (uid, share_id, file_id)
);
CREATE INDEX idx_share_cache_entries_parent
  ON share_cache_entries(uid, share_id, parent_id);
CREATE INDEX idx_share_cache_entries_name
  ON share_cache_entries(uid, name_lower);

CREATE TABLE share_cache_state (
  uid          INTEGER NOT NULL,
  share_id     TEXT NOT NULL,
  title        TEXT NOT NULL DEFAULT '',
  owner        TEXT NOT NULL DEFAULT '',
  indexed_at   TEXT NOT NULL DEFAULT '',
  attempted_at TEXT NOT NULL DEFAULT '',
  dirs         INTEGER NOT NULL DEFAULT 0,
  entries      INTEGER NOT NULL DEFAULT 0,
  truncated    INTEGER NOT NULL DEFAULT 0,
  error        TEXT NOT NULL DEFAULT '',
  PRIMARY KEY (uid, share_id)
);
`,
	`
-- Folder listings and the cache export read one folder at a time, ordered by
-- name. The old index stopped at parent_id, so SQLite walked the user's name
-- index and sorted each folder's rows in a temp B-tree: one share with a few
-- thousand folders made the export scan the whole cache per folder. Carrying
-- name_lower and file_id makes the lookup and its order one index range.
DROP INDEX idx_share_cache_entries_parent;
CREATE INDEX idx_share_cache_entries_parent
  ON share_cache_entries(uid, share_id, parent_id, name_lower, file_id);
`,
	`
-- A failure now carries why it happened, so the retry window can follow the
-- cause (throttle, dead share, re-login) instead of one fixed hour for
-- everything. The retry time is derived from this, never stored beside it.
ALTER TABLE share_cache_state ADD COLUMN error_kind TEXT NOT NULL DEFAULT '';
`,
	`
-- share_file_copies is the one authoritative answer to "where is the copy of
-- this share file". (uid, share_id, share_file_id) identifies the share file;
-- the row names the account whose drive holds its current copy. A re-restore
-- on another account updates the row instead of adding a second one. The row
-- is deleted only when the copy is permanently gone (permanent delete, empty
-- trash, unbind); moving it to the trash keeps the row so the badge returns
-- after a restore.
CREATE TABLE share_file_copies (
  uid             INTEGER NOT NULL,
  share_id        TEXT NOT NULL,
  share_file_id   TEXT NOT NULL,
  account_id      TEXT NOT NULL DEFAULT '',
  copy_file_id    TEXT NOT NULL,
  share_file_name TEXT NOT NULL DEFAULT '',
  share_owner     TEXT NOT NULL DEFAULT '',
  created_at      TEXT NOT NULL,
  updated_at      TEXT NOT NULL,
  PRIMARY KEY (uid, share_id, share_file_id)
);
CREATE INDEX idx_share_file_copies_uid_copy ON share_file_copies(uid, copy_file_id);
CREATE INDEX idx_share_file_copies_uid_account ON share_file_copies(uid, account_id);

-- share_downloads remembers "this share file was downloaded once". It is
-- independent of the copy relation: deleting the copy never deletes history,
-- which is what keeps the 已下载 badge after the copy is purged.
CREATE TABLE share_downloads (
  uid                 INTEGER NOT NULL,
  share_owner         TEXT NOT NULL DEFAULT '',
  share_id            TEXT NOT NULL,
  share_file_id       TEXT NOT NULL,
  share_file_name     TEXT NOT NULL DEFAULT '',
  first_downloaded_at TEXT NOT NULL,
  last_downloaded_at  TEXT NOT NULL,
  PRIMARY KEY (uid, share_id, share_file_id)
);
CREATE INDEX idx_share_downloads_uid_file ON share_downloads(uid, share_file_id);

-- A download job carries the share file it came from, so a successful
-- transfer can record its history and copy relation in the same transaction.
-- Jobs queued before this migration have empty values and never record.
ALTER TABLE download_jobs ADD COLUMN source_share_id TEXT NOT NULL DEFAULT '';
ALTER TABLE download_jobs ADD COLUMN source_share_file_id TEXT NOT NULL DEFAULT '';
ALTER TABLE download_jobs ADD COLUMN source_share_name TEXT NOT NULL DEFAULT '';
ALTER TABLE download_jobs ADD COLUMN source_share_owner TEXT NOT NULL DEFAULT '';
`,
	`
CREATE TABLE desktop_tokens (
  id             TEXT PRIMARY KEY,          -- 16 hex 公开 id
  uid            INTEGER NOT NULL,          -- 绑定的飞牛用户
  name           TEXT NOT NULL,             -- 设备名（1~64 字符）
  token_hash     TEXT NOT NULL UNIQUE,      -- SHA-256(明文 token) 的 hex
  scope          TEXT NOT NULL DEFAULT 'full', -- full | readonly（预留）
  created_at     TEXT NOT NULL,
  expires_at     TEXT NOT NULL,
  last_used_at   TEXT NOT NULL DEFAULT '',
  last_used_ip   TEXT NOT NULL DEFAULT '',
  last_used_ua   TEXT NOT NULL DEFAULT '',
  revoked_at     TEXT NOT NULL DEFAULT '',
  revoked_reason TEXT NOT NULL DEFAULT ''
);
CREATE INDEX idx_desktop_tokens_uid ON desktop_tokens(uid, created_at);
`,
	`
-- app_logs stores the redacted structured events shown in 设置 → 查看日志.
-- The table lives in the business database so it survives PIKPAK_CACHE_DB=off
-- and process restarts; every query is uid-scoped and bounded to 7 days.
CREATE TABLE app_logs (
  id         INTEGER PRIMARY KEY AUTOINCREMENT,
  ts_ms      INTEGER NOT NULL,
  uid        INTEGER NOT NULL DEFAULT 0,
  level      TEXT NOT NULL DEFAULT 'INFO',
  msg        TEXT NOT NULL DEFAULT '',
  request_id TEXT NOT NULL DEFAULT '',
  fields     TEXT NOT NULL DEFAULT '{}'
);
CREATE INDEX idx_app_logs_uid_id ON app_logs(uid, id DESC);
CREATE INDEX idx_app_logs_uid_request ON app_logs(uid, request_id, id);
CREATE INDEX idx_app_logs_ts ON app_logs(ts_ms);
`,
	`
-- restore_attempts is the pre-submit journal for a share restore. The row
-- and the original folder snapshot are written in one statement before the
-- non-idempotent /share/restore POST, so an empty or lost task id can still be
-- confirmed after a process restart. The row is deleted only when the copy is
-- recorded in share_file_copies or the submit is definitively rejected.
CREATE TABLE restore_attempts (
  uid             INTEGER NOT NULL,
  share_id        TEXT NOT NULL,
  share_file_id   TEXT NOT NULL,
  account_id      TEXT NOT NULL,
  task_id         TEXT NOT NULL DEFAULT '',
  share_file_name TEXT NOT NULL DEFAULT '',
  target_name     TEXT NOT NULL DEFAULT '',
  share_owner     TEXT NOT NULL DEFAULT '',
  size            INTEGER NOT NULL DEFAULT 0,
  before_root     TEXT NOT NULL DEFAULT '[]',
  before_pack     TEXT NOT NULL DEFAULT '[]',
  created_at      TEXT NOT NULL,
  updated_at      TEXT NOT NULL,
  PRIMARY KEY (uid, share_id, share_file_id)
);
CREATE INDEX idx_restore_attempts_uid_account ON restore_attempts(uid, account_id);
`,
}
