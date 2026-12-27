package api

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"sharefun/internal/crypto"
	"sharefun/internal/sse"
	"sharefun/internal/storage"
)

func (s *Server) handleAdminDeleteSpace(w http.ResponseWriter, r *http.Request) {
	sess := adminFromCtx(r.Context())
	spaceID := r.PathValue("id")
	permanent := r.URL.Query().Get("permanent") == "true" || r.URL.Query().Get("permanent") == "1"
	now := time.Now().Unix()
	grace := s.Store.BlobPurgeGraceSeconds()

	if !permanent {
		// Soft-delete: move to Trash, revoke external access links, preserve all blobs for restore/Undo!
		err := s.DB.WithWriteTx(r.Context(), func(tx *sql.Tx) error {
			res, err := tx.ExecContext(r.Context(), `
				UPDATE spaces SET trashed_at = ?, status = 'revoked', intake_state = 'closed', updated_at = ?
				WHERE id = ? AND owner_id = ? AND trashed_at IS NULL`, now, now, spaceID, sess.AdminID)
			if err != nil {
				return err
			}
			if n, _ := res.RowsAffected(); n == 0 {
				return sql.ErrNoRows
			}
			_, _ = tx.ExecContext(r.Context(), `UPDATE space_tokens SET revoked_at = ? WHERE space_id = ? AND revoked_at IS NULL`, now, spaceID)
			return nil
		})
		if isSQLiteErrNotFound(err) {
			writeError(w, http.StatusNotFound, "NOT_FOUND", "未找到该传输空间或已在回收站中")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "DB_ERR", "移入回收站失败")
			return
		}
		s.Hub.PublishSpace(sess.AdminID, spaceID, sse.Event{Type: "revoked", Data: map[string]any{"space_id": spaceID}})
		s.auditAction(r.Context(), "SPACE_TRASH", sess.AdminID, sess.Username, "space", spaceID, spaceID, "ok", "moved space to trash")
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "trashed": true})
		return
	}

	// Verify ownership BEFORE touching any staging files or rows
	var owned int
	if err := s.DB.Read.QueryRowContext(r.Context(), `SELECT COUNT(*) FROM spaces WHERE id = ? AND owner_id = ?`, spaceID, sess.AdminID).Scan(&owned); err != nil || owned == 0 {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "未找到该传输空间")
		return
	}

	// Permanent hard delete
	var stagingFiles []string
	var uploadIDs []string
	rows, err := s.DB.Read.QueryContext(r.Context(), `SELECT upload_id, staging_filename FROM upload_sessions WHERE space_id = ?`, spaceID)
	if err == nil {
		for rows.Next() {
			var uid, name string
			if rows.Scan(&uid, &name) == nil {
				uploadIDs = append(uploadIDs, uid)
				stagingFiles = append(stagingFiles, name)
			}
		}
		rows.Close()
	}

	err = s.DB.WithWriteTx(r.Context(), func(tx *sql.Tx) error {
		var txOwned int
		if err := tx.QueryRowContext(r.Context(), `SELECT COUNT(*) FROM spaces WHERE id = ? AND owner_id = ?`, spaceID, sess.AdminID).Scan(&txOwned); err != nil || txOwned == 0 {
			return sql.ErrNoRows
		}
		bRows, err := tx.QueryContext(r.Context(), `SELECT blob_id FROM files WHERE space_id = ? AND deleted_at IS NULL`, spaceID)
		if err != nil {
			return err
		}
		var blobIDs []string
		for bRows.Next() {
			var bid string
			if bRows.Scan(&bid) == nil {
				blobIDs = append(blobIDs, bid)
			}
		}
		bRows.Close()

		for _, bid := range blobIDs {
			_, _ = tx.ExecContext(r.Context(), `UPDATE blobs SET ref_count = MAX(0, ref_count - 1) WHERE blob_id = ?`, bid)
			_, _ = tx.ExecContext(r.Context(), `UPDATE blobs SET state = 'deleting', delete_after = ? WHERE blob_id = ? AND ref_count = 0 AND state IN ('ready', 'staged', 'verifying')`, now+grace, bid)
		}
		_, _ = tx.ExecContext(r.Context(), `DELETE FROM upload_sessions WHERE space_id = ?`, spaceID)
		_, _ = tx.ExecContext(r.Context(), `DELETE FROM guest_sessions WHERE space_id = ?`, spaceID)
		_, _ = tx.ExecContext(r.Context(), `DELETE FROM space_tokens WHERE space_id = ?`, spaceID)
		_, _ = tx.ExecContext(r.Context(), `DELETE FROM files WHERE space_id = ?`, spaceID)
		res, err := tx.ExecContext(r.Context(), `DELETE FROM spaces WHERE id = ? AND owner_id = ?`, spaceID, sess.AdminID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return sql.ErrNoRows
		}
		return nil
	})
	if isSQLiteErrNotFound(err) {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "未找到该传输空间")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "DB_ERR", "永久删除空间失败")
		return
	}

	for _, name := range stagingFiles {
		_ = os.Remove(s.Store.StagingPath(name))
	}
	for _, uid := range uploadIDs {
		s.untrackTransfer(uid)
	}
	s.Hub.PublishSpace(sess.AdminID, spaceID, sse.Event{Type: "revoked", Data: map[string]any{"space_id": spaceID}})
	s.auditAction(r.Context(), "SPACE_DELETE_PERMANENT", sess.AdminID, sess.Username, "space", spaceID, spaceID, "ok", "permanently deleted space")

	if grace == 0 {
		go s.Store.RunGC(context.Background())
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "permanent": true})
}

