package api

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"time"

	"sharefun/internal/crypto"
)

func (s *Server) handleAdminUserImpact(w http.ResponseWriter, r *http.Request) {
	targetID := r.PathValue("id")
	var username string
	var quotaBytes, sessVer int64
	if err := s.DB.Read.QueryRowContext(r.Context(), `SELECT username, quota_bytes, session_version FROM admins WHERE id = ?`, targetID).Scan(&username, &quotaBytes, &sessVer); err != nil {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "未找到该成员账号")
		return
	}
	now := time.Now().Unix()
	usage, _ := s.Store.GetUserUsage(r.Context(), targetID, quotaBytes)

	var activeUploadSessions, activeSessions, pendingInvites int
	_ = s.DB.Read.QueryRowContext(r.Context(), `SELECT COUNT(*) FROM upload_sessions u JOIN spaces s ON s.id = u.space_id WHERE s.owner_id = ?`, targetID).Scan(&activeUploadSessions)
	_ = s.DB.Read.QueryRowContext(r.Context(), `SELECT COUNT(*) FROM admin_sessions WHERE admin_id = ? AND pending_2fa = 0 AND session_version = ? AND expires_at > ?`, targetID, sessVer, now).Scan(&activeSessions)
	_ = s.DB.Read.QueryRowContext(r.Context(), `SELECT COUNT(*) FROM user_invites WHERE user_id = ? AND consumed_at IS NULL AND revoked_at IS NULL AND expires_at > ?`, targetID, now).Scan(&pendingInvites)

	writeJSON(w, http.StatusOK, map[string]any{
		"user_id":                targetID,
		"username":               username,
		"active_transfers":       len(s.listTransfersForOwner(targetID)),
		"active_upload_sessions": activeUploadSessions,
		"active_links":           usage.ActiveLinkCount,
		"active_spaces":          usage.ActiveSpaceCount,
		"active_sessions":        activeSessions,
		"pending_invites":        pendingInvites,
		"logical_used_bytes":     usage.LogicalUsedBytes,
		"reserved_bytes":         usage.ReservedBytes,
		"file_count":             usage.FileCount,
	})
}

func (s *Server) handleAdminSuspendUser(w http.ResponseWriter, r *http.Request) {
	owner := adminFromCtx(r.Context())
	targetID := r.PathValue("id")

	var role, status string
	if err := s.DB.Read.QueryRowContext(r.Context(), `SELECT role, status FROM admins WHERE id = ?`, targetID).Scan(&role, &status); err != nil {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "未找到该成员账号")
		return
	}
	if role == "owner" || targetID == owner.AdminID {
		writeError(w, http.StatusBadRequest, "OWNER_PROTECTED", "不能停用工作台主人账号")
		return
	}

	alreadySuspended := status == "suspended"
	now := time.Now().Unix()
	var revokedSessions, revokedLinks int64
	var affectedSpaceIDs []string

	err := s.DB.WithWriteTx(r.Context(), func(tx *sql.Tx) error {
		sRows, err := tx.QueryContext(r.Context(), `SELECT id FROM spaces WHERE owner_id = ?`, targetID)
		if err == nil {
			for sRows.Next() {
				var sid string
				if sRows.Scan(&sid) == nil {
					affectedSpaceIDs = append(affectedSpaceIDs, sid)
				}
			}
			sRows.Close()
		}

		if _, err := tx.ExecContext(r.Context(), `
			UPDATE admins
			SET status = 'suspended', suspended_at = COALESCE(suspended_at, ?),
			    session_version = session_version + 1, updated_at = ?
			WHERE id = ?`, now, now, targetID); err != nil {
			return err
		}
		if res, err := tx.ExecContext(r.Context(), `DELETE FROM admin_sessions WHERE admin_id = ?`, targetID); err == nil {
			revokedSessions, _ = res.RowsAffected()
		}
		_, _ = tx.ExecContext(r.Context(), `UPDATE user_invites SET revoked_at = ? WHERE user_id = ? AND consumed_at IS NULL AND revoked_at IS NULL`, now, targetID)
		if res, err := tx.ExecContext(r.Context(), `
			UPDATE space_tokens SET revoked_at = ?
			WHERE space_id IN (SELECT id FROM spaces WHERE owner_id = ?) AND revoked_at IS NULL`, now, targetID); err == nil {
			revokedLinks, _ = res.RowsAffected()
		}
		_, _ = tx.ExecContext(r.Context(), `DELETE FROM guest_sessions WHERE space_id IN (SELECT id FROM spaces WHERE owner_id = ?)`, targetID)
		_, _ = tx.ExecContext(r.Context(), `
			UPDATE spaces SET status = 'revoked', intake_state = 'closed', updated_at = ?
			WHERE owner_id = ? AND status IN ('active', 'paused')`, now, targetID)
		return nil
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "DB_ERR", "停用成员账号失败")
		return
	}

	aborted := s.abortTransfersForOwner(targetID)
	s.zipManifests.PurgeByOwner(targetID)
	s.Hub.DisconnectUser(targetID)
	s.Hub.DisconnectOwnerGuests(targetID)
	for _, sid := range affectedSpaceIDs {
		s.Hub.DisconnectSpace(sid)
	}

	detail, _ := json.Marshal(map[string]any{
		"revoked_sessions": revokedSessions,
		"revoked_links":    revokedLinks,
		"aborted":          aborted,
	})
	s.auditAction(r.Context(), "USER_SUSPENDED", owner.AdminID, owner.Username, "user", targetID, "", "ok", string(detail))
	userDTO, _ := s.loadUserDTO(r.Context(), targetID)
	writeJSON(w, http.StatusOK, map[string]any{
		"user":              userDTO,
		"already_suspended": alreadySuspended,
		"revoked_sessions":  revokedSessions,
		"revoked_links":     revokedLinks,
		"aborted_transfers": aborted,
	})
}

