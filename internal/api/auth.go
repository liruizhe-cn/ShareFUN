package api

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"sharefun/internal/crypto"
	"sharefun/internal/ratelimit"
	"sharefun/internal/sanitize"
	"sharefun/internal/storage"
)

type adminCtxKey string

const ctxAdminSessionKey adminCtxKey = "sharefun_admin_session"

type UserCapabilities struct {
	CanSend             bool `json:"can_send"`
	CanReceive          bool `json:"can_receive"`
	CanRelay            bool `json:"can_relay"`
	CanPermanentReceive bool `json:"can_permanent_receive"`
}

type AdminSession struct {
	SessionID      string
	AdminID        string
	Username       string
	Role           string // "owner" | "member"
	Status         string // "active" | "pending" | "suspended"
	SessionVersion int64
	CSRFToken      string
	TOTPEnable     bool
	Capabilities   UserCapabilities
	QuotaBytes     int64
	MaxFileBytes   int64
	MaxExpirySec   int64
	ExpiresAt      *int64
}

func (s *AdminSession) IsOwner() bool {
	return s != nil && s.Role == "owner"
}

func (s *Server) handleSetupStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"setup_required":       !s.setupDone.Load(),
		"requires_setup_token": true,
		"is_https":             ratelimit.IsRequestHTTPS(r, s.Cfg),
	})
}

