package api

import (
	"context"
	"database/sql"
	"net/http"
	"strings"
	"time"

	"sharefun/internal/crypto"
	"sharefun/internal/ratelimit"
)

func (s *Server) loadInviteByHash(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, tokHash string) (*inviteRecord, error) {
	var rec inviteRecord
	err := q.QueryRowContext(ctx, `
		SELECT i.id, i.user_id, i.purpose, i.expires_at, i.consumed_at, i.revoked_at,
		       a.username, a.role, a.status, a.totp_enabled, a.quota_bytes, a.expires_at,
		       a.can_send, a.can_receive, a.can_relay, a.can_permanent_receive
		FROM user_invites i
		JOIN admins a ON a.id = i.user_id
		WHERE i.token_hash = ?`, tokHash).Scan(
		&rec.id, &rec.userID, &rec.purpose, &rec.expiresAt, &rec.consumedAt, &rec.revokedAt,
		&rec.username, &rec.role, &rec.status, &rec.totpEnabled, &rec.quotaBytes, &rec.userExpiresAt,
		&rec.canSend, &rec.canRecv, &rec.canRelay, &rec.canPerm)
	if err != nil {
		return nil, err
	}
	return &rec, nil
}

func validateInviteState(rec *inviteRecord, now int64) *apiErr {
	if rec.consumedAt.Valid {
		return &apiErr{http.StatusGone, "INVITE_USED", "此邀请链接已使用，请直接登录或联系管理员重新发送"}
	}
	if rec.revokedAt.Valid {
		return &apiErr{http.StatusGone, "INVITE_INVALID", "此邀请链接已失效或已被替换"}
	}
	if rec.expiresAt <= now {
		return &apiErr{http.StatusGone, "INVITE_EXPIRED", "此邀请链接已过期，请联系管理员重新生成"}
	}
	if rec.status == "suspended" {
		return &apiErr{http.StatusForbidden, "USER_SUSPENDED", "此账号已被管理员停用"}
	}
	if rec.userExpiresAt.Valid && rec.userExpiresAt.Int64 <= now {
		return &apiErr{http.StatusForbidden, "USER_EXPIRED", "此账号已过有效期"}
	}
	if rec.purpose == "activate" && rec.status == "active" {
		return &apiErr{http.StatusGone, "INVITE_USED", "此账号已完成激活，请直接登录"}
	}
	if rec.purpose == "reset_password" && rec.status != "active" {
		return &apiErr{http.StatusGone, "INVITE_INVALID", "此重置链接不再有效"}
	}
	return nil
}

// handlePublicGetInvite is strictly read-only & non-consuming (safe for messenger link previews and page refreshes).
func (s *Server) handlePublicGetInvite(w http.ResponseWriter, r *http.Request) {
	ip := ratelimit.ExtractClientIP(r, s.Cfg)
	if !s.authLimiter.Allow("invite:" + ip) {
		w.Header().Set("Retry-After", "10")
		writeError(w, http.StatusTooManyRequests, "RATE_LIMITED", "请求过于频繁，请稍后再试")
		return
	}
	rawTok := strings.TrimSpace(r.PathValue("token"))
	if len(rawTok) < 16 {
		writeError(w, http.StatusNotFound, "INVITE_INVALID", "找不到这个邀请链接")
		return
	}
	rec, err := s.loadInviteByHash(r.Context(), s.DB.Read, crypto.HashToken(rawTok))
	if err != nil {
		writeError(w, http.StatusNotFound, "INVITE_INVALID", "找不到这个邀请链接，请核对网址是否完整")
		return
	}
	if aerr := validateInviteState(rec, time.Now().Unix()); aerr != nil {
		writeError(w, aerr.status, aerr.code, aerr.msg)
		return
	}

	st := s.GetSettings()
	writeJSON(w, http.StatusOK, map[string]any{
		"purpose":      rec.purpose,
		"brand_name":   st.BrandName,
		"username":     rec.username,
		"quota_bytes":  rec.quotaBytes,
		"totp_enabled": rec.totpEnabled == 1,
		"expires_at":   rec.expiresAt,
		"is_https":     ratelimit.IsRequestHTTPS(r, s.Cfg),
		"capabilities": UserCapabilities{
			CanSend:             rec.canSend == 1,
			CanReceive:          rec.canRecv == 1,
			CanRelay:            rec.canRelay == 1,
			CanPermanentReceive: rec.canPerm == 1,
		},
	})
}

