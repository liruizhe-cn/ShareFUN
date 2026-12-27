package api

import (
	"database/sql"
	"net/http"
	"strings"
	"time"

	"sharefun/internal/crypto"
	"sharefun/internal/sanitize"
	"sharefun/internal/sse"
)

func (s *Server) handleAdminBidirectionalPreview(w http.ResponseWriter, r *http.Request) {
	sess := adminFromCtx(r.Context())
	spaceID := r.PathValue("id")
	var mode string
	var bidir int
	if err := s.DB.Read.QueryRowContext(r.Context(), `SELECT mode, bidirectional FROM spaces WHERE id = ? AND owner_id = ?`, spaceID, sess.AdminID).Scan(&mode, &bidir); err != nil {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "未找到该传输空间")
		return
	}
	if mode != "relay" {
		writeError(w, http.StatusBadRequest, "NOT_RELAY", "只有中转任务支持更改共享方式")
		return
	}
	now := time.Now().Unix()
	var activeLinks, activeSessions, existingFiles int
	_ = s.DB.Read.QueryRowContext(r.Context(), `SELECT COUNT(*) FROM space_tokens WHERE space_id = ? AND revoked_at IS NULL`, spaceID).Scan(&activeLinks)
	_ = s.DB.Read.QueryRowContext(r.Context(), `SELECT COUNT(*) FROM guest_sessions WHERE space_id = ? AND MAX(expires_at, renewable_until) > ?`, spaceID, now).Scan(&activeSessions)
	_ = s.DB.Read.QueryRowContext(r.Context(), `SELECT COUNT(*) FROM files WHERE space_id = ? AND state = 'ready' AND deleted_at IS NULL AND trashed_at IS NULL`, spaceID).Scan(&existingFiles)

	targetBidir := bidir == 0
	summary := "切换到双向共享房间后，当前分离的上传/下载链接将失效，并生成新的共享链接；持新链接者可查看并下载该任务中的全部已有文件，也能上传新文件。"
	if !targetBidir {
		summary = "切换回分离上传/下载链接后，当前双向房间链接将失效，并生成新的独立上传链接与下载链接；已有文件仍保留给新下载链接。"
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"space_id":              spaceID,
		"current_bidirectional": bidir == 1,
		"target_bidirectional":  targetBidir,
		"active_links":          activeLinks,
		"active_sessions":       activeSessions,
		"existing_files":        existingFiles,
		"summary":               summary,
	})
}