func (s *Server) handleSetupInit(w http.ResponseWriter, r *http.Request) {
	s.setupMu.Lock()
	defer s.setupMu.Unlock()

	if s.setupDone.Load() {
		writeError(w, http.StatusGone, "SETUP_COMPLETED", "管理员账号已完成初始化")
		return
	}

	var req struct {
		Username   string `json:"username"`
		Password   string `json:"password"`
		SetupToken string `json:"setup_token"`
	}
	if err := decodeJSON(r, &req, 64*1024); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_BODY", "请求格式无效")
		return
	}

	ip := ratelimit.ExtractClientIP(r, s.Cfg)
	if !s.authLimiter.Allow("setup:" + ip) {
		w.Header().Set("Retry-After", "10")
		writeError(w, http.StatusTooManyRequests, "RATE_LIMITED", "请求过于频繁，请稍后再试")
		return
	}
	{
		if s.bootstrapToken == "" || subtle.ConstantTimeCompare([]byte(strings.TrimSpace(req.SetupToken)), []byte(s.bootstrapToken)) != 1 {
			writeError(w, http.StatusForbidden, "INVALID_SETUP_TOKEN", "初始化令牌无效，请查看服务端数据目录中的 meta/.setup-token 文件")
			return
		}
	}

	username, normUser, err := sanitize.NormalizeUsername(req.Username)
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_USERNAME", "用户名需为 2-64 位且不能包含空白或控制字符")
		return
	}
	if len(req.Password) < 8 || len(req.Password) > 128 {
		writeError(w, http.StatusBadRequest, "INVALID_PASSWORD", "密码长度需为 8-128 位")
		return
	}

	pwHash, err := crypto.HashPassword(r.Context(), req.Password)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "AUTH_BUSY", "系统繁忙，请稍后重试")
		return
	}

	adminID := crypto.NewID()
	now := time.Now().Unix()
	err = s.DB.WithWriteTx(r.Context(), func(tx *sql.Tx) error {
		var existing int
		if err := tx.QueryRowContext(r.Context(), `SELECT COUNT(*) FROM admins`).Scan(&existing); err != nil {
			return err
		}
		if existing > 0 {
			return sql.ErrNoRows
		}
		_, err := tx.ExecContext(r.Context(), `
			INSERT INTO admins (
				id, username, normalized_username, password_hash,
				role, status, can_send, can_receive, can_relay, can_permanent_receive,
				quota_bytes, max_file_bytes, max_expiry_seconds, session_version,
				totp_enabled, last_totp_step, created_at, updated_at
			) VALUES (?, ?, ?, ?, 'owner', 'active', 1, 1, 1, 1, -1, -1, -1, 1, 0, 0, ?, ?)`,
			adminID, username, normUser, pwHash, now, now)
		return err
	})
	if err != nil {
		writeError(w, http.StatusGone, "SETUP_COMPLETED", "管理员账号已存在")
		return
	}

	s.setupDone.Store(true)
	s.bootstrapToken = ""
	_ = os.Remove(filepath.Join(s.Store.MetaDir, ".setup-token"))

	sess, rawTok, err := s.createAdminSession(r.Context(), adminID, username, 1, false, ip, r.UserAgent())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "SESSION_ERR", "创建会话失败")
		return
	}
	s.setAdminCookie(w, r, rawTok, 7*24*time.Hour)
	s.auditAction(r.Context(), "ADMIN_SETUP_INIT", adminID, username, "user", adminID, "", "ok", `{"role":"owner"}`)

	writeJSON(w, http.StatusCreated, map[string]any{
		"user_id":      adminID,
		"username":     username,
		"role":         "owner",
		"csrf_token":   sess.CSRFToken,
		"totp_enabled": false,
	})
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	if !s.setupDone.Load() {
		writeError(w, http.StatusPreconditionRequired, "SETUP_REQUIRED", "请先完成首次管理员初始化")
		return
	}

	ip := ratelimit.ExtractClientIP(r, s.Cfg)
	if !s.authLimiter.Allow("login:" + ip) {
		w.Header().Set("Retry-After", "10")
		writeError(w, http.StatusTooManyRequests, "RATE_LIMITED", "登录尝试过于频繁，请稍后再试")
		return
	}

	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := decodeJSON(r, &req, 32*1024); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_BODY", "请求格式无效")
		return
	}
	normUser := sanitize.NormalizeUsernameLookup(req.Username)
	lockKey := "pair:" + ip + "|" + normUser
	accountKey := "account:" + normUser
	if ok, retry := s.loginFailures.Check(lockKey); !ok {
		w.Header().Set("Retry-After", itoa(int(retry.Seconds())+1))
		writeError(w, http.StatusTooManyRequests, "ACCOUNT_LOCKED", "密码错误次数过多，请稍后再试")
		return
	}

	// Limit repeated failures across sources without a long account-wide lock.
	if n := s.loginFailures.Count(accountKey); n >= 3 {
		delay := time.Duration(min(n-2, 8)) * 200 * time.Millisecond
		select {
		case <-time.After(delay):
		case <-r.Context().Done():
			return
		}
	}
	var adminID, username, pwHash, role, status string
	var totpEnabled int
	var sessVer int64
	var expiresAt sql.NullInt64
	err := s.DB.Read.QueryRowContext(r.Context(), `
		SELECT id, username, password_hash, role, status, totp_enabled, session_version, expires_at
		FROM admins WHERE normalized_username = ?`, normUser).Scan(
		&adminID, &username, &pwHash, &role, &status, &totpEnabled, &sessVer, &expiresAt)
	if err != nil || pwHash == "" || pwHash == "!pending" {
		_, _ = crypto.VerifyPassword(r.Context(), req.Password, crypto.DummyHash)
		s.loginFailures.RecordFailure(lockKey)
		s.loginFailures.RecordFailure(accountKey)
		writeError(w, http.StatusUnauthorized, "INVALID_CREDENTIALS", "用户名或密码不正确")
		return
	}

	valid, verErr := crypto.VerifyPassword(r.Context(), req.Password, pwHash)
	if verErr != nil {
		writeError(w, http.StatusServiceUnavailable, "AUTH_BUSY", "验证服务繁忙，请重试")
		return
	}
	if !valid {
		s.loginFailures.RecordFailure(lockKey)
		s.loginFailures.RecordFailure(accountKey)
		writeError(w, http.StatusUnauthorized, "INVALID_CREDENTIALS", "用户名或密码不正确")
		return
	}
	s.loginFailures.Reset(lockKey)
	s.loginFailures.Reset(accountKey)

	now := time.Now().Unix()
	if status == "suspended" {
		s.auditAction(r.Context(), "USER_LOGIN_DENIED", adminID, username, "user", adminID, "", "denied", `{"reason_code":"USER_SUSPENDED"}`)
		writeError(w, http.StatusForbidden, "USER_SUSPENDED", "此账号已被管理员停用")
		return
	}
	if expiresAt.Valid && expiresAt.Int64 <= now {
		s.enforceUserExpired(r.Context(), adminID)
		s.auditAction(r.Context(), "USER_LOGIN_DENIED", adminID, username, "user", adminID, "", "denied", `{"reason_code":"USER_EXPIRED"}`)
		writeError(w, http.StatusForbidden, "USER_EXPIRED", "此账号有效期已过")
		return
	}
	if status != "active" {
		writeError(w, http.StatusUnauthorized, "INVALID_CREDENTIALS", "账号尚未激活，请先通过邀请链接设置密码")
		return
	}

	pending2FA := totpEnabled == 1
	ttl := 7 * 24 * time.Hour
	if pending2FA {
		ttl = 5 * time.Minute
	}
	sess, rawTok, err := s.createAdminSession(r.Context(), adminID, username, sessVer, pending2FA, ip, r.UserAgent())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "SESSION_ERR", "创建会话失败")
		return
	}
	s.setAdminCookie(w, r, rawTok, ttl)
	s.auditAction(r.Context(), "USER_LOGIN", adminID, username, "user", adminID, "", "ok", `{"requires_2fa":`+boolStr(pending2FA)+`}`)

	writeJSON(w, http.StatusOK, map[string]any{
		"user_id":      adminID,
		"username":     username,
		"role":         role,
		"requires_2fa": pending2FA,
		"csrf_token":   sess.CSRFToken,
		"totp_enabled": pending2FA,
		"is_https":     ratelimit.IsRequestHTTPS(r, s.Cfg),
	})
}