func (s *Server) handleAdminActivateUser(w http.ResponseWriter, r *http.Request) {
	owner := adminFromCtx(r.Context())
	targetID := r.PathValue("id")

	var pwHash, status string
	var curExp sql.NullInt64
	if err := s.DB.Read.QueryRowContext(r.Context(), `SELECT password_hash, status, expires_at FROM admins WHERE id = ?`, targetID).Scan(&pwHash, &status, &curExp); err != nil {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "未找到该成员账号")
		return
	}

	var req struct {
		ExpiresAt        *int64 `json:"expires_at"`
		ClearExpiresAt   bool   `json:"clear_expires_at"`
		InviteTTLSeconds *int64 `json:"invite_ttl_seconds"`
	}
	if r.ContentLength > 0 {
		_ = decodeJSON(r, &req, 16*1024)
	}

	now := time.Now().Unix()
	nextExp := curExp
	if req.ClearExpiresAt {
		nextExp = sql.NullInt64{Valid: false}
	} else if req.ExpiresAt != nil {
		if *req.ExpiresAt <= 0 {
			nextExp = sql.NullInt64{Valid: false}
		} else {
			nextExp = sql.NullInt64{Int64: *req.ExpiresAt, Valid: true}
		}
	}
	if nextExp.Valid && nextExp.Int64 <= now {
		writeError(w, http.StatusBadRequest, "USER_EXPIRED", "账号已过有效期，请先延长或取消有效期后再恢复")
		return
	}

	needsInvite := pwHash == "" || pwHash == "!pending"
	var invDTO *InviteDTO
	var rawTok, tokHash, inviteID string
	var inviteExp int64
	if needsInvite {
		var err error
		rawTok, tokHash, err = crypto.NewCapabilityToken(crypto.PrefixUserActivate)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "TOKEN_ERR", "生成邀请链接失败")
			return
		}
		inviteID = crypto.NewID()
		inviteExp = now + clampInviteTTL(req.InviteTTLSeconds)
	}

	// NOTE: Re-enabling a suspended user NEVER auto-revives previously revoked share links!
	var expired bool
	err := s.DB.WithWriteTx(r.Context(), func(tx *sql.Tx) error {
		var err error
		expired, err = revokeExpiredMemberTx(r.Context(), tx, targetID)
		if err != nil {
			return err
		}
		nextStatus := "active"
		if needsInvite {
			nextStatus = "pending"
		}
		if _, err := tx.ExecContext(r.Context(), `
			UPDATE admins SET status = ?, suspended_at = NULL, expires_at = ?, updated_at = ? WHERE id = ?`,
			nextStatus, nextExp, now, targetID); err != nil {
			return err
		}
		if needsInvite {
			_, _ = tx.ExecContext(r.Context(), `UPDATE user_invites SET revoked_at = ? WHERE user_id = ? AND consumed_at IS NULL AND revoked_at IS NULL`, now, targetID)
			_, err := tx.ExecContext(r.Context(), `
				INSERT INTO user_invites (id, user_id, purpose, token_hash, expires_at, created_by, created_at)
				VALUES (?, ?, 'activate', ?, ?, ?, ?)`,
				inviteID, targetID, tokHash, inviteExp, owner.AdminID, now)
			return err
		}
		return nil
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "DB_ERR", "恢复成员账号失败")
		return
	}
	if expired {
		s.disconnectExpiredMember(r.Context(), targetID)
	}
	if needsInvite {
		p := "/invite/" + rawTok
		invDTO = &InviteDTO{
			ID:        inviteID,
			Purpose:   "activate",
			Token:     rawTok,
			Path:      p,
			URL:       s.basePublicURL(r) + p,
			ExpiresAt: inviteExp,
		}
	}

	s.auditAction(r.Context(), "USER_ACTIVATED_BY_OWNER", owner.AdminID, owner.Username, "user", targetID, "", "ok", `{}`)
	userDTO, _ := s.loadUserDTO(r.Context(), targetID)
	writeJSON(w, http.StatusOK, map[string]any{
		"user":   userDTO,
		"invite": invDTO,
	})
}

