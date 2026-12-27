PRAGMA foreign_keys = ON;

-- ShareFUN 1.1 Additive Migration (v2 -> v3)
-- Strictly additive: preserves all existing admins, sessions, spaces, tokens, files, blobs, and settings.
-- Requires db.go preflightV3 to have verified <= 1 existing admin row (or 0 spaces when 0 admins) before execution.

-- 1. Extend admins into unified owner/member account table
ALTER TABLE admins ADD COLUMN role TEXT NOT NULL DEFAULT 'member' CHECK (role IN ('owner', 'member'));
ALTER TABLE admins ADD COLUMN status TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'pending', 'suspended'));
ALTER TABLE admins ADD COLUMN normalized_username TEXT NOT NULL DEFAULT '';
ALTER TABLE admins ADD COLUMN can_send INTEGER NOT NULL DEFAULT 1 CHECK (can_send IN (0, 1));
ALTER TABLE admins ADD COLUMN can_receive INTEGER NOT NULL DEFAULT 1 CHECK (can_receive IN (0, 1));
ALTER TABLE admins ADD COLUMN can_relay INTEGER NOT NULL DEFAULT 1 CHECK (can_relay IN (0, 1));
ALTER TABLE admins ADD COLUMN can_permanent_receive INTEGER NOT NULL DEFAULT 0 CHECK (can_permanent_receive IN (0, 1));
ALTER TABLE admins ADD COLUMN quota_bytes INTEGER NOT NULL DEFAULT 21474836480 CHECK (quota_bytes >= -1);
ALTER TABLE admins ADD COLUMN max_file_bytes INTEGER NOT NULL DEFAULT -1 CHECK (max_file_bytes >= -1);
ALTER TABLE admins ADD COLUMN max_expiry_seconds INTEGER NOT NULL DEFAULT -1 CHECK (max_expiry_seconds >= -1);
ALTER TABLE admins ADD COLUMN expires_at INTEGER;
ALTER TABLE admins ADD COLUMN session_version INTEGER NOT NULL DEFAULT 1 CHECK (session_version >= 1);
ALTER TABLE admins ADD COLUMN suspended_at INTEGER;
ALTER TABLE admins ADD COLUMN created_by TEXT REFERENCES admins(id) ON DELETE SET NULL;

-- Backfill pre-existing single v2 admin as full-capability owner with unlimited (-1) personal quota
UPDATE admins
SET role = 'owner',
    status = 'active',
    normalized_username = LOWER(TRIM(username)),
    can_send = 1,
    can_receive = 1,
    can_relay = 1,
    can_permanent_receive = 1,
    quota_bytes = -1,
    max_file_bytes = -1,
    max_expiry_seconds = -1,
    session_version = 1
WHERE normalized_username = '';

CREATE UNIQUE INDEX IF NOT EXISTS idx_admins_norm_user ON admins(normalized_username);
CREATE INDEX IF NOT EXISTS idx_admins_role_status ON admins(role, status);
CREATE INDEX IF NOT EXISTS idx_admins_expires ON admins(expires_at) WHERE expires_at IS NOT NULL;

-- 2. Bind admin_sessions to admins.session_version for fail-closed invalidation
ALTER TABLE admin_sessions ADD COLUMN session_version INTEGER NOT NULL DEFAULT 1 CHECK (session_version >= 1);
CREATE INDEX IF NOT EXISTS idx_admin_sessions_admin ON admin_sessions(admin_id);

-- 3. One-time workspace user invitations & password reset tokens (digest-only; never stores plaintext)
CREATE TABLE IF NOT EXISTS user_invites (
    id          TEXT PRIMARY KEY,
    user_id     TEXT NOT NULL REFERENCES admins(id) ON DELETE CASCADE,
    purpose     TEXT NOT NULL CHECK (purpose IN ('activate', 'reset_password')),
    token_hash  TEXT NOT NULL UNIQUE,
    expires_at  INTEGER NOT NULL,
    consumed_at INTEGER,
    revoked_at  INTEGER,
    created_by  TEXT REFERENCES admins(id) ON DELETE SET NULL,
    created_at  INTEGER NOT NULL
) STRICT;

CREATE INDEX IF NOT EXISTS idx_user_invites_user ON user_invites(user_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_user_invites_active ON user_invites(user_id, purpose)
    WHERE consumed_at IS NULL AND revoked_at IS NULL;
CREATE INDEX IF NOT EXISTS idx_user_invites_expires ON user_invites(expires_at);

-- 4. Partition spaces by owner_id + backfill single existing owner + enforce NOT NULL via triggers
ALTER TABLE spaces ADD COLUMN owner_id TEXT REFERENCES admins(id);

UPDATE spaces
SET owner_id = (SELECT id FROM admins ORDER BY created_at ASC, id ASC LIMIT 1)
WHERE owner_id IS NULL;

CREATE TRIGGER IF NOT EXISTS trg_spaces_owner_not_null_ins
BEFORE INSERT ON spaces
WHEN NEW.owner_id IS NULL OR NEW.owner_id = ''
BEGIN
    SELECT RAISE(ABORT, 'NOT NULL constraint failed: spaces.owner_id');
END;

CREATE TRIGGER IF NOT EXISTS trg_spaces_owner_not_null_upd
BEFORE UPDATE OF owner_id ON spaces
WHEN NEW.owner_id IS NULL OR NEW.owner_id = ''
BEGIN
    SELECT RAISE(ABORT, 'NOT NULL constraint failed: spaces.owner_id');
END;

CREATE INDEX IF NOT EXISTS idx_spaces_owner_created ON spaces(owner_id, created_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS idx_spaces_owner_status ON spaces(owner_id, status, trashed_at);
CREATE INDEX IF NOT EXISTS idx_files_quota ON files(space_id, state, deleted_at, actual_bytes);

-- 5. Structured audit_events extensions (backward-compatible with existing INSERTs)
ALTER TABLE audit_events ADD COLUMN actor_id TEXT NOT NULL DEFAULT '';
ALTER TABLE audit_events ADD COLUMN target_type TEXT NOT NULL DEFAULT '';
ALTER TABLE audit_events ADD COLUMN target_id TEXT NOT NULL DEFAULT '';
ALTER TABLE audit_events ADD COLUMN outcome TEXT NOT NULL DEFAULT 'ok' CHECK (outcome IN ('ok', 'denied', 'failed'));

CREATE INDEX IF NOT EXISTS idx_audit_events_target ON audit_events(target_type, target_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_audit_events_actor ON audit_events(actor_id, created_at DESC);

-- 6. Rebuild v_downloadable_files to include owner_id and enforce active non-expired owner defense-in-depth
DROP VIEW IF EXISTS v_downloadable_files;
CREATE VIEW v_downloadable_files AS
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
    b.size_bytes AS blob_size_bytes,
    s.owner_id
FROM files f
JOIN blobs b ON b.blob_id = f.blob_id
JOIN spaces s ON s.id = f.space_id
JOIN admins a ON a.id = s.owner_id
WHERE f.state = 'ready'
  AND b.state = 'ready'
  AND f.deleted_at IS NULL
  AND f.trashed_at IS NULL
  AND s.trashed_at IS NULL
  AND a.status = 'active'
  AND (a.expires_at IS NULL OR a.expires_at > CAST(strftime('%s', 'now') AS INTEGER));