func (s *Server) handleAdminRestoreSpace(w http.ResponseWriter, r *http.Request) {
	sess := adminFromCtx(r.Context())
	spaceID := r.PathValue("id")
	now := time.Now().Unix()

	err := s.DB.WithWriteTx(r.Context(), func(tx *sql.Tx) error {
		res, err := tx.ExecContext(r.Context(), `
			UPDATE spaces SET trashed_at = NULL, updated_at = ?
			WHERE id = ? AND owner_id = ? AND trashed_at IS NOT NULL`, now, spaceID, sess.AdminID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return sql.ErrNoRows
		}
		_, _ = tx.ExecContext(r.Context(), `
			UPDATE spaces SET
				used_bytes = COALESCE((SELECT SUM(actual_bytes) FROM files WHERE space_id = ? AND state = 'ready' AND deleted_at IS NULL AND trashed_at IS NULL), 0),
				file_count = COALESCE((SELECT COUNT(*) FROM files WHERE space_id = ? AND state IN ('uploading','verifying','ready') AND deleted_at IS NULL AND trashed_at IS NULL), 0),
				updated_at = ?
			WHERE id = ?`, spaceID, spaceID, now, spaceID)
		return nil
	})
	if isSQLiteErrNotFound(err) {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "该任务不在回收站中")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "DB_ERR", "恢复失败")
		return
	}
	s.auditAction(r.Context(), "SPACE_RESTORE", sess.AdminID, sess.Username, "space", spaceID, spaceID, "ok", "restored space from trash")
	dto, err := s.loadSpaceDTOForOwner(r.Context(), r, sess.AdminID, spaceID, true, true)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "DB_ERR", "加载空间失败")
		return
	}
	writeJSON(w, http.StatusOK, dto)
}

