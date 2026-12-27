PRAGMA foreign_keys = ON;

-- ShareFUN 1.0 Additive Migration (v1 -> v2)
-- Preserves all existing spaces, tokens, files, blobs, admins, and settings without data loss.

ALTER TABLE spaces ADD COLUMN intake_state TEXT NOT NULL DEFAULT 'open' CHECK (intake_state IN ('open', 'paused', 'closed'));
ALTER TABLE spaces ADD COLUMN retention_policy TEXT NOT NULL DEFAULT 'retain' CHECK (retention_policy IN ('retain', 'auto_purge'));
ALTER TABLE spaces ADD COLUMN purge_at INTEGER;
ALTER TABLE spaces ADD COLUMN trashed_at INTEGER;
ALTER TABLE spaces ADD COLUMN claimed_by_session_id TEXT;
ALTER TABLE spaces ADD COLUMN claimed_at INTEGER;
ALTER TABLE spaces ADD COLUMN batch_closed_at INTEGER;

ALTER TABLE space_tokens ADD COLUMN paused_at INTEGER;

ALTER TABLE files ADD COLUMN trashed_at INTEGER;

ALTER TABLE upload_sessions ADD COLUMN token_id TEXT NOT NULL DEFAULT '';

ALTER TABLE guest_sessions ADD COLUMN note TEXT NOT NULL DEFAULT '';
ALTER TABLE guest_sessions ADD COLUMN renewable_until INTEGER NOT NULL DEFAULT 0;

-- Safe non-destructive backfill for pre-existing v1 rows
UPDATE spaces SET intake_state = 'closed' WHERE status = 'revoked';
UPDATE spaces SET intake_state = 'paused' WHERE status = 'paused';
UPDATE spaces SET retention_policy = 'retain', purge_at = NULL WHERE retention_policy != 'retain';
UPDATE guest_sessions SET renewable_until = MAX(expires_at, created_at + 259200) WHERE renewable_until = 0;

-- Heal any blob marked deleting that is still referenced by a live ready file
UPDATE blobs
SET state = 'ready', delete_after = NULL
WHERE state = 'deleting'
  AND blob_id IN (SELECT blob_id FROM files WHERE state = 'ready' AND deleted_at IS NULL);

-- Rebuild single visibility gate to exclude trashed files and trashed spaces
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
    b.size_bytes AS blob_size_bytes
FROM files f
JOIN blobs b ON b.blob_id = f.blob_id
JOIN spaces s ON s.id = f.space_id
WHERE f.state = 'ready'
  AND b.state = 'ready'
  AND f.deleted_at IS NULL
  AND f.trashed_at IS NULL
  AND s.trashed_at IS NULL;

CREATE INDEX IF NOT EXISTS idx_spaces_purge ON spaces(retention_policy, purge_at) WHERE purge_at IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_spaces_trashed ON spaces(trashed_at) WHERE trashed_at IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_files_trashed ON files(trashed_at) WHERE trashed_at IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_files_verifying ON files(state, updated_at) WHERE state = 'verifying';
CREATE INDEX IF NOT EXISTS idx_blobs_ready_size ON blobs(state, size_bytes);
CREATE INDEX IF NOT EXISTS idx_spaces_created_id ON spaces(created_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS idx_files_created_id ON files(created_at DESC, file_id DESC);
CREATE INDEX IF NOT EXISTS idx_spaces_one_time ON spaces(id) WHERE mode = 'receive' AND receive_policy = 'one_time';