func (s *Server) handleAdminPatchSpace(w http.ResponseWriter, r *http.Request) {
	sess := adminFromCtx(r.Context())
	spaceID := r.PathValue("id")

	var req struct {
		Title                *string `json:"title"`
		Note                 *string `json:"note"`
		Status               *string `json:"status"`           // active | paused | revoked
		IntakeState          *string `json:"intake_state"`     // open | paused | closed
		RetentionPolicy      *string `json:"retention_policy"` // retain | auto_purge
		PurgeAfterSec        *int64  `json:"purge_after_seconds"`
		Bidirectional        *bool   `json:"bidirectional"`
		ConfirmBidirectional *bool   `json:"confirm_bidirectional"`
		ReceivePolicy        *string `json:"receive_policy"`
		Passcode             *string `json:"passcode"` // "" clears passcode
		ExtendSeconds        *int64  `json:"extend_seconds"`
		ExpiresInSec         *int64  `json:"expires_in_seconds"` // 0 = never
		MaxTotalBytes        *int64  `json:"max_total_bytes"`
		MaxFileBytes         *int64  `json:"max_file_bytes"`
		MaxFiles             *int64  `json:"max_files"`
		MaxDownloads         *int64  `json:"max_downloads"`
		RevokeTokenID        *string `json:"revoke_token_id"`
	}
	if err := decodeJSON(r, &req, 64*1024); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_BODY", "请求格式无效")
		return
	}

	var curMode, curStatus string
	var curBidir int
	var curExp sql.NullInt64
	if err := s.DB.Read.QueryRowContext(r.Context(), `SELECT mode, status, bidirectional, expires_at FROM spaces WHERE id = ? AND owner_id = ?`, spaceID, sess.AdminID).Scan(&curMode, &curStatus, &curBidir, &curExp); err != nil {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "未找到该传输空间")
		return
	}

	if req.ReceivePolicy != nil && *req.ReceivePolicy == "permanent" && !sess.Capabilities.CanPermanentReceive {
		writeError(w, http.StatusForbidden, "CAPABILITY_DISABLED", "当前账号未开启长期收件入口权限")
		return
	}
	if sess.MaxExpirySec > 0 {
		nowCheck := time.Now().Unix()
		if req.ExpiresInSec != nil && (*req.ExpiresInSec <= 0 || *req.ExpiresInSec > sess.MaxExpirySec) {
			writeError(w, http.StatusBadRequest, "EXPIRY_EXCEEDS_LIMIT", "链接有效期超出账号允许上限")
			return
		}
		if req.ExtendSeconds != nil && *req.ExtendSeconds > 0 {
			base := nowCheck
			if curExp.Valid && curExp.Int64 > nowCheck {
				base = curExp.Int64
			}
			if base+*req.ExtendSeconds > nowCheck+sess.MaxExpirySec {
				writeError(w, http.StatusBadRequest, "EXPIRY_EXCEEDS_LIMIT", "延长后的有效期超出账号允许上限")
				return
			}
		}
	}

	var toggleToBidir *bool
	if req.Bidirectional != nil && curMode == "relay" && (*req.Bidirectional != (curBidir == 1)) {
		if req.ConfirmBidirectional == nil || !*req.ConfirmBidirectional {
			writeError(w, http.StatusConflict, "CONFIRMATION_REQUIRED", "更改共享方式会使旧链接失效，请确认后再提交")
			return
		}
		toggleToBidir = req.Bidirectional
	}

	var newPassHash *sql.NullString
	if req.Passcode != nil {
		pc := strings.TrimSpace(*req.Passcode)
		if pc == "" {
			nh := sql.NullString{Valid: false}
			newPassHash = &nh
		} else {
			h, err := crypto.HashPassword(r.Context(), pc)
			if err != nil {
				writeError(w, http.StatusServiceUnavailable, "AUTH_BUSY", "系统繁忙")
				return
			}
			nh := sql.NullString{String: h, Valid: true}
			newPassHash = &nh
		}
	}

	now := time.Now().Unix()
	type newTok struct {
		id, role, prefix, hash, ct string
	}
	var createdToks []newTok
	if toggleToBidir != nil {
		specs := []struct{ role, prefix string }{}
		if *toggleToBidir {
			specs = append(specs, struct{ role, prefix string }{"both", crypto.PrefixRelayRoom})
		} else {
			specs = append(specs,
				struct{ role, prefix string }{"upload", crypto.PrefixRelayUpload},
				struct{ role, prefix string }{"download", crypto.PrefixRelayDownload},
			)
		}
		for _, sp := range specs {
			raw, hashHex, err := crypto.NewCapabilityToken(sp.prefix)
			if err != nil {
				writeError(w, http.StatusInternalServerError, "TOKEN_ERR", "生成令牌失败")
				return
			}
			ct, err := s.KeyBox.EncryptString(raw)
			if err != nil {
				writeError(w, http.StatusInternalServerError, "TOKEN_ERR", "加密令牌失败")
				return
			}
			createdToks = append(createdToks, newTok{id: crypto.NewID(), role: sp.role, prefix: sp.prefix, hash: hashHex, ct: ct})
		}
	}

	err := s.DB.WithWriteTx(r.Context(), func(tx *sql.Tx) error {
		if req.Title != nil {
			if _, err := tx.ExecContext(r.Context(), `UPDATE spaces SET title = ?, updated_at = ? WHERE id = ?`, sanitize.CleanUTF8Field(*req.Title, 120, false), now, spaceID); err != nil {
				return err
			}
		}
		if req.Note != nil {
			if _, err := tx.ExecContext(r.Context(), `UPDATE spaces SET note = ?, updated_at = ? WHERE id = ?`, sanitize.CleanUTF8Field(*req.Note, 500, true), now, spaceID); err != nil {
				return err
			}
		}
		if req.ReceivePolicy != nil && (*req.ReceivePolicy == "multi" || *req.ReceivePolicy == "one_time" || *req.ReceivePolicy == "permanent") {
			if _, err := tx.ExecContext(r.Context(), `
				UPDATE spaces SET receive_policy = ?, one_time_consumed = 0, claimed_by_session_id = NULL, claimed_at = NULL, batch_closed_at = NULL, updated_at = ?
				WHERE id = ? AND receive_policy != ?`, *req.ReceivePolicy, now, spaceID, *req.ReceivePolicy); err != nil {
				return err
			}
			if *req.ReceivePolicy == "permanent" {
				if _, err := tx.ExecContext(r.Context(), `UPDATE spaces SET expires_at = NULL, updated_at = ? WHERE id = ?`, now, spaceID); err != nil {
					return err
				}
			}
		}
		if req.RetentionPolicy != nil && (*req.RetentionPolicy == "retain" || *req.RetentionPolicy == "auto_purge") {
			var purgeVal sql.NullInt64
			if *req.RetentionPolicy == "auto_purge" {
				if req.PurgeAfterSec != nil && *req.PurgeAfterSec > 0 {
					purgeVal = sql.NullInt64{Int64: now + *req.PurgeAfterSec, Valid: true}
				} else if curExp.Valid {
					purgeVal = sql.NullInt64{Int64: curExp.Int64 + s.Store.BlobPurgeGraceSeconds(), Valid: true}
				}
			}
			if _, err := tx.ExecContext(r.Context(), `UPDATE spaces SET retention_policy = ?, purge_at = ?, updated_at = ? WHERE id = ?`, *req.RetentionPolicy, purgeVal, now, spaceID); err != nil {
				return err
			}
		}
		if newPassHash != nil {
			if _, err := tx.ExecContext(r.Context(), `UPDATE spaces SET passcode_hash = ?, passcode_failures = 0, passcode_locked_until = 0, updated_at = ? WHERE id = ?`, *newPassHash, now, spaceID); err != nil {
				return err
			}
			if _, err := tx.ExecContext(r.Context(), `DELETE FROM guest_sessions WHERE space_id = ?`, spaceID); err != nil {
				return err
			}
		}
		if req.ExpiresInSec != nil || (req.ExtendSeconds != nil && *req.ExtendSeconds > 0) {
			var expiry sql.NullInt64
			if req.ExpiresInSec != nil {
				if *req.ExpiresInSec > 0 {
					expiry = sql.NullInt64{Int64: now + *req.ExpiresInSec, Valid: true}
				}
			} else {
				base := now
				if curExp.Valid && curExp.Int64 > now {
					base = curExp.Int64
				}
				expiry = sql.NullInt64{Int64: base + *req.ExtendSeconds, Valid: true}
			}
			// Renew a TTL-expired link only. Never revive a revoked link or reopen
			// a completed one-time collection as a side effect of changing the TTL.
			if _, err := tx.ExecContext(r.Context(), `
				UPDATE spaces SET expires_at = ?,
				  status = CASE WHEN status = 'expired' THEN 'active' ELSE status END,
				  intake_state = CASE WHEN status = 'expired' AND one_time_consumed = 0 AND batch_closed_at IS NULL THEN 'open' ELSE intake_state END,
				  updated_at = ? WHERE id = ?`, expiry, now, spaceID); err != nil {
				return err
			}
		}
		if req.MaxTotalBytes != nil {
			if _, err := tx.ExecContext(r.Context(), `UPDATE spaces SET max_total_bytes = ?, updated_at = ? WHERE id = ?`, *req.MaxTotalBytes, now, spaceID); err != nil {
				return err
			}
		}
		if req.MaxFileBytes != nil {
			if _, err := tx.ExecContext(r.Context(), `UPDATE spaces SET max_file_bytes = ?, updated_at = ? WHERE id = ?`, *req.MaxFileBytes, now, spaceID); err != nil {
				return err
			}
		}
		if req.MaxFiles != nil {
			if _, err := tx.ExecContext(r.Context(), `UPDATE spaces SET max_files = ?, updated_at = ? WHERE id = ?`, *req.MaxFiles, now, spaceID); err != nil {
				return err
			}
		}
		if req.MaxDownloads != nil {
			if _, err := tx.ExecContext(r.Context(), `UPDATE spaces SET max_downloads = ?, updated_at = ? WHERE id = ?`, *req.MaxDownloads, now, spaceID); err != nil {
				return err
			}
		}
		if req.IntakeState != nil && (*req.IntakeState == "open" || *req.IntakeState == "paused" || *req.IntakeState == "closed") {
			if _, err := tx.ExecContext(r.Context(), `UPDATE spaces SET intake_state = ?, updated_at = ? WHERE id = ?`, *req.IntakeState, now, spaceID); err != nil {
				return err
			}
		}
		if req.Status != nil && (*req.Status == "active" || *req.Status == "paused" || *req.Status == "revoked") {
			nextIntake := "open"
			if *req.Status == "paused" {
				nextIntake = "paused"
			} else if *req.Status == "revoked" {
				nextIntake = "closed"
			}
			if _, err := tx.ExecContext(r.Context(), `UPDATE spaces SET status = ?, intake_state = ?, updated_at = ? WHERE id = ?`, *req.Status, nextIntake, now, spaceID); err != nil {
				return err
			}
			if *req.Status == "revoked" {
				// Revoking access closes links ONLY; retains all owner files & keeps guest_sessions rows so guests deterministically receive 410 LINK_REVOKED!
				if _, err := tx.ExecContext(r.Context(), `UPDATE space_tokens SET revoked_at = ? WHERE space_id = ? AND revoked_at IS NULL`, now, spaceID); err != nil {
					return err
				}
			}
		}
		if req.RevokeTokenID != nil && *req.RevokeTokenID != "" {
			if _, err := tx.ExecContext(r.Context(), `UPDATE space_tokens SET revoked_at = ? WHERE id = ? AND space_id = ?`, now, *req.RevokeTokenID, spaceID); err != nil {
				return err
			}
		}
		if toggleToBidir != nil {
			bInt := 0
			if *toggleToBidir {
				bInt = 1
			}
			if _, err := tx.ExecContext(r.Context(), `UPDATE spaces SET bidirectional = ?, updated_at = ? WHERE id = ?`, bInt, now, spaceID); err != nil {
				return err
			}
			if _, err := tx.ExecContext(r.Context(), `UPDATE space_tokens SET revoked_at = ? WHERE space_id = ? AND revoked_at IS NULL`, now, spaceID); err != nil {
				return err
			}
			for _, t := range createdToks {
				if _, err := tx.ExecContext(r.Context(), `
					INSERT INTO space_tokens (id, space_id, token_hash, token_ciphertext, prefix, role, created_at)
					VALUES (?, ?, ?, ?, ?, ?, ?)`, t.id, spaceID, t.hash, t.ct, t.prefix, t.role, now); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "DB_ERR", "更新空间失败")
		return
	}

	if req.RevokeTokenID != nil && *req.RevokeTokenID != "" {
		s.Hub.PublishTokenEvent(*req.RevokeTokenID, sse.Event{Type: "token_revoked", Data: map[string]any{"space_id": spaceID, "token_id": *req.RevokeTokenID}})
	}
	if toggleToBidir != nil || newPassHash != nil {
		// Previous guest sessions are invalid. Require a fresh guest snapshot.
		s.Hub.DisconnectSpace(spaceID)
	}
	if req.Status != nil && *req.Status == "revoked" {
		s.Hub.PublishSpace(sess.AdminID, spaceID, sse.Event{Type: "revoked", Data: map[string]any{"space_id": spaceID}})
	} else {
		s.Hub.PublishSpace(sess.AdminID, spaceID, sse.Event{Type: "space_updated", Data: map[string]any{"space_id": spaceID}})
	}
	if req.Status != nil && *req.Status != curStatus {
		s.Hub.DisconnectTopic("space:"+spaceID, nil)
		s.Hub.DisconnectTopic("space-lifecycle:"+spaceID, nil)
	}
	s.auditAction(r.Context(), "SPACE_UPDATE", sess.AdminID, sess.Username, "space", spaceID, spaceID, "ok", "patched space")

	dto, err := s.loadSpaceDTOForOwner(r.Context(), r, sess.AdminID, spaceID, true, true)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "DB_ERR", "读取更新后空间失败")
		return
	}
	writeJSON(w, http.StatusOK, dto)
}