func (s *Server) handleAdminRestoreFile(w http.ResponseWriter, r *http.Request) {
	sess := adminFromCtx(r.Context())
	spaceID := r.PathValue("id")
	fileID := r.PathValue("fid")
	now := time.Now().Unix()

	err := s.DB.WithWriteTx(r.Context(), func(tx *sql.Tx) error {
		var owned int
		if err := tx.QueryRowContext(r.Context(), `SELECT COUNT(*) FROM spaces WHERE id = ? AND owner_id = ?`, spaceID, sess.AdminID).Scan(&owned); err != nil || owned == 0 {
			return sql.ErrNoRows
		}
		res, err := tx.ExecContext(r.Context(), `
			UPDATE files SET trashed_at = NULL, updated_at = ?
			WHERE file_id = ? AND space_id = ? AND trashed_at IS NOT NULL AND deleted_at IS NULL`, now, fileID, spaceID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return sql.ErrNoRows
		}
		_, _ = tx.ExecContext(r.Context(), `
			UPDATE spaces SET
				used_bytes = COALESCE((SELECT SUM(actual_bytes) FROM files WHERE space_id = ? AND state = 'ready' AND deleted_at IS NULL AND trashed_at IS NULL), 0),
				file_count = COALESCE((SELECT COUNT(*) FROM files WHERE space_id = ? AND state IN ('uploading','verifying','ready') AND deleted_at IS NULL AND trashed_at IS NULL), 0),
				updated_at = ?
			WHERE id = ?`, spaceID, spaceID, now, spaceID)
		return nil
	})
	if isSQLiteErrNotFound(err) {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "该文件不在回收站中")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "DB_ERR", "恢复文件失败")
		return
	}
	s.Hub.PublishSpace(sess.AdminID, spaceID, sse.Event{Type: "space_updated", Data: map[string]any{"space_id": spaceID}})
	s.auditAction(r.Context(), "FILE_RESTORE", sess.AdminID, sess.Username, "file", fileID, spaceID, "ok", "restored file")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleAdminEmptyTrash(w http.ResponseWriter, r *http.Request) {
	sess := adminFromCtx(r.Context())
	now := time.Now().Unix()
	grace := s.Store.BlobPurgeGraceSeconds()

	var purgedFiles, purgedSpaces int
	err := s.DB.WithWriteTx(r.Context(), func(tx *sql.Tx) error {
		fRows, err := tx.QueryContext(r.Context(), `
			SELECT f.file_id, f.blob_id
			FROM files f
			JOIN spaces s ON s.id = f.space_id
			WHERE s.owner_id = ? AND f.deleted_at IS NULL AND (f.trashed_at IS NOT NULL OR s.trashed_at IS NOT NULL)`, sess.AdminID)
		if err != nil {
			return err
		}
		type tf struct{ fid, bid string }
		var list []tf
		for fRows.Next() {
			var it tf
			if fRows.Scan(&it.fid, &it.bid) == nil {
				list = append(list, it)
			}
		}
		fRows.Close()

		for _, it := range list {
			_, _ = tx.ExecContext(r.Context(), `UPDATE files SET state = 'deleted', deleted_at = ?, updated_at = ? WHERE file_id = ?`, now, now, it.fid)
			_, _ = tx.ExecContext(r.Context(), `UPDATE blobs SET ref_count = MAX(0, ref_count - 1) WHERE blob_id = ?`, it.bid)
			_, _ = tx.ExecContext(r.Context(), `UPDATE blobs SET state = 'deleting', delete_after = ? WHERE blob_id = ? AND ref_count = 0 AND state IN ('ready','staged','verifying')`, now+grace, it.bid)
			purgedFiles++
		}
		res, _ := tx.ExecContext(r.Context(), `DELETE FROM spaces WHERE owner_id = ? AND trashed_at IS NOT NULL`, sess.AdminID)
		if res != nil {
			if n, _ := res.RowsAffected(); n > 0 {
				purgedSpaces = int(n)
			}
		}
		return nil
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "DB_ERR", "清空回收站失败")
		return
	}
	s.auditAction(r.Context(), "TRASH_EMPTY", sess.AdminID, sess.Username, "trash", sess.AdminID, "", "ok", fmt.Sprintf("files=%d spaces=%d", purgedFiles, purgedSpaces))
	if grace == 0 {
		go s.Store.RunGC(context.Background())
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":            true,
		"purged_files":  purgedFiles,
		"purged_spaces": purgedSpaces,
	})
}