// handlePublicConsumeInvite atomically consumes a one-time invite or password reset token.
func (s *Server) handlePublicConsumeInvite(w http.ResponseWriter, r *http.Request) {
	ip := ratelimit.ExtractClientIP(r, s.Cfg)
	if !s.authLimiter.Allow("invite:" + ip) {
		w.Header().Set("Retry-After", "10")
		writeError(w, http.StatusTooManyRequests, "RATE_LIMITED", "请求过于频繁，请稍后再试")
		return
	}
	if !s.checkSameOriginMutation(r) {
		writeError(w, http.StatusForbidden, "CSRF_ORIGIN", "跨站请求被拒绝")
		return
	}
	isProdHTTPS := (s.Cfg.Env == "production" && !s.Cfg.AllowInsecureHTTP) || s.Cfg.IsPublicHTTPS()
	if isProdHTTPS && !ratelimit.IsRequestHTTPS(r, s.Cfg) && !ratelimit.IsLoopbackIP(ip) {
		writeError(w, http.StatusForbidden, "HTTPS_REQUIRED", "设置密码需要通过 HTTPS 安全连接提交")
		return
	}

	rawTok := strings.TrimSpace(r.PathValue("token"))
	if len(rawTok) < 16 {
		writeError(w, http.StatusNotFound, "INVITE_INVALID", "找不到这个邀请链接")
		return
	}
	var req struct {
		Password string `json:"password"`
	}
	if err := decodeJSON(r, &req, 16*1024); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_BODY", "请求格式无效")
		return
	}
	if len(req.Password) < 8 || len(req.Password) > 128 {
		writeError(w, http.StatusBadRequest, "INVALID_PASSWORD", "密码长度需为 8-128 位")
		return
	}

	tokHash := crypto.HashToken(rawTok)
	// Pre-check before running expensive Argon2id hashing
	preRec, err := s.loadInviteByHash(r.Context(), s.DB.Read, tokHash)
	if err != nil {
		writeError(w, http.StatusNotFound, "INVITE_INVALID", "找不到这个邀请链接")
		return
	}
	if aerr := validateInviteState(preRec, time.Now().Unix()); aerr != nil {
		writeError(w, aerr.status, aerr.code, aerr.msg)
		return
	}

	pwHash, err := crypto.HashPassword(r.Context(), req.Password)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "AUTH_BUSY", "系统繁忙，请稍后重试")
		return
	}
	rawSessTok, sessTokHash, err := crypto.NewSessionToken()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "SESSION_ERR", "创建会话失败")
		return
	}
	csrfTok, _, err := crypto.NewSessionToken()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "SESSION_ERR", "创建会话失败")
		return
	}
	sessID := crypto.NewID()
	ua := r.UserAgent()
	if len(ua) > 200 {
		ua = ua[:200]
	}

	var txErr *apiErr
	var finalUserID, finalUsername, finalRole, finalPurpose string
	var requires2FA bool
	now := time.Now().Unix()

	dbErr := s.DB.WithWriteTx(r.Context(), func(tx *sql.Tx) error {
		rec, err := s.loadInviteByHash(r.Context(), tx, tokHash)
		if err != nil {
			txErr = &apiErr{http.StatusNotFound, "INVITE_INVALID", "找不到这个邀请链接"}
			return nil
		}
		if aerr := validateInviteState(rec, now); aerr != nil {
			txErr = aerr
			return nil
		}

		res, err := tx.ExecContext(r.Context(), `
			UPDATE user_invites SET consumed_at = ?
			WHERE id = ? AND consumed_at IS NULL AND revoked_at IS NULL AND expires_at > ?`,
			now, rec.id, now)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			txErr = &apiErr{http.StatusGone, "INVITE_USED", "此邀请链接已被使用"}
			return nil
		}

		// Revoke any other open invites for this user
		_, _ = tx.ExecContext(r.Context(), `
			UPDATE user_invites SET revoked_at = ?
			WHERE user_id = ? AND id != ? AND consumed_at IS NULL AND revoked_at IS NULL`,
			now, rec.userID, rec.id)

		if rec.purpose == "activate" {
			if _, err := tx.ExecContext(r.Context(), `
				UPDATE admins SET password_hash = ?, status = 'active', session_version = session_version + 1, updated_at = ?
				WHERE id = ?`, pwHash, now, rec.userID); err != nil {
				return err
			}
		} else {
			// reset_password NEVER disables or clears totp_enabled / totp_secret_enc!
			if _, err := tx.ExecContext(r.Context(), `
				UPDATE admins SET password_hash = ?, session_version = session_version + 1, updated_at = ?
				WHERE id = ?`, pwHash, now, rec.userID); err != nil {
				return err
			}
		}

		var newVer int64
		if err := tx.QueryRowContext(r.Context(), `SELECT session_version FROM admins WHERE id = ?`, rec.userID).Scan(&newVer); err != nil {
			return err
		}
		_, _ = tx.ExecContext(r.Context(), `DELETE FROM admin_sessions WHERE admin_id = ?`, rec.userID)

		requires2FA = rec.totpEnabled == 1
		pendingInt := 0
		ttl := int64(7 * 24 * 3600)
		if requires2FA {
			pendingInt = 1
			ttl = 300
		}
		if _, err := tx.ExecContext(r.Context(), `
			INSERT INTO admin_sessions (id, admin_id, token_hash, csrf_token, pending_2fa, session_version, ip_prefix, user_agent, created_at, last_seen_at, expires_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			sessID, rec.userID, sessTokHash, csrfTok, pendingInt, newVer, ip, ua, now, now, now+ttl); err != nil {
			return err
		}

		finalUserID = rec.userID
		finalUsername = rec.username
		finalRole = rec.role
		finalPurpose = rec.purpose
		return nil
	})
	if dbErr != nil {
		writeError(w, http.StatusInternalServerError, "DB_ERR", "激活账号失败")
		return
	}
	if txErr != nil {
		writeError(w, txErr.status, txErr.code, txErr.msg)
		return
	}

	s.Hub.DisconnectUser(finalUserID)
	ttl := 7 * 24 * time.Hour
	if requires2FA {
		ttl = 5 * time.Minute
	}
	s.setAdminCookie(w, r, rawSessTok, ttl)

	evtName := "USER_ACTIVATED"
	if finalPurpose == "reset_password" {
		evtName = "USER_PASSWORD_RESET_COMPLETED"
	}
	s.auditAction(r.Context(), evtName, finalUserID, finalUsername, "user", finalUserID, "", "ok", `{"requires_2fa":`+boolStr(requires2FA)+`}`)

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":           true,
		"user_id":      finalUserID,
		"username":     finalUsername,
		"role":         finalRole,
		"requires_2fa": requires2FA,
		"totp_enabled": requires2FA,
		"csrf_token":   csrfTok,
	})
}

// Revoke in the same transaction as renewal, before clearing expires_at. A member
// can be renewed between expiry and the next GC sweep without a login in between.
func revokeExpiredMemberTx(ctx context.Context, tx *sql.Tx, userID string) (bool, error) {
	now := time.Now().Unix()
	var exp sql.NullInt64
	var role string
	if err := tx.QueryRowContext(ctx, `SELECT role, expires_at FROM admins WHERE id = ?`, userID).Scan(&role, &exp); err != nil {
		return false, err
	}
	if role == "owner" || !exp.Valid || exp.Int64 > now {
		return false, nil
	}
	changed := false
	for _, step := range []struct {
		query string
		args  []any
	}{
		{`DELETE FROM admin_sessions WHERE admin_id = ?`, []any{userID}},
		{`UPDATE user_invites SET revoked_at = ? WHERE user_id = ? AND consumed_at IS NULL AND revoked_at IS NULL`, []any{now, userID}},
		{`UPDATE space_tokens SET revoked_at = ? WHERE space_id IN (SELECT id FROM spaces WHERE owner_id = ?) AND revoked_at IS NULL`, []any{now, userID}},
		{`DELETE FROM guest_sessions WHERE space_id IN (SELECT id FROM spaces WHERE owner_id = ?)`, []any{userID}},
		{`UPDATE spaces SET status = 'revoked', intake_state = 'closed', updated_at = ? WHERE owner_id = ? AND status IN ('active', 'paused')`, []any{now, userID}},
	} {
		result, err := tx.ExecContext(ctx, step.query, step.args...)
		if err != nil {
			return false, err
		}
		n, err := result.RowsAffected()
		if err != nil {
			return false, err
		}
		changed = changed || n > 0
	}
	if !changed {
		return false, nil
	}
	_, err := tx.ExecContext(ctx, `UPDATE admins SET session_version = session_version + 1, updated_at = ? WHERE id = ?`, now, userID)
	return true, err
}

func (s *Server) disconnectExpiredMember(ctx context.Context, userID string) {
	s.abortTransfersForOwner(userID)
	s.zipManifests.PurgeByOwner(userID)
	s.Hub.DisconnectUser(userID)
	// All guest event streams subscribe to their owner in addition to their space.
	s.Hub.DisconnectOwnerGuests(userID)
	s.auditAction(ctx, "USER_EXPIRED_ENFORCED", "system", "system", "user", userID, "", "ok", `{}`)
}

func (s *Server) enforceUserExpired(ctx context.Context, userID string) {
	if userID == "" {
		return
	}
	var expired bool
	err := s.DB.WithWriteTx(ctx, func(tx *sql.Tx) error {
		var err error
		expired, err = revokeExpiredMemberTx(ctx, tx, userID)
		return err
	})
	if err == nil && expired {
		s.disconnectExpiredMember(ctx, userID)
	}
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
