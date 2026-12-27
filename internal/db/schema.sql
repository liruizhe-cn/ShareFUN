PRAGMA foreign_keys = ON;

CREATE TABLE IF NOT EXISTS schema_migrations (
    version    INTEGER PRIMARY KEY,
    applied_at INTEGER NOT NULL
) STRICT;

CREATE TABLE IF NOT EXISTS admins (
    id              TEXT PRIMARY KEY,
    username        TEXT NOT NULL UNIQUE,
    password_hash   TEXT NOT NULL,
    totp_secret_enc TEXT,
    totp_enabled    INTEGER NOT NULL DEFAULT 0 CHECK (totp_enabled IN (0, 1)),
    last_totp_step  INTEGER NOT NULL DEFAULT 0,
    created_at      INTEGER NOT NULL,
    updated_at      INTEGER NOT NULL
) STRICT;

CREATE TABLE IF NOT EXISTS admin_sessions (
    id           TEXT PRIMARY KEY,
    admin_id     TEXT NOT NULL REFERENCES admins(id) ON DELETE CASCADE,
    token_hash   TEXT NOT NULL UNIQUE,
    csrf_token   TEXT NOT NULL,
    pending_2fa  INTEGER NOT NULL DEFAULT 0 CHECK (pending_2fa IN (0, 1)),
    ip_prefix    TEXT NOT NULL DEFAULT '',
    user_agent   TEXT NOT NULL DEFAULT '',
    created_at   INTEGER NOT NULL,
    last_seen_at INTEGER NOT NULL,
    expires_at   INTEGER NOT NULL
) STRICT;

CREATE INDEX IF NOT EXISTS idx_admin_sessions_expires ON admin_sessions(expires_at);

CREATE TABLE IF NOT EXISTS settings (
    key        TEXT PRIMARY KEY,
    value      TEXT NOT NULL,
    updated_at INTEGER NOT NULL
) STRICT;

CREATE TABLE IF NOT EXISTS spaces (
    id                    TEXT PRIMARY KEY,
    mode                  TEXT NOT NULL CHECK (mode IN ('send', 'receive', 'relay')),
    bidirectional         INTEGER NOT NULL DEFAULT 0 CHECK (bidirectional IN (0, 1)),
    receive_policy        TEXT NOT NULL DEFAULT 'multi' CHECK (receive_policy IN ('multi', 'one_time', 'permanent')),
    title                 TEXT NOT NULL DEFAULT '',
    note                  TEXT NOT NULL DEFAULT '',
    passcode_hash         TEXT,
    passcode_failures     INTEGER NOT NULL DEFAULT 0 CHECK (passcode_failures >= 0),
    passcode_locked_until INTEGER NOT NULL DEFAULT 0,
    max_total_bytes       INTEGER NOT NULL DEFAULT -1,
    max_file_bytes        INTEGER NOT NULL DEFAULT -1,
    max_files             INTEGER NOT NULL DEFAULT -1,
    max_downloads         INTEGER NOT NULL DEFAULT -1,
    used_bytes            INTEGER NOT NULL DEFAULT 0 CHECK (used_bytes >= 0),
    reserved_bytes        INTEGER NOT NULL DEFAULT 0 CHECK (reserved_bytes >= 0),
    file_count            INTEGER NOT NULL DEFAULT 0 CHECK (file_count >= 0),
    one_time_consumed     INTEGER NOT NULL DEFAULT 0 CHECK (one_time_consumed IN (0, 1)),
    status                TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'paused', 'revoked', 'expired')),
    expires_at            INTEGER,
    created_at            INTEGER NOT NULL,
    updated_at            INTEGER NOT NULL
) STRICT;

CREATE INDEX IF NOT EXISTS idx_spaces_status_expires ON spaces(status, expires_at);

CREATE TABLE IF NOT EXISTS space_tokens (
    id               TEXT PRIMARY KEY,
    space_id         TEXT NOT NULL REFERENCES spaces(id) ON DELETE CASCADE,
    token_hash       TEXT NOT NULL UNIQUE,
    token_ciphertext TEXT NOT NULL,
    prefix           TEXT NOT NULL CHECK (prefix IN ('sf_sd_', 'sf_ru_', 'sf_cu_', 'sf_cd_', 'sf_rm_')),
    role             TEXT NOT NULL CHECK (role IN ('download', 'upload', 'both')),
    revoked_at       INTEGER,
    created_at       INTEGER NOT NULL
) STRICT;

CREATE INDEX IF NOT EXISTS idx_space_tokens_space ON space_tokens(space_id);

CREATE TABLE IF NOT EXISTS guest_sessions (
    id          TEXT PRIMARY KEY,
    space_id    TEXT NOT NULL REFERENCES spaces(id) ON DELETE CASCADE,
    token_id    TEXT NOT NULL REFERENCES space_tokens(id) ON DELETE CASCADE,
    role        TEXT NOT NULL CHECK (role IN ('download', 'upload', 'both')),
    cookie_hash TEXT NOT NULL UNIQUE,
    label       TEXT NOT NULL DEFAULT '',
    created_at  INTEGER NOT NULL,
    expires_at  INTEGER NOT NULL
) STRICT;

CREATE INDEX IF NOT EXISTS idx_guest_sessions_expires ON guest_sessions(expires_at);