// handleAdminForwardSpace creates a new Mode A Send link referencing existing committed blobs with ZERO re-upload.
// Strictly enforces can_send capability, workspace ownership, and per-user logical storage quota inside one BEGIN IMMEDIATE tx.
func (s *Server) handleAdminForwardSpace(w http.ResponseWriter, r *http.Request) {
	sess := adminFromCtx(r.Context())
	if !sess.Capabilities.CanSend {
		writeError(w, http.StatusForbidden, "CAPABILITY_DISABLED", "当前账号未开启发送权限，无法创建转发链接")
		return
	}
	srcSpaceID := r.PathValue("id")

	var srcTitle string
	if err := s.DB.Read.QueryRowContext(r.Context(), `SELECT title FROM spaces WHERE id = ? AND owner_id = ? AND trashed_at IS NULL`, srcSpaceID, sess.AdminID).Scan(&srcTitle); err != nil {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "源空间不存在")
		return
	}

	type srcFile struct {
		blobID, name, relPath, canon, mime string
		size                               int64
	}
	rows, err := s.DB.Read.QueryContext(r.Context(), `
		SELECT blob_id, original_name, rel_path, canonical_key, mime_type, actual_bytes
		FROM v_downloadable_files WHERE space_id = ? AND owner_id = ?`, srcSpaceID, sess.AdminID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "DB_ERR", "读取文件失败")
		return
	}
	var files []srcFile
	var plannedBytes int64
	for rows.Next() {
		var f srcFile
		if rows.Scan(&f.blobID, &f.name, &f.relPath, &f.canon, &f.mime, &f.size) == nil {
			files = append(files, f)
			plannedBytes += f.size
		}
	}
	rows.Close()
	if len(files) == 0 {
		writeError(w, http.StatusBadRequest, "NO_FILES", "该空间内尚无可转发的已完成文件")
		return
	}

	raw, hashHex, err := crypto.NewCapabilityToken(crypto.PrefixSendDownload)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "TOKEN_ERR", "生成链接失败")
		return
	}
	ct, err := s.KeyBox.EncryptString(raw)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "TOKEN_ERR", "加密链接失败")
		return
	}

	newSpaceID := crypto.NewID()
	now := time.Now().Unix()
	st := s.GetSettings()
	effExp := st.DefaultExpirySeconds
	if sess.MaxExpirySec > 0 && (effExp <= 0 || effExp > sess.MaxExpirySec) {
		effExp = sess.MaxExpirySec
	}
	var exp sql.NullInt64
	if effExp > 0 {
		exp = sql.NullInt64{Int64: now + effExp, Valid: true}
	}
	title := srcTitle
	if title == "" {
		title = "转发文件"
	}

	var quotaExceeded bool
	err = s.DB.WithWriteTx(r.Context(), func(tx *sql.Tx) error {
		// Re-check owner quota atomically inside BEGIN IMMEDIATE tx (forwarding adds logical file rows)
		var ownerQuota int64
		if err := tx.QueryRowContext(r.Context(), `SELECT quota_bytes FROM admins WHERE id = ?`, sess.AdminID).Scan(&ownerQuota); err != nil {
			return err
		}
		if ownerQuota >= 0 {
			usage, err := storage.QueryUserUsageTx(r.Context(), tx, sess.AdminID, ownerQuota)
			if err != nil {
				return err
			}
			if !storage.FitsQuotaLimit(usage.LogicalUsedBytes, usage.ReservedBytes, plannedBytes, ownerQuota) {
				quotaExceeded = true
				return storage.ErrUserQuotaExceeded
			}
		}

		if _, err := tx.ExecContext(r.Context(), `
			INSERT INTO spaces (id, owner_id, mode, bidirectional, receive_policy, retention_policy, title, note, used_bytes, file_count, status, intake_state, expires_at, created_at, updated_at)
			VALUES (?, ?, 'send', 0, 'multi', 'retain', ?, '', 0, 0, 'active', 'open', ?, ?, ?)`,
			newSpaceID, sess.AdminID, title, exp, now, now); err != nil {
			return err
		}
		if _, err := tx.ExecContext(r.Context(), `
			INSERT INTO space_tokens (id, space_id, token_hash, token_ciphertext, prefix, role, created_at)
			VALUES (?, ?, ?, ?, ?, 'download', ?)`,
			crypto.NewID(), newSpaceID, hashHex, ct, crypto.PrefixSendDownload, now); err != nil {
			return err
		}
		var actualTotalBytes, actualCount int64
		for _, f := range files {
			res, err := tx.ExecContext(r.Context(), `UPDATE blobs SET ref_count = ref_count + 1 WHERE blob_id = ? AND state = 'ready'`, f.blobID)
			if err != nil {
				return err
			}
			if n, _ := res.RowsAffected(); n == 0 {
				continue
			}
			if _, err := tx.ExecContext(r.Context(), `
				INSERT INTO files (file_id, space_id, blob_id, original_name, rel_path, canonical_key, mime_type, declared_size, actual_bytes, state, uploader_session_id, uploader_name, created_at, committed_at, updated_at)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 'ready', ?, ?, ?, ?, ?)`,
				crypto.NewID(), newSpaceID, f.blobID, f.name, f.relPath, f.canon, f.mime, f.size, f.size, "user:"+sess.AdminID, sess.Username, now, now, now); err != nil {
				return err
			}
			actualTotalBytes += f.size
			actualCount++
		}
		if actualCount == 0 {
			return sql.ErrNoRows
		}
		_, err := tx.ExecContext(r.Context(), `UPDATE spaces SET used_bytes = ?, file_count = ?, updated_at = ? WHERE id = ?`, actualTotalBytes, actualCount, now, newSpaceID)
		return err
	})
	if quotaExceeded {
		writeError(w, http.StatusInsufficientStorage, "QUOTA_EXCEEDED_USER", "转发后将超出你的个人空间配额，请先清理空间后再试")
		return
	}
	if isSQLiteErrNotFound(err) {
		writeError(w, http.StatusConflict, "NO_FILES", "源空间的可用文件已被移除")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "DB_ERR", "创建转发链接失败")
		return
	}

	s.auditAction(r.Context(), "SPACE_FORWARD", sess.AdminID, sess.Username, "space", newSpaceID, newSpaceID, "ok", "forwarded from "+srcSpaceID)
	dto, err := s.loadSpaceDTOForOwner(r.Context(), r, sess.AdminID, newSpaceID, true, true)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "DB_ERR", "加载空间失败")
		return
	}
	writeJSON(w, http.StatusCreated, dto)
}