func (s *Server) handleVerify2FA(w http.ResponseWriter, r *http.Request) {
	ip := ratelimit.ExtractClientIP(r, s.Cfg)
	if !s.authLimiter.Allow("2fa:" + ip) {
		w.Header().Set("Retry-After", "10")
		writeError(w, http.StatusTooManyRequests, "RATE_LIMITED", "验证尝试过于频繁，请稍后再试")
		return
	}
	cookie, err := r.Cookie(adminCookieName)
	if err != nil || cookie.Value == "" {
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "请重新登录")
		return
	}
	tokHash := crypto.HashToken(cookie.Value)
	now := time.Now().Unix()

	var sessID, adminID, username, role, status, csrf string
	var pending int
	var sessVer, adminSessVer int64
	var expiresAt sql.NullInt64
	var secretEnc sql.NullString
	var lastStep int64
	err = s.DB.Read.QueryRowContext(r.Context(), `
		SELECT s.id, s.admin_id, s.session_version, a.username, a.role, a.status, a.session_version, a.expires_at,
		       s.csrf_token, s.pending_2fa, a.totp_secret_enc, a.last_totp_step
		FROM admin_sessions s
		JOIN admins a ON a.id = s.admin_id
		WHERE s.token_hash = ? AND s.expires_at > ?`, tokHash, now).Scan(
		&sessID, &adminID, &sessVer, &username, &role, &status, &adminSessVer, &expiresAt,
		&csrf, &pending, &secretEnc, &lastStep)
	if err != nil || pending != 1 || !secretEnc.Valid || sessVer != adminSessVer {
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "二次验证会话无效或已过期")
		return
	}
	if status == "suspended" {
		writeError(w, http.StatusForbidden, "USER_SUSPENDED", "此账号已被管理员停用")
		return
	}
	if expiresAt.Valid && expiresAt.Int64 <= now {
		s.enforceUserExpired(r.Context(), adminID)
		writeError(w, http.StatusForbidden, "USER_EXPIRED", "此账号有效期已过")
		return
	}
	if status != "active" {
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "账号不可用")
		return
	}

	failKey := "2fa:sess:" + sessID
	if ok, retry := s.loginFailures.Check(failKey); !ok {
		w.Header().Set("Retry-After", itoa(int(retry.Seconds())+1))
		writeError(w, http.StatusTooManyRequests, "RATE_LIMITED", "验证码尝试次数过多，请重新登录")
		return
	}

	var req struct {
		Code string `json:"code"`
	}
	if err := decodeJSON(r, &req, 4096); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_BODY", "请求格式无效")
		return
	}
	secret, err := s.KeyBox.DecryptString(secretEnc.String)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "TOTP_ERR", "无法读取 2FA 密钥")
		return
	}
	ok, matchedStep := crypto.VerifyTOTP(secret, req.Code, time.Now(), lastStep)
	if !ok {
		s.loginFailures.RecordFailure(failKey)
		if s.loginFailures.Count(failKey) >= 5 {
			_ = s.DB.WithWriteTx(r.Context(), func(tx *sql.Tx) error {
				_, err := tx.ExecContext(r.Context(), `DELETE FROM admin_sessions WHERE id = ?`, sessID)
				return err
			})
			writeError(w, http.StatusUnauthorized, "TOTP_LOCKED", "验证码错误次数过多，请重新输入密码登录")
			return
		}
		writeError(w, http.StatusUnauthorized, "INVALID_TOTP", "验证码不正确或已使用")
		return
	}
	s.loginFailures.Reset(failKey)

	// Re-check account still active & session_version unchanged while rotating session
	var rotated bool
	var curVer int64
	_ = s.DB.WithWriteTx(r.Context(), func(tx *sql.Tx) error {
		var curStatus string
		var curExp sql.NullInt64
		if err := tx.QueryRowContext(r.Context(), `SELECT status, session_version, expires_at FROM admins WHERE id = ?`, adminID).Scan(&curStatus, &curVer, &curExp); err != nil {
			return err
		}
		if curStatus != "active" || curVer != adminSessVer || (curExp.Valid && curExp.Int64 <= now) {
			return sql.ErrNoRows
		}
		_, _ = tx.ExecContext(r.Context(), `UPDATE admins SET last_totp_step = ?, updated_at = ? WHERE id = ?`, matchedStep, now, adminID)
		_, _ = tx.ExecContext(r.Context(), `DELETE FROM admin_sessions WHERE id = ?`, sessID)
		rotated = true
		return nil
	})
	if !rotated {
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "会话已失效，请重新登录")
		return
	}

	sess, rawTok, err := s.createAdminSession(r.Context(), adminID, username, curVer, false, ip, r.UserAgent())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "SESSION_ERR", "会话更新失败")
		return
	}
	s.setAdminCookie(w, r, rawTok, 7*24*time.Hour)
	s.auditAction(r.Context(), "USER_2FA_VERIFIED", adminID, username, "user", adminID, "", "ok", `{}`)
	writeJSON(w, http.StatusOK, map[string]any{
		"user_id":      adminID,
		"username":     username,
		"role":         role,
		"csrf_token":   sess.CSRFToken,
		"totp_enabled": true,
	})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if !s.checkSameOriginMutation(r) {
		writeError(w, http.StatusForbidden, "CSRF_ORIGIN", "跨站请求被拒绝")
		return
	}
	if c, err := r.Cookie(adminCookieName); err == nil && c.Value != "" {
		tokHash := crypto.HashToken(c.Value)
		var sid, uid string
		_ = s.DB.Read.QueryRowContext(r.Context(), `SELECT id, admin_id FROM admin_sessions WHERE token_hash = ?`, tokHash).Scan(&sid, &uid)
		_ = s.DB.WithWriteTx(r.Context(), func(tx *sql.Tx) error {
			_, err := tx.ExecContext(r.Context(), `DELETE FROM admin_sessions WHERE token_hash = ?`, tokHash)
			return err
		})
		if uid != "" && sid != "" {
			s.Hub.DisconnectSession("user:" + uid + ":" + sid)
		}
	}
	s.setAdminCookie(w, r, "", -1)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleAuthMe(w http.ResponseWriter, r *http.Request) {
	sess, reason := s.resolveAdminSessionWithReason(r)
	if sess == nil {
		resp := map[string]any{
			"authenticated":  false,
			"setup_required": !s.setupDone.Load(),
			"is_https":       ratelimit.IsRequestHTTPS(r, s.Cfg),
		}
		if reason != nil {
			resp["reason"] = reason.code
			resp["reason_message"] = reason.msg
		}
		writeJSON(w, http.StatusOK, resp)
		return
	}

	usage, _ := s.Store.GetUserUsage(r.Context(), sess.AdminID, sess.QuotaBytes)
	st := s.GetSettings()
	effMaxFile := storage.StrictestPositive(st.MaxFileSizeBytes, sess.MaxFileBytes)
	effMaxExpiry := storage.StrictestPositive(sess.MaxExpirySec)

	writeJSON(w, http.StatusOK, map[string]any{
		"authenticated":  true,
		"setup_required": false,
		"user_id":        sess.AdminID,
		"username":       sess.Username,
		"role":           sess.Role,
		"status":         sess.Status,
		"csrf_token":     sess.CSRFToken,
		"totp_enabled":   sess.TOTPEnable,
		"is_https":       ratelimit.IsRequestHTTPS(r, s.Cfg),
		"capabilities":   sess.Capabilities,
		"limits": map[string]any{
			"quota_bytes":                  sess.QuotaBytes,
			"max_file_bytes":               sess.MaxFileBytes,
			"max_expiry_seconds":           sess.MaxExpirySec,
			"effective_max_file_bytes":     effMaxFile,
			"effective_max_expiry_seconds": effMaxExpiry,
			"expires_at":                   sess.ExpiresAt,
		},
		"usage": usage,
	})
}