func (s *Server) handleAdminReissueInvite(w http.ResponseWriter, r *http.Request) {
	owner := adminFromCtx(r.Context())
	targetID := r.PathValue("id")

	var status string
	var exp sql.NullInt64
	if err := s.DB.Read.QueryRowContext(r.Context(), `SELECT status, expires_at FROM admins WHERE id = ?`, targetID).Scan(&status, &exp); err != nil {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "未找到该成员账号")
		return
	}
	now := time.Now().Unix()
	if status == "suspended" {
		writeError(w, http.StatusForbidden, "USER_SUSPENDED", "账号已停用，请先恢复后再发送邀请")
		return
	}
	if exp.Valid && exp.Int64 <= now {
		writeError(w, http.StatusForbidden, "USER_EXPIRED", "账号已过期，请先延长有效期")
		return
	}
	if status != "pending" {
		writeError(w, http.StatusConflict, "USER_ALREADY_ACTIVE", "该账号已激活，如需重设密码请使用重置登录")
		return
	}

	var req struct {
		InviteTTLSeconds *int64 `json:"invite_ttl_seconds"`
	}
	if r.ContentLength > 0 {
		_ = decodeJSON(r, &req, 4096)
	}

	rawTok, tokHash, err := crypto.NewCapabilityToken(crypto.PrefixUserActivate)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "TOKEN_ERR", "生成邀请链接失败")
		return
	}
	inviteID := crypto.NewID()
	inviteExp := now + clampInviteTTL(req.InviteTTLSeconds)

	err = s.DB.WithWriteTx(r.Context(), func(tx *sql.Tx) error {
		_, _ = tx.ExecContext(r.Context(), `UPDATE user_invites SET revoked_at = ? WHERE user_id = ? AND consumed_at IS NULL AND revoked_at IS NULL`, now, targetID)
		_, err := tx.ExecContext(r.Context(), `
			INSERT INTO user_invites (id, user_id, purpose, token_hash, expires_at, created_by, created_at)
			VALUES (?, ?, 'activate', ?, ?, ?, ?)`,
			inviteID, targetID, tokHash, inviteExp, owner.AdminID, now)
		return err
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "DB_ERR", "重新生成邀请失败")
		return
	}

	s.auditAction(r.Context(), "USER_INVITE_REISSUED", owner.AdminID, owner.Username, "invite", inviteID, "", "ok", `{"purpose":"activate"}`)
	p := "/invite/" + rawTok
	writeJSON(w, http.StatusCreated, map[string]any{
		"invite": InviteDTO{
			ID:        inviteID,
			Purpose:   "activate",
			Token:     rawTok,
			Path:      p,
			URL:       s.basePublicURL(r) + p,
			ExpiresAt: inviteExp,
		},
	})
}