CREATE TABLE IF NOT EXISTS blobs (
    blob_id      TEXT PRIMARY KEY,
    storage_key  TEXT NOT NULL UNIQUE,
    size_bytes   INTEGER NOT NULL DEFAULT 0 CHECK (size_bytes >= 0),
    sha256       TEXT NOT NULL DEFAULT '',
    crc32        INTEGER NOT NULL DEFAULT 0,
    state        TEXT NOT NULL CHECK (state IN ('staged', 'verifying', 'ready', 'deleting', 'purged', 'missing')),
    ref_count    INTEGER NOT NULL DEFAULT 1 CHECK (ref_count >= 0),
    created_at   INTEGER NOT NULL,
    ready_at     INTEGER,
    delete_after INTEGER
) STRICT;

CREATE INDEX IF NOT EXISTS idx_blobs_state_delete ON blobs(state, delete_after);

CREATE TABLE IF NOT EXISTS files (
    file_id             TEXT PRIMARY KEY,
    space_id            TEXT NOT NULL REFERENCES spaces(id) ON DELETE CASCADE,
    blob_id             TEXT NOT NULL REFERENCES blobs(blob_id),
    original_name       TEXT NOT NULL,
    rel_path            TEXT NOT NULL DEFAULT '',
    canonical_key       TEXT NOT NULL,
    mime_type           TEXT NOT NULL DEFAULT 'application/octet-stream',
    declared_size       INTEGER NOT NULL DEFAULT 0 CHECK (declared_size >= 0),
    actual_bytes        INTEGER NOT NULL DEFAULT 0 CHECK (actual_bytes >= 0),
    state               TEXT NOT NULL CHECK (state IN ('uploading', 'verifying', 'ready', 'expired', 'deleted', 'failed', 'corrupted')),
    uploader_session_id TEXT NOT NULL DEFAULT '',
    uploader_name       TEXT NOT NULL DEFAULT '',
    uploader_note       TEXT NOT NULL DEFAULT '',
    download_count      INTEGER NOT NULL DEFAULT 0 CHECK (download_count >= 0),
    created_at          INTEGER NOT NULL,
    committed_at        INTEGER,
    deleted_at          INTEGER,
    updated_at          INTEGER NOT NULL
) STRICT;

CREATE INDEX IF NOT EXISTS idx_files_space_state ON files(space_id, state, deleted_at);
CREATE INDEX IF NOT EXISTS idx_files_uploader_session ON files(space_id, uploader_session_id);
CREATE INDEX IF NOT EXISTS idx_files_canonical ON files(space_id, canonical_key) WHERE state IN ('uploading', 'verifying', 'ready');

CREATE TABLE IF NOT EXISTS upload_sessions (
    upload_id           TEXT PRIMARY KEY,
    file_id             TEXT NOT NULL UNIQUE REFERENCES files(file_id) ON DELETE CASCADE,
    blob_id             TEXT NOT NULL UNIQUE REFERENCES blobs(blob_id),
    space_id            TEXT NOT NULL REFERENCES spaces(id) ON DELETE CASCADE,
    uploader_session_id TEXT NOT NULL DEFAULT '',
    staging_filename    TEXT NOT NULL UNIQUE,
    declared_size       INTEGER NOT NULL DEFAULT 0 CHECK (declared_size >= 0),
    reserved_bytes      INTEGER NOT NULL DEFAULT 0 CHECK (reserved_bytes >= 0),
    received_bytes      INTEGER NOT NULL DEFAULT 0 CHECK (received_bytes >= 0),
    sha256_state        BLOB NOT NULL,
    crc32_state         BLOB NOT NULL,
    metadata_json       TEXT NOT NULL DEFAULT '{}',
    expires_at          INTEGER NOT NULL,
    created_at          INTEGER NOT NULL,
    updated_at          INTEGER NOT NULL
) STRICT;

CREATE INDEX IF NOT EXISTS idx_upload_sessions_expires ON upload_sessions(expires_at);
CREATE INDEX IF NOT EXISTS idx_upload_sessions_space ON upload_sessions(space_id);

CREATE TABLE IF NOT EXISTS download_leases (
    lease_key  TEXT PRIMARY KEY,
    space_id   TEXT NOT NULL,
    target_id  TEXT NOT NULL,
    created_at INTEGER NOT NULL,
    expires_at INTEGER NOT NULL
) STRICT;

CREATE INDEX IF NOT EXISTS idx_download_leases_expires ON download_leases(expires_at);

CREATE TABLE IF NOT EXISTS audit_events (
    id         TEXT PRIMARY KEY,
    event_type TEXT NOT NULL,
    actor      TEXT NOT NULL,
    space_id   TEXT NOT NULL DEFAULT '',
    detail     TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL
) STRICT;

CREATE INDEX IF NOT EXISTS idx_audit_events_created ON audit_events(created_at);

CREATE TABLE IF NOT EXISTS system_locks (
    lock_name  TEXT PRIMARY KEY,
    holder_id  TEXT NOT NULL,
    expires_at INTEGER NOT NULL
) STRICT;

-- Single visibility gate for all downloadable files across Modes A, B, and C.
CREATE VIEW IF NOT EXISTS v_downloadable_files AS
SELECT
    f.file_id,
    f.space_id,
    f.blob_id,
    f.original_name,
    f.rel_path,
    f.canonical_key,
    f.mime_type,
    f.actual_bytes,
    f.uploader_session_id,
    f.uploader_name,
    f.uploader_note,
    f.download_count,
    f.created_at,
    f.committed_at,
    b.storage_key,
    b.sha256,
    b.crc32,
    b.size_bytes AS blob_size_bytes
FROM files f
JOIN blobs b ON b.blob_id = f.blob_id
WHERE f.state = 'ready'
  AND b.state = 'ready'
  AND f.deleted_at IS NULL;