func (s *Server) handleMyUsage(w http.ResponseWriter, r *http.Request) {
	sess := adminFromCtx(r.Context())
	usage, err := s.Store.GetUserUsage(r.Context(), sess.AdminID, sess.QuotaBytes)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "DB_ERR", "查询用量失败")
		return
	}
	st := s.GetSettings()
	writeJSON(w, http.StatusOK, map[string]any{
		"quota_bytes":                  sess.QuotaBytes,
		"max_file_bytes":               sess.MaxFileBytes,
		"max_expiry_seconds":           sess.MaxExpirySec,
		"effective_max_file_bytes":     storage.StrictestPositive(st.MaxFileSizeBytes, sess.MaxFileBytes),
		"effective_max_expiry_seconds": storage.StrictestPositive(sess.MaxExpirySec),
		"expires_at":                   sess.ExpiresAt,
		"usage":                        usage,
	})
}

func (s *Server) handleListMySessions(w http.ResponseWriter, r *http.Request) {
	sess := adminFromCtx(r.Context())
	now := time.Now().Unix()
	rows, err := s.DB.Read.QueryContext(r.Context(), `
		SELECT id, ip_prefix, user_agent, created_at, last_seen_at, expires_at
		FROM admin_sessions
		WHERE admin_id = ? AND pending_2fa = 0 AND session_version = ? AND expires_at > ?
		ORDER BY last_seen_at DESC`, sess.AdminID, sess.SessionVersion, now)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "DB_ERR", "查询会话失败")
		return
	}
	defer rows.Close()

	type sessDTO struct {
		ID         string `json:"id"`
		Current    bool   `json:"current"`
		IPPrefix   string `json:"ip_prefix"`
		UserAgent  string `json:"user_agent"`
		CreatedAt  int64  `json:"created_at"`
		LastSeenAt int64  `json:"last_seen_at"`
		ExpiresAt  int64  `json:"expires_at"`
	}
	items := make([]sessDTO, 0)
	for rows.Next() {
		var it sessDTO
		if rows.Scan(&it.ID, &it.IPPrefix, &it.UserAgent, &it.CreatedAt, &it.LastSeenAt, &it.ExpiresAt) == nil {
			it.Current = it.ID == sess.SessionID
			items = append(items, it)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) handleRevokeMySession(w http.ResponseWriter, r *http.Request) {
	sess := adminFromCtx(r.Context())
	targetID := r.PathValue("id")
	var deleted bool
	err := s.DB.WithWriteTx(r.Context(), func(tx *sql.Tx) error {
		res, err := tx.ExecContext(r.Context(), `DELETE FROM admin_sessions WHERE id = ? AND admin_id = ?`, targetID, sess.AdminID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			deleted = true
		}
		return nil
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "DB_ERR", "撤销会话失败")
		return
	}
	if !deleted {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "未找到该登录设备")
		return
	}
	s.Hub.DisconnectSession("user:" + sess.AdminID + ":" + targetID)
	revokedCurrent := targetID == sess.SessionID
	if revokedCurrent {
		s.setAdminCookie(w, r, "", -1)
	}
	s.auditAction(r.Context(), "USER_SESSIONS_REVOKED", sess.AdminID, sess.Username, "session", targetID, "", "ok", `{"revoked_current":`+boolStr(revokedCurrent)+`}`)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "revoked_current": revokedCurrent})
}