// handleAdminPatchToken pauses, resumes, or revokes a single capability token without affecting sibling links (e.g., ending Relay A upload while B keeps downloading).
func (s *Server) handleAdminPatchToken(w http.ResponseWriter, r *http.Request) {
	sess := adminFromCtx(r.Context())
	spaceID := r.PathValue("id")
	tokenID := r.PathValue("tid")

	var owned int
	if err := s.DB.Read.QueryRowContext(r.Context(), `SELECT COUNT(*) FROM spaces WHERE id = ? AND owner_id = ?`, spaceID, sess.AdminID).Scan(&owned); err != nil || owned == 0 {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "未找到对应授权链接或链接已撤销")
		return
	}

	var req struct {
		Action string `json:"action"` // "pause" | "resume" | "revoke"
	}
	if err := decodeJSON(r, &req, 4096); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_BODY", "请求格式无效")
		return
	}
	if req.Action != "pause" && req.Action != "resume" && req.Action != "revoke" {
		writeError(w, http.StatusBadRequest, "INVALID_ACTION", "无效的链接操作")
		return
	}

	now := time.Now().Unix()
	err := s.DB.WithWriteTx(r.Context(), func(tx *sql.Tx) error {
		var res sql.Result
		var qerr error
		switch req.Action {
		case "pause":
			res, qerr = tx.ExecContext(r.Context(), `UPDATE space_tokens SET paused_at = ? WHERE id = ? AND space_id = ? AND revoked_at IS NULL`, now, tokenID, spaceID)
		case "resume":
			res, qerr = tx.ExecContext(r.Context(), `UPDATE space_tokens SET paused_at = NULL WHERE id = ? AND space_id = ? AND revoked_at IS NULL`, tokenID, spaceID)
		case "revoke":
			res, qerr = tx.ExecContext(r.Context(), `UPDATE space_tokens SET revoked_at = ? WHERE id = ? AND space_id = ?`, now, tokenID, spaceID)
		}
		if qerr != nil {
			return qerr
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return sql.ErrNoRows
		}
		return nil
	})
	if isSQLiteErrNotFound(err) {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "未找到对应授权链接或链接已撤销")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "DB_ERR", "更新链接状态失败")
		return
	}

	evtType := "token_" + req.Action
	if req.Action == "revoke" {
		evtType = "token_revoked"
	} else if req.Action == "pause" {
		evtType = "token_paused"
	} else if req.Action == "resume" {
		evtType = "token_resumed"
	}
	// Reconnect after pause/resume to switch between lifecycle-only and file updates.
	s.Hub.DisconnectTopic("token:"+tokenID, &sse.Event{Type: evtType, Data: map[string]any{"space_id": spaceID, "token_id": tokenID}})
	s.Hub.PublishSpace(sess.AdminID, spaceID, sse.Event{Type: "space_updated", Data: map[string]any{"space_id": spaceID}})
	s.auditAction(r.Context(), "TOKEN_"+strings.ToUpper(req.Action), sess.AdminID, sess.Username, "token", tokenID, spaceID, "ok", "token="+tokenID)

	dto, err := s.loadSpaceDTOForOwner(r.Context(), r, sess.AdminID, spaceID, true, true)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "DB_ERR", "加载空间失败")
		return
	}
	writeJSON(w, http.StatusOK, dto)
}