func (s *Server) handleAdminDeleteFile(w http.ResponseWriter, r *http.Request) {
	sess := adminFromCtx(r.Context())
	spaceID := r.PathValue("id")
	fileID := r.PathValue("fid")
	var owned int
	if err := s.DB.Read.QueryRowContext(r.Context(), `SELECT COUNT(*) FROM spaces WHERE id = ? AND owner_id = ?`, spaceID, sess.AdminID).Scan(&owned); err != nil || owned == 0 {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "文件不存在")
		return
	}
	permanent := r.URL.Query().Get("permanent") == "true" || r.URL.Query().Get("permanent") == "1"
	if err := s.deleteFileInternal(r.Context(), spaceID, fileID, permanent); err != nil {
		if isSQLiteErrNotFound(err) {
			writeError(w, http.StatusNotFound, "NOT_FOUND", "文件不存在")
			return
		}
		writeError(w, http.StatusInternalServerError, "DB_ERR", "删除文件失败")
		return
	}
	action := "FILE_TRASH"
	if permanent {
		action = "FILE_DELETE_PERMANENT"
	}
	s.auditAction(r.Context(), action, sess.AdminID, sess.Username, "file", fileID, spaceID, "ok", "file "+fileID)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "permanent": permanent, "trashed": !permanent})
}