func (s *Server) handleRevokeAllMySessions(w http.ResponseWriter, r *http.Request) {
	sess := adminFromCtx(r.Context())
	keepCurrent := r.URL.Query().Get("keep_current") == "1" || r.URL.Query().Get("keep_current") == "true"
	now := time.Now().Unix()

	var otherIDs []string
	if rows, err := s.DB.Read.QueryContext(r.Context(), `SELECT id FROM admin_sessions WHERE admin_id = ?`, sess.AdminID); err == nil {
		for rows.Next() {
			var sid string
			if rows.Scan(&sid) == nil && (!keepCurrent || sid != sess.SessionID) {
				otherIDs = append(otherIDs, sid)
			}
		}
		rows.Close()
	}

	var revokedCount int64
	err := s.DB.WithWriteTx(r.Context(), func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(r.Context(), `UPDATE admins SET session_version = session_version + 1, updated_at = ? WHERE id = ?`, now, sess.AdminID); err != nil {
			return err
		}
		var newVer int64
		if err := tx.QueryRowContext(r.Context(), `SELECT session_version FROM admins WHERE id = ?`, sess.AdminID).Scan(&newVer); err != nil {
			return err
		}
		if keepCurrent {
			res, err := tx.ExecContext(r.Context(), `DELETE FROM admin_sessions WHERE admin_id = ? AND id != ?`, sess.AdminID, sess.SessionID)
			if err != nil {
				return err
			}
			revokedCount, _ = res.RowsAffected()
			_, err = tx.ExecContext(r.Context(), `UPDATE admin_sessions SET session_version = ? WHERE id = ?`, newVer, sess.SessionID)
			return err
		}
		res, err := tx.ExecContext(r.Context(), `DELETE FROM admin_sessions WHERE admin_id = ?`, sess.AdminID)
		if err != nil {
			return err
		}
		revokedCount, _ = res.RowsAffected()
		return nil
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "DB_ERR", "撤销会话失败")
		return
	}
	if keepCurrent {
		for _, sid := range otherIDs {
			s.Hub.DisconnectSession("user:" + sess.AdminID + ":" + sid)
		}
	} else {
		s.Hub.DisconnectUser(sess.AdminID)
		s.setAdminCookie(w, r, "", -1)
	}
	s.auditAction(r.Context(), "USER_SESSIONS_REVOKED", sess.AdminID, sess.Username, "user", sess.AdminID, "", "ok", `{"keep_current":`+boolStr(keepCurrent)+`}`)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "revoked_count": revokedCount})
}

// Auth changes are conditional on the session and credential snapshot still
// being current. A competing reset must not result in a false success message.
func requireAuthWrite(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return sql.ErrNoRows
	}
	return nil
}

func authWriteFailed(w http.ResponseWriter, err error) bool {
	if err == nil {
		return false
	}
	if isSQLiteErrNotFound(err) {
		writeError(w, http.StatusConflict, "ACCOUNT_CHANGED", "账号设置已变更，请刷新后重试")
	} else {
		writeError(w, http.StatusInternalServerError, "DB_ERR", "账号设置未保存，请稍后重试")
	}
	return true
}