func (s *Server) handleAdminResetUserLogin(w http.ResponseWriter, r *http.Request) {
	owner := adminFromCtx(r.Context())
	targetID := r.PathValue("id")

	var role, status string
	var totp int
	var exp sql.NullInt64
	if err := s.DB.Read.QueryRowContext(r.Context(), `SELECT role, status, totp_enabled, expires_at FROM admins WHERE id = ?`, targetID).Scan(&role, &status, &totp, &exp); err != nil {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "未找到该成员账号")
		return
	}
	now := time.Now().Unix()
	if role == "owner" {
		writeError(w, http.StatusBadRequest, "OWNER_PROTECTED", "主人账号请通过服务器命令行 reset-password 重置")
		return
	}
	if status == "pending" {
		writeError(w, http.StatusConflict, "USER_NOT_ACTIVATED", "账号尚未激活，请直接重新生成邀请链接")
		return
	}
	if status == "suspended" {
		writeError(w, http.StatusForbidden, "USER_SUSPENDED", "账号已停用，请先恢复账号")
		return
	}
	if exp.Valid && exp.Int64 <= now {
		writeError(w, http.StatusForbidden, "USER_EXPIRED", "账号已过期，请先延长有效期")
		return
	}

	var req struct {
		InviteTTLSeconds *int64 `json:"invite_ttl_seconds"`
	}
	if r.ContentLength > 0 {
		_ = decodeJSON(r, &req, 4096)
	}

	rawTok, tokHash, err := crypto.NewCapabilityToken(crypto.PrefixUserReset)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "TOKEN_ERR", "生成重置链接失败")
		return
	}
	inviteID := crypto.NewID()
	inviteExp := now + clampInviteTTL(req.InviteTTLSeconds)

	var revokedSessions int64
	err = s.DB.WithWriteTx(r.Context(), func(tx *sql.Tx) error {
		// Preserves totp_enabled & totp_secret_enc!
		if _, err := tx.ExecContext(r.Context(), `UPDATE admins SET session_version = session_version + 1, updated_at = ? WHERE id = ?`, now, targetID); err != nil {
			return err
		}
		if res, err := tx.ExecContext(r.Context(), `DELETE FROM admin_sessions WHERE admin_id = ?`, targetID); err == nil {
			revokedSessions, _ = res.RowsAffected()
		}
		_, _ = tx.ExecContext(r.Context(), `UPDATE user_invites SET revoked_at = ? WHERE user_id = ? AND consumed_at IS NULL AND revoked_at IS NULL`, now, targetID)
		_, err := tx.ExecContext(r.Context(), `
			INSERT INTO user_invites (id, user_id, purpose, token_hash, expires_at, created_by, created_at)
			VALUES (?, ?, 'reset_password', ?, ?, ?, ?)`,
			inviteID, targetID, tokHash, inviteExp, owner.AdminID, now)
		return err
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "DB_ERR", "生成重置链接失败")
		return
	}

	s.Hub.DisconnectUser(targetID)
	s.auditAction(r.Context(), "USER_RESET_LOGIN_ISSUED", owner.AdminID, owner.Username, "invite", inviteID, "", "ok", `{"purpose":"reset_password"}`)
	p := "/invite/" + rawTok
	writeJSON(w, http.StatusCreated, map[string]any{
		"invite": InviteDTO{
			ID:        inviteID,
			Purpose:   "reset_password",
			Token:     rawTok,
			Path:      p,
			URL:       s.basePublicURL(r) + p,
			ExpiresAt: inviteExp,
		},
		"revoked_sessions": revokedSessions,
		"totp_enabled":     totp == 1,
	})
}

func (s *Server) handleAdminRevokeUserSessions(w http.ResponseWriter, r *http.Request) {
	owner := adminFromCtx(r.Context())
	targetID := r.PathValue("id")

	var exists int
	if err := s.DB.Read.QueryRowContext(r.Context(), `SELECT COUNT(*) FROM admins WHERE id = ?`, targetID).Scan(&exists); err != nil || exists == 0 {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "未找到该成员账号")
		return
	}

	now := time.Now().Unix()
	var revoked int64
	err := s.DB.WithWriteTx(r.Context(), func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(r.Context(), `UPDATE admins SET session_version = session_version + 1, updated_at = ? WHERE id = ?`, now, targetID); err != nil {
			return err
		}
		res, err := tx.ExecContext(r.Context(), `DELETE FROM admin_sessions WHERE admin_id = ?`, targetID)
		if err != nil {
			return err
		}
		revoked, _ = res.RowsAffected()
		return nil
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "DB_ERR", "撤销登录状态失败")
		return
	}

	s.Hub.DisconnectUser(targetID)
	if targetID == owner.AdminID {
		s.setAdminCookie(w, r, "", -1)
	}
	s.auditAction(r.Context(), "USER_SESSIONS_REVOKED_BY_OWNER", owner.AdminID, owner.Username, "user", targetID, "", "ok", `{}`)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "revoked_sessions": revoked})
}

type inviteRecord struct {
	id, userID, purpose, username, role, status string
	expiresAt                                   int64
	consumedAt, revokedAt, userExpiresAt        sql.NullInt64
	totpEnabled, canSend, canRecv, canRelay     int
	canPerm                                     int
	quotaBytes                                  int64
}