// handleAdminRotateToken revokes one token and issues a fresh replacement token with the same role & prefix.
func (s *Server) handleAdminRotateToken(w http.ResponseWriter, r *http.Request) {
	sess := adminFromCtx(r.Context())
	spaceID := r.PathValue("id")
	tokenID := r.PathValue("tid")

	var role, prefix string
	if err := s.DB.Read.QueryRowContext(r.Context(), `
		SELECT t.role, t.prefix FROM space_tokens t
		JOIN spaces s ON s.id = t.space_id
		WHERE t.id = ? AND t.space_id = ? AND s.owner_id = ?`, tokenID, spaceID, sess.AdminID).Scan(&role, &prefix); err != nil {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "未找到该授权链接")
		return
	}
	raw, hashHex, err := crypto.NewCapabilityToken(prefix)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "TOKEN_ERR", "生成新链接失败")
		return
	}
	ct, err := s.KeyBox.EncryptString(raw)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "TOKEN_ERR", "加密新链接失败")
		return
	}
	newID := crypto.NewID()
	now := time.Now().Unix()

	err = s.DB.WithWriteTx(r.Context(), func(tx *sql.Tx) error {
		res, err := tx.ExecContext(r.Context(), `UPDATE space_tokens SET revoked_at = ? WHERE id = ? AND space_id = ? AND revoked_at IS NULL`, now, tokenID, spaceID)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil {
			return err
		} else if n == 0 {
			return sql.ErrNoRows
		}
		_, err = tx.ExecContext(r.Context(), `
			INSERT INTO space_tokens (id, space_id, token_hash, token_ciphertext, prefix, role, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?)`, newID, spaceID, hashHex, ct, prefix, role, now)
		return err
	})
	if isSQLiteErrNotFound(err) {
		writeError(w, http.StatusConflict, "LINK_CHANGED", "此链接已撤销或更换，请刷新后重试")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "DB_ERR", "更换链接失败")
		return
	}

	s.Hub.DisconnectTopic("token:"+tokenID, &sse.Event{Type: "token_revoked", Data: map[string]any{"space_id": spaceID, "token_id": tokenID}})
	s.Hub.PublishSpace(sess.AdminID, spaceID, sse.Event{Type: "space_updated", Data: map[string]any{"space_id": spaceID}})
	s.auditAction(r.Context(), "TOKEN_ROTATE", sess.AdminID, sess.Username, "token", newID, spaceID, "ok", "old="+tokenID+" new="+newID)

	dto, err := s.loadSpaceDTOForOwner(r.Context(), r, sess.AdminID, spaceID, true, true)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "DB_ERR", "加载空间失败")
		return
	}
	writeJSON(w, http.StatusOK, dto)
}