func (s *Server) handleChangePassword(w http.ResponseWriter, r *http.Request) {
	sess := adminFromCtx(r.Context())
	var req struct {
		CurrentPassword string `json:"current_password"`
		NewPassword     string `json:"new_password"`
	}
	if err := decodeJSON(r, &req, 32*1024); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_BODY", "请求格式无效")
		return
	}
	if len(req.NewPassword) < 8 || len(req.NewPassword) > 128 {
		writeError(w, http.StatusBadRequest, "INVALID_PASSWORD", "新密码长度需为 8-128 位")
		return
	}
	var currentHash string
	if err := s.DB.Read.QueryRowContext(r.Context(), `SELECT password_hash FROM admins WHERE id = ?`, sess.AdminID).Scan(&currentHash); err != nil {
		writeError(w, http.StatusInternalServerError, "DB_ERR", "查询失败")
		return
	}
	ok, err := crypto.VerifyPassword(r.Context(), req.CurrentPassword, currentHash)
	if err != nil || !ok {
		writeError(w, http.StatusUnauthorized, "INVALID_PASSWORD", "当前密码不正确")
		return
	}
	newHash, err := crypto.HashPassword(r.Context(), req.NewPassword)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "AUTH_BUSY", "系统繁忙，请稍后重试")
		return
	}

	var otherIDs []string
	if rows, qerr := s.DB.Read.QueryContext(r.Context(), `SELECT id FROM admin_sessions WHERE admin_id = ? AND id != ?`, sess.AdminID, sess.SessionID); qerr == nil {
		for rows.Next() {
			var sid string
			if rows.Scan(&sid) == nil {
				otherIDs = append(otherIDs, sid)
			}
		}
		rows.Close()
	}

	now := time.Now().Unix()
	err = s.DB.WithWriteTx(r.Context(), func(tx *sql.Tx) error {
		var newVer int64
		if err := tx.QueryRowContext(r.Context(), `
			UPDATE admins SET password_hash = ?, session_version = session_version + 1, updated_at = ?
			WHERE id = ? AND password_hash = ? AND session_version = ?
			RETURNING session_version`, newHash, now, sess.AdminID, currentHash, sess.SessionVersion).Scan(&newVer); err != nil {
			return err
		}
		if err := requireAuthWrite(tx.ExecContext(r.Context(), `UPDATE admin_sessions SET session_version = ? WHERE id = ? AND admin_id = ?`, newVer, sess.SessionID, sess.AdminID)); err != nil {
			return err
		}
		_, err := tx.ExecContext(r.Context(), `DELETE FROM admin_sessions WHERE admin_id = ? AND id != ?`, sess.AdminID, sess.SessionID)
		return err
	})
	if authWriteFailed(w, err) {
		return
	}
	for _, sid := range otherIDs {
		s.Hub.DisconnectSession("user:" + sess.AdminID + ":" + sid)
	}
	s.auditAction(r.Context(), "USER_PASSWORD_CHANGED", sess.AdminID, sess.Username, "user", sess.AdminID, "", "ok", `{}`)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleEnroll2FA(w http.ResponseWriter, r *http.Request) {
	sess := adminFromCtx(r.Context())
	secret, err := crypto.GenerateTOTPSecret()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "TOTP_ERR", "生成密钥失败")
		return
	}
	enc, err := s.KeyBox.EncryptString(secret)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "TOTP_ERR", "加密密钥失败")
		return
	}
	err = s.DB.WithWriteTx(r.Context(), func(tx *sql.Tx) error {
		return requireAuthWrite(tx.ExecContext(r.Context(), `
			UPDATE admins SET totp_secret_enc = ?, updated_at = ?
			WHERE id = ? AND session_version = ? AND totp_enabled = 0`,
			enc, time.Now().Unix(), sess.AdminID, sess.SessionVersion))
	})
	if authWriteFailed(w, err) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"secret": secret,
		"uri":    crypto.TOTPURI("ShareFUN", sess.Username, secret),
	})
}