func (s *Server) deleteFileInternal(ctx context.Context, spaceID, fileID string, permanent bool) error {
	now := time.Now().Unix()
	grace := s.Store.BlobPurgeGraceSeconds()
	var stagingName, uploadID, ownerID string
	err := s.DB.WithWriteTx(ctx, func(tx *sql.Tx) error {
		var blobID, state, uploaderSess string
		var actualBytes, reservedBytes int64
		var trashedAt sql.NullInt64
		err := tx.QueryRowContext(ctx, `
			SELECT s.owner_id, f.blob_id, f.state, f.actual_bytes, f.uploader_session_id, f.trashed_at
			FROM files f JOIN spaces s ON s.id = f.space_id
			WHERE f.file_id = ? AND f.space_id = ? AND f.deleted_at IS NULL`, fileID, spaceID).Scan(&ownerID, &blobID, &state, &actualBytes, &uploaderSess, &trashedAt)
		if err != nil {
			return err
		}

		// Retrying a normal delete must never fall through into permanent deletion.
		if !permanent && state == "ready" {
			if !trashedAt.Valid {
				if _, err := tx.ExecContext(ctx, `UPDATE files SET trashed_at = ?, updated_at = ? WHERE file_id = ?`, now, now, fileID); err != nil {
					return err
				}
				if _, err := tx.ExecContext(ctx, `UPDATE spaces SET used_bytes = MAX(0, used_bytes - ?), file_count = MAX(0, file_count - 1), updated_at = ? WHERE id = ?`, actualBytes, now, spaceID); err != nil {
					return err
				}
			}
			storage.ReleaseOneTimeClaimIfEmptyTx(ctx, tx, spaceID, uploaderSess, now)
			return nil
		}

		_ = tx.QueryRowContext(ctx, `SELECT upload_id, staging_filename, reserved_bytes FROM upload_sessions WHERE file_id = ?`, fileID).Scan(&uploadID, &stagingName, &reservedBytes)
		if _, err := tx.ExecContext(ctx, `DELETE FROM upload_sessions WHERE file_id = ?`, fileID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE files SET state = 'deleted', deleted_at = ?, updated_at = ? WHERE file_id = ?`, now, now, fileID); err != nil {
			return err
		}
		if !trashedAt.Valid {
			if state == "ready" {
				if _, err := tx.ExecContext(ctx, `UPDATE spaces SET used_bytes = MAX(0, used_bytes - ?), file_count = MAX(0, file_count - 1), updated_at = ? WHERE id = ?`, actualBytes, now, spaceID); err != nil {
					return err
				}
			} else {
				if _, err := tx.ExecContext(ctx, `UPDATE spaces SET reserved_bytes = MAX(0, reserved_bytes - ?), file_count = MAX(0, file_count - 1), updated_at = ? WHERE id = ?`, reservedBytes, now, spaceID); err != nil {
					return err
				}
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE blobs SET ref_count = MAX(0, ref_count - 1) WHERE blob_id = ?`, blobID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE blobs SET state = 'deleting', delete_after = ? WHERE blob_id = ? AND ref_count = 0`, now+grace, blobID); err != nil {
			return err
		}
		storage.ReleaseOneTimeClaimIfEmptyTx(ctx, tx, spaceID, uploaderSess, now)
		return nil
	})
	if err != nil {
		return err
	}
	if stagingName != "" {
		_ = os.Remove(s.Store.StagingPath(stagingName))
	}
	if uploadID != "" {
		s.untrackTransfer(uploadID)
	}
	s.Hub.PublishSpace(ownerID, spaceID, sse.Event{
		Type: "file_deleted",
		Data: map[string]any{"file_id": fileID, "space_id": spaceID},
	})
	return nil
}

func (s *Server) handleAdminListFiles(w http.ResponseWriter, r *http.Request) {
	sess := adminFromCtx(r.Context())
	mode := strings.TrimSpace(r.URL.Query().Get("mode"))
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	trashedOnly := r.URL.Query().Get("trashed") == "1"
	limit := parseLimit(r.URL.Query().Get("limit"), 100, 300)
	curTS, curID, hasCursor := parseCursor(r.URL.Query().Get("cursor"))

	query := `
		SELECT f.file_id, f.space_id, s.mode, s.title, f.original_name, f.rel_path, f.mime_type,
		       f.declared_size, f.actual_bytes, COALESCE(u.received_bytes, f.actual_bytes), f.state,
		       b.sha256, f.uploader_name, f.uploader_note, f.download_count, f.created_at, f.committed_at, f.trashed_at
		FROM files f
		JOIN spaces s ON s.id = f.space_id
		JOIN blobs b ON b.blob_id = f.blob_id
		LEFT JOIN upload_sessions u ON u.file_id = f.file_id
		WHERE s.owner_id = ? AND f.deleted_at IS NULL AND (f.state IN ('uploading', 'verifying') OR (f.state='ready' AND b.state='ready'))`
	args := []any{sess.AdminID}
	if trashedOnly && r.URL.Query().Get("standalone") == "1" {
		// A trashed space is shown as a single item. Its files return with it.
		query += ` AND f.trashed_at IS NOT NULL AND s.trashed_at IS NULL`
	} else if trashedOnly {
		query += ` AND (f.trashed_at IS NOT NULL OR s.trashed_at IS NOT NULL)`
	} else {
		query += ` AND f.trashed_at IS NULL AND s.trashed_at IS NULL`
	}
	if mode != "" && mode != "all" {
		query += ` AND s.mode = ?`
		args = append(args, mode)
	}
	if q != "" {
		like := "%" + q + "%"
		query += ` AND (f.original_name LIKE ? OR s.title LIKE ? OR f.uploader_name LIKE ?)`
		args = append(args, like, like, like)
	}
	if hasCursor {
		query += ` AND (f.created_at < ? OR (f.created_at = ? AND f.file_id < ?))`
		args = append(args, curTS, curTS, curID)
	}
	query += ` ORDER BY f.created_at DESC, f.file_id DESC LIMIT ?`
	args = append(args, limit+1)

	rows, err := s.DB.Read.QueryContext(r.Context(), query, args...)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "DB_ERR", "查询文件失败")
		return
	}
	defer rows.Close()

	files := make([]FileDTO, 0)
	for rows.Next() {
		var f FileDTO
		var committed, trashed sql.NullInt64
		if rows.Scan(&f.FileID, &f.SpaceID, &f.SpaceMode, &f.SpaceTitle, &f.Name, &f.RelPath, &f.MimeType,
			&f.DeclaredSize, &f.Size, &f.UploadedBytes, &f.State, &f.SHA256, &f.UploaderName, &f.UploaderNote,
			&f.DownloadCount, &f.CreatedAt, &committed, &trashed) == nil {
			if committed.Valid {
				v := committed.Int64
				f.CommittedAt = &v
			}
			if trashed.Valid {
				v := trashed.Int64
				f.TrashedAt = &v
			}
			files = append(files, f)
		} else {
			writeError(w, http.StatusInternalServerError, "DB_ERR", "无法读取文件列表")
			return
		}
	}
	if rows.Err() != nil {
		writeError(w, http.StatusInternalServerError, "DB_ERR", "文件列表读取中断，请重试")
		return
	}
	hasMore := false
	if len(files) > limit {
		hasMore = true
		files = files[:limit]
	}
	var nextCursor string
	if hasMore && len(files) > 0 {
		last := files[len(files)-1]
		nextCursor = fmt.Sprintf("%d:%s", last.CreatedAt, last.FileID)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"files":       files,
		"next_cursor": nextCursor,
		"has_more":    hasMore,
	})
}