// handleAdminReopenSpace resets a claimed/closed one_time receive link so a new batch can be accepted.
func (s *Server) handleAdminReopenSpace(w http.ResponseWriter, r *http.Request) {
	sess := adminFromCtx(r.Context())
	spaceID := r.PathValue("id")
	now := time.Now().Unix()
	var conflict *apiErr
	err := s.DB.WithWriteTx(r.Context(), func(tx *sql.Tx) error {
		var mode, policy, status string
		var expiry sql.NullInt64
		var inFlight int
		if err := tx.QueryRowContext(r.Context(), `
			SELECT mode, receive_policy, status, expires_at,
			       (SELECT COUNT(*) FROM upload_sessions WHERE space_id = spaces.id)
			FROM spaces WHERE id = ? AND owner_id = ? AND trashed_at IS NULL`,
			spaceID, sess.AdminID).Scan(&mode, &policy, &status, &expiry, &inFlight); err != nil {
			return err
		}
		switch {
		case mode != "receive" || policy != "one_time":
			conflict = &apiErr{http.StatusBadRequest, "INVALID_POLICY", "仅一次性收件可重新开放"}
		case status != "active" || (expiry.Valid && expiry.Int64 <= now):
			conflict = &apiErr{http.StatusConflict, "LINK_INACTIVE", "请先恢复链接或延长有效期"}
		case inFlight != 0:
			conflict = &apiErr{http.StatusConflict, "BATCH_UPLOADS_IN_PROGRESS", "仍有文件正在上传，请稍后再开放下一批"}
		}
		if conflict != nil {
			return nil
		}
		// Keep the cookie and its expiry, but assign the prior browser a new
		// session identity. Its previous files and notes belong to the old batch.
		if _, err := tx.ExecContext(r.Context(), `
			UPDATE guest_sessions SET id = ? WHERE space_id = ?
			AND id = (SELECT claimed_by_session_id FROM spaces WHERE id = ?)`,
			crypto.NewID(), spaceID, spaceID); err != nil {
			return err
		}
		res, err := tx.ExecContext(r.Context(), `
			UPDATE spaces
			SET status = 'active', intake_state = 'open', one_time_consumed = 0,
			    claimed_by_session_id = NULL, claimed_at = NULL, batch_closed_at = NULL, updated_at = ?
			WHERE id = ? AND owner_id = ? AND trashed_at IS NULL`, now, spaceID, sess.AdminID)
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
		writeError(w, http.StatusInternalServerError, "DB_ERR", "重新开放失败")
		return
	}
	if conflict != nil {
		writeError(w, conflict.status, conflict.code, conflict.msg)
		return
	}
	s.Hub.PublishSpace(sess.AdminID, spaceID, sse.Event{Type: "space_updated", Data: map[string]any{"space_id": spaceID}})
	s.auditAction(r.Context(), "SPACE_REOPEN", sess.AdminID, sess.Username, "space", spaceID, spaceID, "ok", "reopened one_time intake")
	dto, err := s.loadSpaceDTOForOwner(r.Context(), r, sess.AdminID, spaceID, true, true)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "DB_ERR", "加载空间失败")
		return
	}
	writeJSON(w, http.StatusOK, dto)
}

// handleAdminDeleteSpace defaults to soft-delete (move to Trash, recoverable for 7 days); ?permanent=true permanently deletes!