func (s *Server) handleConfirm2FA(w http.ResponseWriter, r *http.Request) {
	sess := adminFromCtx(r.Context())
	var req struct {
		Code string `json:"code"`
	}
	if err := decodeJSON(r, &req, 4096); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_BODY", "请求格式无效")
		return
	}
	var secretEnc sql.NullString
	if err := s.DB.Read.QueryRowContext(r.Context(), `SELECT totp_secret_enc FROM admins WHERE id = ?`, sess.AdminID).Scan(&secretEnc); err != nil || !secretEnc.Valid {
		writeError(w, http.StatusBadRequest, "NOT_ENROLLED", "请先生成 TOTP 密钥")
		return
	}
	secret, err := s.KeyBox.DecryptString(secretEnc.String)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "TOTP_ERR", "解密失败")
		return
	}
	ok, step := crypto.VerifyTOTP(secret, req.Code, time.Now(), 0)
	if !ok {
		writeError(w, http.StatusBadRequest, "INVALID_TOTP", "动态验证码不正确")
		return
	}
	err = s.DB.WithWriteTx(r.Context(), func(tx *sql.Tx) error {
		return requireAuthWrite(tx.ExecContext(r.Context(), `
			UPDATE admins SET totp_enabled = 1, last_totp_step = ?, updated_at = ?
			WHERE id = ? AND session_version = ? AND totp_enabled = 0 AND totp_secret_enc = ?`,
			step, time.Now().Unix(), sess.AdminID, sess.SessionVersion, secretEnc.String))
	})
	if authWriteFailed(w, err) {
		return
	}
	s.auditAction(r.Context(), "USER_2FA_ENABLED", sess.AdminID, sess.Username, "user", sess.AdminID, "", "ok", `{}`)
	writeJSON(w, http.StatusOK, map[string]any{"totp_enabled": true})
}

func (s *Server) handleDisable2FA(w http.ResponseWriter, r *http.Request) {
	sess := adminFromCtx(r.Context())
	var req struct {
		CurrentPassword string `json:"current_password"`
	}
	if err := decodeJSON(r, &req, 4096); err != nil || req.CurrentPassword == "" {
		writeError(w, http.StatusBadRequest, "PASSWORD_REQUIRED", "请输入当前密码以关闭双重验证")
		return
	}
	var pwHash string
	if err := s.DB.Read.QueryRowContext(r.Context(), `SELECT password_hash FROM admins WHERE id = ?`, sess.AdminID).Scan(&pwHash); err != nil {
		writeError(w, http.StatusInternalServerError, "DB_ERR", "无法读取账号设置")
		return
	}
	ok, err := crypto.VerifyPassword(r.Context(), req.CurrentPassword, pwHash)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "AUTH_BUSY", "暂时无法验证密码，请稍后重试")
		return
	}
	if !ok {
		writeError(w, http.StatusUnauthorized, "INVALID_PASSWORD", "当前密码不正确")
		return
	}
	err = s.DB.WithWriteTx(r.Context(), func(tx *sql.Tx) error {
		return requireAuthWrite(tx.ExecContext(r.Context(), `
			UPDATE admins SET totp_enabled = 0, totp_secret_enc = NULL, last_totp_step = 0, updated_at = ?
			WHERE id = ? AND password_hash = ? AND session_version = ? AND totp_enabled = 1`,
			time.Now().Unix(), sess.AdminID, pwHash, sess.SessionVersion))
	})
	if authWriteFailed(w, err) {
		return
	}
	s.auditAction(r.Context(), "USER_2FA_DISABLED", sess.AdminID, sess.Username, "user", sess.AdminID, "", "ok", `{}`)
	writeJSON(w, http.StatusOK, map[string]any{"totp_enabled": false})
}

func (s *Server) createAdminSession(ctx context.Context, adminID, username string, sessVer int64, pending2FA bool, ip, ua string) (*AdminSession, string, error) {
	rawTok, tokHash, err := crypto.NewSessionToken()
	if err != nil {
		return nil, "", err
	}
	csrf, _, err := crypto.NewSessionToken()
	if err != nil {
		return nil, "", err
	}
	sessID := crypto.NewID()
	now := time.Now().Unix()
	ttl := int64(7 * 24 * 3600)
	pInt := 0
	if pending2FA {
		ttl = 300
		pInt = 1
	}
	if len(ua) > 200 {
		ua = ua[:200]
	}
	if sessVer < 1 {
		sessVer = 1
	}
	err = s.DB.WithWriteTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `
			INSERT INTO admin_sessions (id, admin_id, token_hash, csrf_token, pending_2fa, session_version, ip_prefix, user_agent, created_at, last_seen_at, expires_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			sessID, adminID, tokHash, csrf, pInt, sessVer, ip, ua, now, now, now+ttl)
		return err
	})
	if err != nil {
		return nil, "", err
	}
	return &AdminSession{
		SessionID:      sessID,
		AdminID:        adminID,
		Username:       username,
		SessionVersion: sessVer,
		CSRFToken:      csrf,
	}, rawTok, nil
}

func (s *Server) setAdminCookie(w http.ResponseWriter, r *http.Request, val string, maxAge time.Duration) {
	http.SetCookie(w, &http.Cookie{
		Name:     adminCookieName,
		Value:    val,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   ratelimit.IsRequestHTTPS(r, s.Cfg),
		MaxAge:   int(maxAge.Seconds()),
	})
}

func (s *Server) resolveAdminSessionWithReason(r *http.Request) (*AdminSession, *apiErr) {
	c, err := r.Cookie(adminCookieName)
	if err != nil || c.Value == "" {
		return nil, nil
	}
	tokHash := crypto.HashToken(c.Value)
	now := time.Now().Unix()

	var sess AdminSession
	var sessVer, adminSessVer, lastSeenAt int64
	var totp, canSend, canRecv, canRelay, canPerm int
	var exp sql.NullInt64
	err = s.DB.Read.QueryRowContext(r.Context(), `
		SELECT s.id, s.admin_id, s.session_version, s.csrf_token, s.last_seen_at,
		       a.username, a.role, a.status, a.session_version, a.totp_enabled,
		       a.can_send, a.can_receive, a.can_relay, a.can_permanent_receive,
		       a.quota_bytes, a.max_file_bytes, a.max_expiry_seconds, a.expires_at
		FROM admin_sessions s
		JOIN admins a ON a.id = s.admin_id
		WHERE s.token_hash = ? AND s.pending_2fa = 0 AND s.expires_at > ?`,
		tokHash, now).Scan(
		&sess.SessionID, &sess.AdminID, &sessVer, &sess.CSRFToken, &lastSeenAt,
		&sess.Username, &sess.Role, &sess.Status, &adminSessVer, &totp,
		&canSend, &canRecv, &canRelay, &canPerm,
		&sess.QuotaBytes, &sess.MaxFileBytes, &sess.MaxExpirySec, &exp)
	if err != nil {
		return nil, nil
	}
	if sessVer != adminSessVer {
		return nil, nil
	}
	if sess.Status == "suspended" {
		return nil, &apiErr{http.StatusForbidden, "USER_SUSPENDED", "此账号已被管理员停用"}
	}
	if exp.Valid && exp.Int64 <= now {
		s.enforceUserExpired(r.Context(), sess.AdminID)
		return nil, &apiErr{http.StatusForbidden, "USER_EXPIRED", "此账号有效期已过"}
	}
	if sess.Status != "active" {
		return nil, nil
	}

	sess.SessionVersion = adminSessVer
	sess.TOTPEnable = totp == 1
	sess.Capabilities = UserCapabilities{
		CanSend:             canSend == 1,
		CanReceive:          canRecv == 1,
		CanRelay:            canRelay == 1,
		CanPermanentReceive: canPerm == 1,
	}
	if exp.Valid {
		v := exp.Int64
		sess.ExpiresAt = &v
	}

	if now-lastSeenAt >= 60 {
		go func(id string, ts int64) {
			c, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_ = s.DB.WithWriteTx(c, func(tx *sql.Tx) error {
				_, err := tx.ExecContext(c, `UPDATE admin_sessions SET last_seen_at = ? WHERE id = ?`, ts, id)
				return err
			})
		}(sess.SessionID, now)
	}
	return &sess, nil
}

func (s *Server) resolveAdminSession(r *http.Request) (*AdminSession, bool) {
	sess, _ := s.resolveAdminSessionWithReason(r)
	return sess, sess != nil
}

// requireAuth guards all authenticated workspace endpoints (owner & active members).
func (s *Server) requireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		sess, reason := s.resolveAdminSessionWithReason(r)
		if sess == nil {
			if reason != nil {
				writeError(w, reason.status, reason.code, reason.msg)
				return
			}
			writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "需要登录后才能访问")
			return
		}
		if !s.checkSameOriginMutation(r) {
			writeError(w, http.StatusForbidden, "CSRF_ORIGIN", "跨站请求被拒绝")
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions {
			gotCSRF := r.Header.Get("X-CSRF-Token")
			if subtle.ConstantTimeCompare([]byte(gotCSRF), []byte(sess.CSRFToken)) != 1 {
				writeError(w, http.StatusForbidden, "CSRF_TOKEN", "安全令牌校验失败，请刷新页面重试")
				return
			}
		}
		ctx := context.WithValue(r.Context(), ctxAdminSessionKey, sess)
		next(w, r.WithContext(ctx))
	}
}

// requireOwner guards owner-only endpoints (member management, system settings, server maintenance).
func (s *Server) requireOwner(next http.HandlerFunc) http.HandlerFunc {
	return s.requireAuth(func(w http.ResponseWriter, r *http.Request) {
		sess := adminFromCtx(r.Context())
		if !sess.IsOwner() {
			writeError(w, http.StatusForbidden, "FORBIDDEN_OWNER_ONLY", "此操作仅限工作台主人使用")
			return
		}
		next(w, r)
	})
}

func adminFromCtx(ctx context.Context) *AdminSession {
	v, _ := ctx.Value(ctxAdminSessionKey).(*AdminSession)
	return v
}

func boolStr(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

func itoa(n int) string {
	if n < 0 {
		n = 0
	}
	digits := "0123456789"
	if n == 0 {
		return "0"
	}
	var buf [12]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = digits[n%10]
		n /= 10
	}
	return string(buf[i:])
}
